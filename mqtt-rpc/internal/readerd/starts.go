package readerd

import (
	"encoding/json"
	"fmt"
	"os"
)

// DefaultStartsPath holds the count of daemon starts since the reader booted.
// It is in RAM, beside the wedge episode, so a reboot starts it again.
const DefaultStartsPath = "/run/mqtt-rpcd/starts.json"

type startsFile struct {
	BootID string `json:"boot_id"`
	Starts int    `json:"starts"`
}

// CountStart adds this daemon start to the reader's count since boot and
// returns the count, for the status document. A daemon in a restart loop then
// shows from outside the reader. On an error the count is 0: not known.
func CountStart() (int, error) {
	id, _, err := procBoot()
	if err != nil {
		return 0, fmt.Errorf("readerd: count daemon start: %w", err)
	}
	return countStart(DefaultStartsPath, id)
}

// countStart counts from zero when the file is missing, is not valid, or is
// from another boot (a /run that is not tmpfs).
func countStart(path, bootID string) (int, error) {
	var f startsFile
	b, _ := os.ReadFile(path)
	if json.Unmarshal(b, &f) != nil || f.BootID != bootID {
		f = startsFile{BootID: bootID}
	}
	f.Starts++
	b, _ = json.Marshal(f)
	if err := replaceFile(path, b); err != nil {
		return 0, fmt.Errorf("readerd: count daemon start: %w", err)
	}
	return f.Starts, nil
}
