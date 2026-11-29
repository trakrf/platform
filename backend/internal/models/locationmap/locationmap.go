// Package locationmap holds the location-map shapes: a map image on a parent
// location, and the pins that place its descendant locations on that image.
package locationmap

import "time"

// MaxImageBytes caps a map image (decoded). The migration's CHECK holds the
// same number.
const MaxImageBytes = 5 * 1024 * 1024

// Pin places a location on a map, as a percentage (0–100) of the image's
// width and height rather than pixels, so a re-exported image at another
// resolution keeps every pin in place.
type Pin struct {
	LocationID int     `json:"location_id"`
	XPct       float64 `json:"x_pct"`
	YPct       float64 `json:"y_pct"`
}

// Map is a location's map image metadata plus its pins. The image bytes are
// served separately.
type Map struct {
	LocationID   int       `json:"location_id"`
	LocationName string    `json:"location_name"`
	ContentType  string    `json:"content_type"`
	ByteSize     int       `json:"byte_size"`
	SHA256       string    `json:"sha256"`
	UpdatedAt    time.Time `json:"updated_at"`
	Pins         []Pin     `json:"pins"`
}

// Summary is one entry in the org's list of maps.
type Summary struct {
	LocationID   int       `json:"location_id"`
	LocationName string    `json:"location_name"`
	PinCount     int       `json:"pin_count"`
	UpdatedAt    time.Time `json:"updated_at"`
}
