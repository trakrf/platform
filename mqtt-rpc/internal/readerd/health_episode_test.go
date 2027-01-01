package readerd

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/trakrf/platform/mqtt-rpc/internal/readerrpc"
)

// episodeRig is a rig whose monitor saves its episode. The uptime runs with
// the rig's clock, from a boot one hour before the test starts.
type episodeRig struct {
	*rig
	boot time.Time
}

func newEpisodeRig(t *testing.T, p HealthPolicy) *episodeRig {
	t.Helper()
	r := &episodeRig{rig: newRig(t, p, true)}
	r.boot = r.now.Add(-time.Hour)
	r.m.deps.Episode = NewEpisodeStore(p.Interval) // the gap limit of the real store
	r.m.deps.Episode.Path = filepath.Join(t.TempDir(), "mqtt-rpcd", "episode.json")
	r.m.deps.Episode.Boot = func() (string, time.Duration, error) { return "boot-1", r.now.Sub(r.boot), nil }
	r.restartDaemon()
	return r
}

// restartDaemon replaces the monitor with a new one: all that a new daemon
// process knows is what the stores hold.
func (r *episodeRig) restartDaemon() { r.m = NewMonitor(r.m.policy, r.m.deps) }

func (r *episodeRig) saved() bool {
	_, err := os.Stat(r.m.deps.Episode.Path)
	return err == nil
}

// The 2026-11-10 failure: the daemon restarted about every 2 minutes while
// /API was down, each process started the window again, and recovery never ran.
func TestMonitor_WedgeLadderSurvivesDaemonRestarts(t *testing.T) {
	p := DefaultHealthPolicy()
	r := newEpisodeRig(t, p)
	everyMinute := func(d time.Duration) {
		for end := r.now.Add(d); r.now.Before(end); {
			r.restartDaemon()
			r.run(D, time.Minute)
		}
	}

	everyMinute(p.WedgeAfter) // the probes up to, not including, WedgeAfter
	if len(r.events) != 0 {
		t.Fatalf("acted before the grace window: %q", r.events)
	}
	everyMinute(time.Minute)
	if h := r.last(); !h.Wedged || h.Recovery != readerrpc.RecoveryAppRestart || r.count("restart") != 1 {
		t.Fatalf("after the window: events %q, health %+v; want one app restart", r.events, h)
	}

	everyMinute(p.WedgeAfter - time.Minute)
	if r.count("restart") != 1 || r.count("reboot") != 0 {
		t.Fatalf("before the second window ended: events %q, want one restart only", r.events)
	}
	everyMinute(time.Minute)
	if got := strings.Join(r.events, ","); got != "restart,going-down:auto-recovery,reboot" {
		t.Fatalf("events = %q, want one restart, then one reboot", got)
	}
	if n, _ := r.store.Count(); n != 1 {
		t.Fatalf("recorded reboots = %d, want 1", n)
	}
}

// killedHost keeps the episode file as it is when an action starts. That is
// what a daemon killed during the action leaves to the next process.
type killedHost struct {
	rigHost
	path   string
	atKill []byte
}

func (h *killedHost) RestartReaderApp(ctx context.Context) error {
	h.atKill, _ = os.ReadFile(h.path)
	return h.rigHost.RestartReaderApp(ctx)
}

func (h *killedHost) Reboot() error {
	h.atKill, _ = os.ReadFile(h.path)
	return h.rigHost.Reboot()
}

// The step is saved before the action. A daemon killed while it restarts the
// app must go on to the reboot, not restart the app again and again.
func TestMonitor_KilledDuringAppRestartGoesOnToReboot(t *testing.T) {
	p := DefaultHealthPolicy()
	r := newEpisodeRig(t, p)
	host := &killedHost{rigHost: rigHost{r.rig}, path: r.m.deps.Episode.Path}
	r.m.deps.Host = host
	r.restartDaemon()

	r.run(D, p.WedgeAfter+p.Interval) // the app restart, and the kill during it
	if r.count("restart") != 1 || host.atKill == nil {
		t.Fatalf("events %q, file at the kill %q; want one app restart with a saved episode", r.events, host.atKill)
	}
	if err := os.WriteFile(host.path, host.atKill, 0o644); err != nil {
		t.Fatal(err)
	}
	r.restartDaemon()

	r.run(D, p.WedgeAfter)
	if r.count("restart") != 1 || r.count("reboot") != 1 {
		t.Fatalf("events %q, want the one restart, then a reboot", r.events)
	}
}

// A person stops the daemon after the app restart, restarts the app by hand and
// starts the daemon again. The app is still loading, so the first probe fails.
// That must start a new window, not reboot a reader that is recovering.
func TestMonitor_LongDaemonStopStartsANewWindow(t *testing.T) {
	p := DefaultHealthPolicy()
	r := newEpisodeRig(t, p)
	r.run(D, p.WedgeAfter+p.Interval)  // the app restart
	r.run(D, 4*time.Minute-p.Interval) // its window is now 4 min old
	r.now = r.now.Add(2 * time.Minute) // the daemon is down; the window would be full
	r.restartDaemon()

	r.run(D, p.Interval)
	if r.count("restart") != 1 || r.count("reboot") != 0 {
		t.Fatalf("events %q after the first probe, want the one restart from before the stop", r.events)
	}
	if h := r.m.Health(); h.Wedged || h.Recovery != "" {
		t.Fatalf("health after the first probe = %+v, want no step from before the stop", h)
	}
	r.run(D, p.WedgeAfter-p.Interval)
	if r.count("restart") != 1 || r.count("reboot") != 0 {
		t.Fatalf("events %q, want no action inside the new window", r.events)
	}
	r.run(D, p.Interval)
	if r.count("restart") != 2 || r.count("reboot") != 0 {
		t.Fatalf("events %q, want the new window to start with an app restart", r.events)
	}
}

// A restored window can be full at the first probe of the new process. One
// failed probe is a blip, so each step waits for the second.
func TestMonitor_RestoredFullWindowWaitsForASecondFailedProbe(t *testing.T) {
	p := DefaultHealthPolicy()
	r := newEpisodeRig(t, p)

	r.run(D, p.WedgeAfter) // the probes up to, not including, WedgeAfter
	r.restartDaemon()
	r.run(D, p.Interval)
	if len(r.events) != 0 {
		t.Fatalf("events %q after one failed probe, want none", r.events)
	}
	r.run(D, p.Interval)
	if r.count("restart") != 1 {
		t.Fatalf("events %q after two failed probes, want the app restart", r.events)
	}

	r.run(D, p.WedgeAfter-p.Interval) // the same, before the reboot
	r.restartDaemon()
	r.run(D, p.Interval)
	if r.count("reboot") != 0 {
		t.Fatalf("events %q after one failed probe, want no reboot", r.events)
	}
	r.run(D, p.Interval)
	if r.count("restart") != 1 || r.count("reboot") != 1 {
		t.Fatalf("events %q after two failed probes, want the reboot", r.events)
	}
}

// The reboot step is saved before the reboot too. When systemd refuses the
// reboot and the daemon dies, the next process waits a full window before it
// spends another automatic reboot.
func TestMonitor_KilledAfterARefusedRebootWaitsAFullWindow(t *testing.T) {
	p := DefaultHealthPolicy()
	r := newEpisodeRig(t, p)
	r.rebootErr = errors.New("systemctl reboot: exit status 1")
	host := &killedHost{rigHost: rigHost{r.rig}, path: r.m.deps.Episode.Path}
	r.m.deps.Host = host
	r.restartDaemon()

	r.run(D, 2*p.WedgeAfter+p.Interval) // the app restart, then the refused reboot and the kill
	if r.count("reboot") != 1 {
		t.Fatalf("setup: events %q, want one reboot attempt", r.events)
	}
	if err := os.WriteFile(host.path, host.atKill, 0o644); err != nil {
		t.Fatal(err)
	}
	r.restartDaemon()

	r.run(D, p.WedgeAfter-p.Interval)
	if r.count("reboot") != 1 {
		t.Fatalf("events %q, want no second reboot inside the window", r.events)
	}
	r.run(D, p.Interval)
	if r.count("restart") != 1 || r.count("reboot") != 2 {
		t.Fatalf("events %q, want the second reboot one window after the first", r.events)
	}
}

// A reboot that is due and not spent starts a new window too: here an
// operator's reboot holds the claim. A daemon that dies right after must not
// find the old, full window and try the reboot again at its second probe.
func TestMonitor_KilledAfterAnUnspentRebootWaitsAFullWindow(t *testing.T) {
	p := DefaultHealthPolicy()
	r := newEpisodeRig(t, p)

	r.run(D, p.WedgeAfter+p.Interval) // the app restart
	r.operatorDown = true
	r.run(D, p.WedgeAfter) // the reboot is due, and the claim is refused
	if r.count("restart") != 1 || r.count("going-down-refused:"+readerrpc.StatusReasonAutoRecovery) != 1 || r.count("reboot") != 0 {
		t.Fatalf("setup: events %q, want one app restart and one refused claim", r.events)
	}
	r.operatorDown = false
	r.restartDaemon()

	r.run(D, p.WedgeAfter-p.Interval)
	if r.count("reboot") != 0 {
		t.Fatalf("events %q, want no reboot inside the new window", r.events)
	}
	r.run(D, p.Interval)
	if r.count("restart") != 1 || r.count("reboot") != 1 {
		t.Fatalf("events %q, want the reboot one window after the refused one", r.events)
	}
}

// Unhealthy time from before a healthy probe is not part of the next window.
func TestMonitor_HealthyProbeClearsTheSavedEpisode(t *testing.T) {
	p := DefaultHealthPolicy()
	r := newEpisodeRig(t, p)
	r.run(D, p.WedgeAfter-p.Interval)
	if !r.saved() {
		t.Fatal("no episode saved during an unhealthy window")
	}
	r.run(H, p.Interval)
	if r.saved() {
		t.Fatal("the episode is still saved after a healthy probe")
	}

	r.restartDaemon()
	r.run(D, p.WedgeAfter)
	if r.count("restart")+r.count("reboot") != 0 {
		t.Fatalf("the old window was counted: %q", r.events)
	}
}

// The reconcile can end the daemon: main exits when the golden CloudServer is
// missing. The saved episode must be gone before the reconcile runs. If it
// stays, two unhealthy probes of the next process act on the old window.
func TestMonitor_SavedEpisodeIsClearedBeforeTheReconcile(t *testing.T) {
	p := DefaultHealthPolicy()
	r := newEpisodeRig(t, p)
	r.run(D, p.WedgeAfter-p.Interval)
	if !r.saved() {
		t.Fatal("no episode saved during an unhealthy window")
	}
	reconciles, savedAtReconcile := 0, false
	r.m.deps.Reconcile = func(context.Context) error {
		reconciles++
		savedAtReconcile = savedAtReconcile || r.saved()
		return nil
	}

	r.run(H, p.Interval)
	if reconciles != 1 {
		t.Fatalf("reconciles = %d, want 1; the test proves nothing", reconciles)
	}
	if savedAtReconcile {
		t.Fatal("the episode was still saved when the reconcile ran")
	}
}

// The first status of a new process already says what the last one did.
func TestMonitor_RestoredStepShowsWedgedAtStart(t *testing.T) {
	p := DefaultHealthPolicy()
	r := newEpisodeRig(t, p)
	r.run(D, p.WedgeAfter+p.Interval) // app restart
	r.restartDaemon()

	if h := r.m.Health(); !h.Wedged || h.Recovery != readerrpc.RecoveryAppRestart {
		t.Fatalf("health of the new process before its first probe = %+v, want wedged, app_restart", h)
	}
	if r.count("restart") != 1 {
		t.Fatalf("the new process acted without a probe: %q", r.events)
	}
}

// A reader whose /run cannot be written recovers as it did before the store.
func TestMonitor_SaveFailureStillRecovers(t *testing.T) {
	p := DefaultHealthPolicy()
	r := newEpisodeRig(t, p)
	notADir := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(notADir, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	r.m.deps.Episode.Path = filepath.Join(notADir, "episode.json")
	r.restartDaemon()
	if err := r.m.deps.Episode.Save(time.Minute, ""); err == nil {
		t.Fatal("the save did not fail; the test proves nothing")
	}

	r.run(D, 2*p.WedgeAfter+p.Interval)
	if got := strings.Join(r.events, ","); got != "restart,going-down:auto-recovery,reboot" {
		t.Fatalf("events = %q, want one restart, then one reboot", got)
	}
}

// NTP moves the CS463's clock by years after a power cut. The window is timed
// by uptime, so a jump between two daemon processes does not change it.
func TestMonitor_WallClockJumpAcrossRestartKeepsTheWindow(t *testing.T) {
	p := DefaultHealthPolicy()
	r := newEpisodeRig(t, p)
	r.run(D, 3*time.Minute)

	jump := 5 * 365 * 24 * time.Hour
	r.now, r.boot = r.now.Add(jump), r.boot.Add(jump)
	r.restartDaemon()

	r.run(D, p.WedgeAfter-3*time.Minute)
	if len(r.events) != 0 {
		t.Fatalf("the clock jump was counted as unhealthy time: %q", r.events)
	}
	r.run(D, p.Interval)
	if r.count("restart") != 1 {
		t.Fatalf("events %q, want the app restart at WedgeAfter of uptime", r.events)
	}
}

// SIGTERM cancels a probe in flight, and the probe then reports unreachable.
// With a saved window that is already long enough and one failed probe in this
// process, taking that as the second would restart the vendor app while the
// daemon stops.
func TestMonitor_ProbeCutShortByShutdownIsNotABadProbe(t *testing.T) {
	p := DefaultHealthPolicy()
	r := newEpisodeRig(t, p)
	r.run(D, p.WedgeAfter)                      // the probes up to, not including, WedgeAfter
	r.now = r.now.Add(time.Minute - p.Interval) // the daemon is down: back 60 s after its last probe
	r.restartDaemon()
	r.run(D, p.Interval) // one real failed probe: a second would act
	before, err := os.ReadFile(r.m.deps.Episode.Path)
	if err != nil {
		t.Fatal(err)
	}
	published := len(r.published)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r.probe = U
	r.m.Tick(ctx)

	if len(r.events) != 0 || len(r.published) != published {
		t.Fatalf("a cancelled probe was acted on: events %q, published %d more", r.events, len(r.published)-published)
	}
	if after, _ := os.ReadFile(r.m.deps.Episode.Path); string(after) != string(before) {
		t.Fatalf("a cancelled probe changed the saved episode:\n%s\n%s", before, after)
	}

	// The next process acts on the window at its second real bad probe.
	r.restartDaemon()
	r.run(D, p.Interval)
	if len(r.events) != 0 {
		t.Fatalf("events %q, want no action on the first real bad probe", r.events)
	}
	r.run(D, p.Interval)
	if r.count("restart") != 1 {
		t.Fatalf("events %q, want the app restart on the second real bad probe", r.events)
	}
}

// A file from an earlier boot (a /run that is not tmpfs) starts no action, also
// when its times fit the new boot's uptime: the boot id is what tells them apart.
func TestMonitor_EpisodeFromAnEarlierBootIsNotActedOn(t *testing.T) {
	p := DefaultHealthPolicy()
	r := newEpisodeRig(t, p)
	r.boot = r.now.Add(-20 * time.Second) // a short boot
	r.run(D, 2*p.WedgeAfter)              // app restart done, the reboot is due on the next probe
	if r.count("restart") != 1 || r.count("reboot") != 0 {
		t.Fatalf("setup: events %q", r.events)
	}

	// The reader reboots, and the daemon of the new boot starts at the uptime
	// the old boot ended at.
	r.m.deps.Episode.Boot = func() (string, time.Duration, error) { return "boot-2", r.now.Sub(r.boot), nil }
	r.restartDaemon()
	if h := r.m.Health(); h.Wedged || h.Recovery != "" {
		t.Fatalf("health after the boot = %+v, want no episode", h)
	}

	r.run(D, p.WedgeAfter) // inside the new boot's own grace window
	if r.count("restart") != 1 || r.count("reboot") != 0 {
		t.Fatalf("acted on the episode of the earlier boot: %q", r.events)
	}
	if !r.saved() {
		t.Fatal("the new boot's own window was not saved")
	}
}
