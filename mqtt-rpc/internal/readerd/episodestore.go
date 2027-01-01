package readerd

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/trakrf/platform/mqtt-rpc/internal/readerrpc"
)

// DefaultEpisodeStorePath holds the open wedge episode in RAM (/run is tmpfs),
// so a reboot starts with none and a bad window costs no flash writes.
const DefaultEpisodeStorePath = "/run/mqtt-rpcd/episode.json"

// maxGapProbes is the longest daemon stop that continues a saved window, in
// probe intervals since the last unhealthy probe: 90 s with the default policy.
// An automatic restart takes less: 13.5 to 37.6 s measured on the bench, and
// about 80 s at worst, with the outputsOff step (up to 15 s) at the daemon's
// stop and start. A daemon that dies late in an app restart can exceed it. A
// person who stops the daemon to work on the reader takes longer, from about
// 120 s, and then nothing says /API stayed unhealthy.
const maxGapProbes = 3

// EpisodeStore keeps the open unhealthy window and its recovery step across a
// daemon restart. Without it each new process starts the window again, and a
// daemon that restarts more often than WedgeAfter never recovers the reader.
//
// Times are seconds of uptime, not wall-clock time: the CS463's clock is wrong
// after a power cut until NTP moves it, by years. The time the daemon was down
// counts as unhealthy time.
//
// It must never carry an episode into a new boot, or a reader would act on the
// first bad probes of a boot that needs 3 minutes to serve. The boot id in the
// file is the guard for a reader whose /run is not tmpfs.
type EpisodeStore struct {
	Path string
	// MaxGap is the longest time since the last unhealthy probe that Load
	// accepts. After a longer daemon stop nothing says /API stayed unhealthy.
	MaxGap time.Duration
	// Boot returns the current boot's id and its uptime.
	Boot func() (id string, uptime time.Duration, err error)
}

// NewEpisodeStore is the store on the reader. interval is the probe interval.
func NewEpisodeStore(interval time.Duration) *EpisodeStore {
	return &EpisodeStore{Path: DefaultEpisodeStorePath, MaxGap: maxGapProbes * interval, Boot: procBoot}
}

type episodeFile struct {
	BootID string `json:"boot_id"`
	// BadSince and Seen are seconds of uptime, as in /proc/uptime: the start of
	// the unhealthy window, and the last unhealthy probe.
	BadSince float64 `json:"bad_since"`
	Seen     float64 `json:"seen"`
	Step     string  `json:"step"`
}

// Load returns how long the saved window has been open, and the recovery step
// reached. ok is false when there is no episode to continue. A file that cannot
// be trusted is deleted, and err says why, for the log: the daemon then starts
// a new window, as it did before the store existed.
func (s EpisodeStore) Load() (badFor time.Duration, step string, ok bool, err error) {
	b, err := os.ReadFile(s.Path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, "", false, nil
	}
	if err == nil {
		badFor, step, err = s.parse(b)
	}
	if err != nil {
		_ = os.Remove(s.Path)
		return 0, "", false, fmt.Errorf("readerd: saved wedge episode dropped: %w", err)
	}
	return badFor, step, true, nil
}

func (s EpisodeStore) parse(b []byte) (time.Duration, string, error) {
	var f episodeFile
	if err := json.Unmarshal(b, &f); err != nil {
		return 0, "", err
	}
	id, uptime, err := s.Boot()
	if err != nil {
		return 0, "", err
	}
	now := uptime.Seconds()
	switch {
	case f.BootID != id:
		return 0, "", errors.New("it is from another boot")
	case f.BadSince < 0 || f.BadSince > f.Seen || f.Seen > now:
		return 0, "", fmt.Errorf("its times do not fit an uptime of %.0f s", now)
	case now-f.Seen > s.MaxGap.Seconds():
		return 0, "", fmt.Errorf("the last unhealthy probe was %.0f s ago", now-f.Seen)
	case f.Step != "" && f.Step != readerrpc.RecoveryAppRestart && f.Step != readerrpc.RecoveryReboot:
		return 0, "", fmt.Errorf("unknown step %q", f.Step)
	}
	return time.Duration((now - f.BadSince) * float64(time.Second)), f.Step, nil
}

// Save records a window that has been open for badFor, and its step. A save
// that fails deletes the file: an old file would outlive the episode it
// describes.
func (s EpisodeStore) Save(badFor time.Duration, step string) error {
	id, uptime, err := s.Boot()
	if err == nil {
		now := uptime.Seconds()
		b, _ := json.Marshal(episodeFile{BootID: id, BadSince: now - badFor.Seconds(), Seen: now, Step: step})
		err = replaceFile(s.Path, b)
	}
	if err != nil {
		_ = os.Remove(s.Path)
		return fmt.Errorf("readerd: save wedge episode: %w", err)
	}
	return nil
}

// Clear ends the episode.
func (s EpisodeStore) Clear() error {
	if err := os.Remove(s.Path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("readerd: clear wedge episode: %w", err)
	}
	return nil
}

// replaceFile writes data at path through a rename, so a daemon killed while it
// writes leaves the old file and not half of the new one. It does not fsync:
// the files it writes are in RAM. One daemon runs at a time, so the temporary
// name is fixed.
func replaceFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// procBoot reads the boot id and the uptime from the kernel.
func procBoot() (string, time.Duration, error) {
	id, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return "", 0, err
	}
	up, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return "", 0, err
	}
	uptime, err := parseUptime(string(up))
	return strings.TrimSpace(string(id)), uptime, err
}

// parseUptime reads /proc/uptime: "<seconds since boot> <idle seconds>".
func parseUptime(s string) (time.Duration, error) {
	first, _, _ := strings.Cut(s, " ")
	secs, err := strconv.ParseFloat(strings.TrimSpace(first), 64)
	if err != nil {
		return 0, fmt.Errorf("readerd: parse uptime %q: %w", s, err)
	}
	return time.Duration(secs * float64(time.Second)), nil
}
