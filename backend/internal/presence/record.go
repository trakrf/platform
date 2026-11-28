package presence

import "time"

// Kind is what a Record says.
type Kind string

const (
	// KindPosition: where the asset is now.
	KindPosition Kind = "position"
	// KindNotHeard: the asset has aged out of every location; LocationID is the
	// last live room and LastHeardAt when it was last heard anywhere.
	KindNotHeard Kind = "not_heard"
)

// Source is what produced a Record. More than one producer feeds one feed.
type Source string

const (
	SourceRSSIArbiter Source = "rssi_arbiter" // BLE gateways under zone arbitration
	SourceFixedReader Source = "fixed_reader" // reads passed through, e.g. CS463
	SourceStored      Source = "stored"       // snapshot fallback: not heard since a restart
	SourceAoA         Source = "aoa"          // reserved: Bluetooth AoA positioning
)

// Record is one asset's live position: the contract of the snapshot and the
// change feed (ADR 0028). It carries positions, not room changes, so a
// coordinate producer (AoA) fits without a second stream.
type Record struct {
	Kind       Kind      `json:"kind"`
	OrgID      int       `json:"-"`
	AssetID    int       `json:"asset_id"`
	ObservedAt time.Time `json:"observed_at"`
	Source     Source    `json:"source"`
	// LocationID is the live room. Always present.
	LocationID int `json:"location_id"`
	// Confidence is 0-1: the live room's lead over the runner-up divided by the
	// confident lead (6 dB), 1 when no other room is heard. 0 for a stored
	// fallback.
	Confidence float64 `json:"confidence"`
	// AlternateLocationID is the runner-up room, set only while the lead is
	// under the uncertainty threshold (3 dB): the map shades both rooms.
	AlternateLocationID *int `json:"alternate_location_id,omitempty"`
	// StoredLocationID is the strict-tier room, so a client can tell live from
	// stored. Nil when no stored location is known.
	StoredLocationID *int       `json:"stored_location_id"`
	LastHeardAt      *time.Time `json:"last_heard_at,omitempty"`

	// Reserved for coordinate producers; unset until then. Coordinates are site
	// meters in the positioning engine's frame, never image percentages.
	MapLocationID *int     `json:"map_location_id,omitempty"`
	XM            *float64 `json:"x_m,omitempty"`
	YM            *float64 `json:"y_m,omitempty"`
	AccuracyM     *float64 `json:"accuracy_m,omitempty"`
}

// ObservedRead is one committed read as the live tier sees it.
type ObservedRead struct {
	AssetID, ScanPointID int
	LocationID           *int
	RSSI                 int
	ReaderAt             time.Time // the reader's clock; zero if it has none
	ScanPoint            Overrides // the scan point's tier
}

// Observation is one committed scan, handed to the live tier after commit.
type Observation struct {
	OrgID      int
	DeviceType string
	ReceivedAt time.Time
	Reads      []ObservedRead
	// Live is the arbiter's live room per asset; nil for a device type that is
	// not arbitrated, whose reads pass through.
	Live map[int]Live
	// Stored is each asset's stored location after the scan, where known.
	Stored map[int]int
}
