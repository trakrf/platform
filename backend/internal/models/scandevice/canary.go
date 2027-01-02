package scandevice

import "time"

// CanaryState is what an antenna's canary tag says about it.
type CanaryState string

const (
	CanaryNone    CanaryState = "none"    // no canary read in the last CanaryRecentWindow
	CanaryLive    CanaryState = "live"    // read within CanarySilentAfter
	CanarySilent  CanaryState = "silent"  // was being read, then stopped
	CanaryUnknown CanaryState = "unknown" // stopped, but the whole reader is silent, so it says nothing about this antenna
	CanaryOff     CanaryState = "off"     // the antenna is turned off
)

const (
	// CanarySilentAfter is how long a canary may go unread before its antenna
	// is shown as failed. A healthy one is read about twice a second.
	CanarySilentAfter = 5 * time.Minute
	// CanaryRecentWindow is how long a silent canary keeps its antenna red. Past
	// it the tag is taken to have been removed for good.
	CanaryRecentWindow = 7 * 24 * time.Hour
	// CanaryMismatchWindow is how long another location's tag stays in the
	// mapping warning after its last read.
	CanaryMismatchWindow = time.Hour
)

// CanarySighting is the latest read on an antenna of a tag that belongs to a
// location. RSSI is nil when the reader sent none.
type CanarySighting struct {
	TagID        int       `json:"tag_id"`
	LocationID   int       `json:"location_id"`
	LocationName string    `json:"location_name"`
	LastSeenAt   time.Time `json:"last_seen_at"`
	RSSI         *int      `json:"rssi,omitempty"`
}

// AntennaCanary is one antenna's canary and any other location's tag read on it.
type AntennaCanary struct {
	ScanPointID int              `json:"scan_point_id"`
	AntennaPort int              `json:"antenna_port"`
	State       CanaryState      `json:"state"`
	Canary      *CanarySighting  `json:"canary,omitempty"`
	Mismatches  []CanarySighting `json:"mismatches"`
}

// ReaderCanaries is the canary view of a whole reader.
type ReaderCanaries struct {
	// AllSilent is true when the reader had canaries and every one has stopped:
	// inventory has halted, or reads do not reach the platform.
	AllSilent bool `json:"all_silent"`
	// ReaderSilentSince is set when nothing at all arrives from the reader.
	ReaderSilentSince *time.Time      `json:"reader_silent_since,omitempty"`
	Antennas          []AntennaCanary `json:"antennas"`
}

type ReaderCanariesResponse struct {
	Data ReaderCanaries `json:"data"`
}

// AntennaSightings is an antenna with every location tag read on it lately, as
// stored, newest first. LocationID is the antenna's own location, nil when it
// has none.
type AntennaSightings struct {
	ScanPointID, AntennaPort int
	Enabled                  bool
	LocationID               *int
	Sightings                []CanarySighting
}

// JudgeCanaries turns stored sightings into canary states at now.
// readerSilentSince is nil unless the reader itself has gone silent.
func JudgeCanaries(antennas []AntennaSightings, readerSilentSince *time.Time, now time.Time) ReaderCanaries {
	out := ReaderCanaries{ReaderSilentSince: readerSilentSince, Antennas: make([]AntennaCanary, 0, len(antennas))}
	live, stopped := 0, 0
	for _, a := range antennas {
		c := AntennaCanary{ScanPointID: a.ScanPointID, AntennaPort: a.AntennaPort, State: CanaryNone, Mismatches: []CanarySighting{}}
		for _, s := range a.Sightings {
			if a.LocationID != nil && s.LocationID == *a.LocationID {
				if c.Canary == nil {
					c.Canary = &s
				}
			} else if now.Sub(s.LastSeenAt) <= CanaryMismatchWindow {
				c.Mismatches = append(c.Mismatches, s)
			}
		}
		switch {
		case !a.Enabled:
			c.State = CanaryOff
		case c.Canary == nil || now.Sub(c.Canary.LastSeenAt) > CanaryRecentWindow:
		case now.Sub(c.Canary.LastSeenAt) <= CanarySilentAfter:
			c.State = CanaryLive
			live++
		case readerSilentSince != nil:
			c.State = CanaryUnknown
			stopped++
		default:
			c.State = CanarySilent
			stopped++
		}
		out.Antennas = append(out.Antennas, c)
	}
	out.AllSilent = live == 0 && stopped > 0
	return out
}
