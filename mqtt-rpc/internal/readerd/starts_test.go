package readerd

import (
	"os"
	"path/filepath"
	"testing"
)

func startsPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "mqtt-rpcd", "starts.json")
}

func wantStarts(t *testing.T, path, bootID string, want int) {
	t.Helper()
	if n, err := countStart(path, bootID); err != nil || n != want {
		t.Fatalf("countStart = %d, %v; want %d", n, err, want)
	}
}

func TestCountStart_MissingCounterStartsAtOne(t *testing.T) {
	path := startsPath(t)
	wantStarts(t, path, "boot-1", 1)
	wantStarts(t, path, "boot-1", 2)
	wantStarts(t, path, "boot-1", 3)
}

func TestCountStart_CorruptCounterStartsAtOne(t *testing.T) {
	path := startsPath(t)
	wantStarts(t, path, "boot-1", 1)
	if err := os.WriteFile(path, []byte(`{"boot_id":"boot-1","sta`), 0o644); err != nil {
		t.Fatal(err)
	}
	wantStarts(t, path, "boot-1", 1)
	wantStarts(t, path, "boot-1", 2)
}

// The count is of starts since boot, also where /run is not tmpfs.
func TestCountStart_AnotherBootStartsAtOne(t *testing.T) {
	path := startsPath(t)
	wantStarts(t, path, "boot-1", 1)
	wantStarts(t, path, "boot-1", 2)
	wantStarts(t, path, "boot-2", 1)
}

// A count that cannot be kept is reported as not known, never as 1.
func TestCountStart_UnwritableCounterIsNotKnown(t *testing.T) {
	notADir := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(notADir, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if n, err := countStart(filepath.Join(notADir, "starts.json"), "boot-1"); err == nil || n != 0 {
		t.Fatalf("countStart = %d, %v; want 0 and an error", n, err)
	}
}
