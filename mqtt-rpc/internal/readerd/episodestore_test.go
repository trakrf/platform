package readerd

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/trakrf/platform/mqtt-rpc/internal/readerrpc"
)

// fakeBoot is the kernel's side of an EpisodeStore: a boot id and an uptime.
type fakeBoot struct {
	id     string
	uptime time.Duration
	err    error
}

func (b *fakeBoot) read() (string, time.Duration, error) { return b.id, b.uptime, b.err }

func newEpisodeStore(t *testing.T) (*EpisodeStore, *fakeBoot) {
	t.Helper()
	boot := &fakeBoot{id: "boot-1", uptime: time.Hour}
	return &EpisodeStore{
		Path:   filepath.Join(t.TempDir(), "mqtt-rpcd", "episode.json"),
		MaxGap: 6 * time.Minute,
		Boot:   boot.read,
	}, boot
}

// wantDropped: Load refuses the file, says why, and deletes it.
func wantDropped(t *testing.T, s *EpisodeStore) {
	t.Helper()
	badFor, step, ok, err := s.Load()
	if ok || err == nil || badFor != 0 || step != "" {
		t.Fatalf("Load = %s, %q, %v, %v; want nothing and a reason", badFor, step, ok, err)
	}
	if _, err := os.Stat(s.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the refused file is still there (stat: %v)", err)
	}
}

func TestEpisodeStore_MissingFileLoadsNothing(t *testing.T) {
	s, _ := newEpisodeStore(t)
	badFor, step, ok, err := s.Load()
	if ok || err != nil || badFor != 0 || step != "" {
		t.Fatalf("Load = %s, %q, %v, %v; want nothing and no error", badFor, step, ok, err)
	}
	if err := s.Clear(); err != nil {
		t.Fatalf("Clear with no file: %v", err)
	}
}

// The window goes on through a daemon restart, and the time the daemon was
// down counts as unhealthy time.
func TestEpisodeStore_SaveSurvivesANewInstance(t *testing.T) {
	s, boot := newEpisodeStore(t)
	if err := s.Save(2*time.Minute, readerrpc.RecoveryAppRestart); err != nil {
		t.Fatal(err)
	}
	boot.uptime += time.Minute // the daemon is down

	next := EpisodeStore{Path: s.Path, MaxGap: s.MaxGap, Boot: boot.read}
	badFor, step, ok, err := next.Load()
	if !ok || err != nil || badFor != 3*time.Minute || step != readerrpc.RecoveryAppRestart {
		t.Fatalf("Load = %s, %q, %v, %v; want 3m0s, app_restart", badFor, step, ok, err)
	}

	if err := next.Clear(); err != nil {
		t.Fatal(err)
	}
	if _, _, ok, _ := next.Load(); ok {
		t.Fatal("Load after Clear found an episode")
	}
}

func TestEpisodeStore_CorruptFileIsDropped(t *testing.T) {
	s, _ := newEpisodeStore(t)
	if err := s.Save(time.Minute, ""); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.Path, []byte(`{"boot_id":"boot-1","bad_si`), 0o644); err != nil {
		t.Fatal(err)
	}
	wantDropped(t, s)
}

// An episode must never reach the boot after the one it was saved in: a boot
// needs minutes to serve /API, and the episode would count them as a wedge.
func TestEpisodeStore_EarlierBootIsDropped(t *testing.T) {
	t.Run("another boot id", func(t *testing.T) {
		s, boot := newEpisodeStore(t)
		if err := s.Save(5*time.Minute, readerrpc.RecoveryAppRestart); err != nil {
			t.Fatal(err)
		}
		boot.id = "boot-2"
		wantDropped(t, s)
	})
	t.Run("saved later than the uptime", func(t *testing.T) {
		s, boot := newEpisodeStore(t)
		if err := s.Save(5*time.Minute, readerrpc.RecoveryAppRestart); err != nil {
			t.Fatal(err)
		}
		boot.uptime = 20 * time.Second
		wantDropped(t, s)
	})
	t.Run("the boot id cannot be read", func(t *testing.T) {
		s, boot := newEpisodeStore(t)
		if err := s.Save(5*time.Minute, ""); err != nil {
			t.Fatal(err)
		}
		boot.err = errors.New("no /proc")
		wantDropped(t, s)
	})
}

// The limit on the reader: above the longest automatic restart, about 80 s, and
// below a stop by a person, from about 120 s.
func TestNewEpisodeStore_MaxGapIs90Seconds(t *testing.T) {
	if got := NewEpisodeStore(30 * time.Second).MaxGap; got != 90*time.Second {
		t.Fatalf("MaxGap = %s, want 1m30s", got)
	}
}

// After a long daemon stop nothing says /API stayed unhealthy.
func TestEpisodeStore_LongGapIsDropped(t *testing.T) {
	s, boot := newEpisodeStore(t)
	if err := s.Save(5*time.Minute, ""); err != nil {
		t.Fatal(err)
	}
	boot.uptime += s.MaxGap
	if _, _, ok, err := s.Load(); !ok || err != nil {
		t.Fatalf("Load at exactly MaxGap = %v, %v; want the episode", ok, err)
	}
	boot.uptime += time.Second
	wantDropped(t, s)
}

func TestEpisodeStore_UnknownStepIsDropped(t *testing.T) {
	s, _ := newEpisodeStore(t)
	if err := s.Save(time.Minute, "power_reset"); err != nil {
		t.Fatal(err)
	}
	wantDropped(t, s)
}

// Times that no save of this boot can have written.
func TestEpisodeStore_ImpossibleTimesAreDropped(t *testing.T) {
	for name, file := range map[string]string{
		"a window that starts before the boot":      `{"boot_id":"boot-1","bad_since":-5,"seen":3590,"step":""}`,
		"a window that starts after its last probe": `{"boot_id":"boot-1","bad_since":3595,"seen":3590,"step":""}`,
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := newEpisodeStore(t)
			if err := s.Save(time.Minute, ""); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(s.Path, []byte(file), 0o644); err != nil {
				t.Fatal(err)
			}
			wantDropped(t, s)
		})
	}
}

// A save that fails must not leave an older file to be read as current.
func TestEpisodeStore_FailedSaveRemovesTheFile(t *testing.T) {
	s, boot := newEpisodeStore(t)
	if err := s.Save(time.Minute, ""); err != nil {
		t.Fatal(err)
	}
	boot.err = errors.New("no /proc")
	if err := s.Save(2*time.Minute, ""); err == nil {
		t.Fatal("Save without a boot id: want an error")
	}
	if _, err := os.Stat(s.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the file from the earlier save is still there (stat: %v)", err)
	}
}

func TestParseUptime(t *testing.T) {
	got, err := parseUptime("350735.47 234388.90\n")
	if err != nil || got.Round(10*time.Millisecond) != 350735470*time.Millisecond {
		t.Fatalf("parseUptime = %s, %v; want 350735.47 s", got, err)
	}
	if _, err := parseUptime(""); err == nil {
		t.Fatal("parseUptime of an empty file: want an error")
	}
}

// On Linux, which is where the daemon runs and where these tests run.
func TestProcBoot(t *testing.T) {
	id, uptime, err := procBoot()
	if err != nil || id == "" || uptime <= 0 {
		t.Fatalf("procBoot = %q, %s, %v; want a boot id and an uptime", id, uptime, err)
	}
}
