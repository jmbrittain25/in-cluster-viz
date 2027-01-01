package feed

import "time"

// What can be wrong with a feed: the simulator puts it in on purpose and writes
// it under truth/, and a consistency check beside a tracker tries to find it.

// The ways in which what an entity reports of itself can be false, and the other
// things that a check can find.
const (
	FalsePosition = "false_position" // reports a place where it is not
	CopiedID      = "copied_id"      // sends the address of another
	IDChange      = "id_change"      // takes another address
	FalseType     = "false_type"     // states another kind or size than it is
	SensorOff     = "offset"         // a sensor or provider places things with a constant error
	Overconfident = "overconfident"  // a classifier is surer than it has grounds to be
)

// Lie is one way in which an entity's own reports are false. truth/lies.json
// lists those of a run. A lie, once begun, lasts to the end of the run.
type Lie struct {
	Entity  string    `json:"entity"`
	Kind    string    `json:"kind"` // FalsePosition, CopiedID, IDChange or FalseType
	From    time.Time `json:"from"`
	Address string    `json:"address"`          // what it sends once it lies
	Own     string    `json:"own_address"`      // what is truly its own
	Victim  string    `json:"victim,omitempty"` // the entity whose address it takes
	Type    string    `json:"type,omitempty"`   // the kind that it states
	East    float64   `json:"east_m,omitempty"` // how far off the reported place is
	North   float64   `json:"north_m,omitempty"`
}

// SensorOffset is the constant error that the simulator gave a sensor's places.
// truth/offsets.json lists them.
type SensorOffset struct {
	Feed   string  `json:"feed"`
	Sensor string  `json:"sensor"`
	East   float64 `json:"east_m"`
	North  float64 `json:"north_m"`
}

// Finding is one conclusion of a consistency check, one file for each new or
// changed one, under <fusion>/consistency/ with names like those of the feeds.
//
// Source says who it is about. For what an entity reports of itself it is the
// system and address that it sends, such as AIS:237012345; Other is then the
// same for the address it had before, or for the one that shares it. For a
// sensor or a classifier it is the sensor field of its files, such as MTI-09 or
// ATR-SAR.
type Finding struct {
	ID        string    `json:"id"` // the same for all versions of one finding
	Version   int       `json:"version"`
	Issued    time.Time `json:"issued"`
	Since     time.Time `json:"since,omitzero"` // when the first measurement that shows it was made
	Kind      string    `json:"kind"`           // FalsePosition and the others above
	Feed      string    `json:"feed"`
	Source    string    `json:"source"`          // system:address, or sensor
	Other     string    `json:"other,omitempty"` // the earlier system:address, or who shares it
	Entity    string    `json:"entity,omitempty"`
	Prob      float64   `json:"probability"`
	Withdrawn bool      `json:"withdrawn,omitempty"` // no longer believed
	Detail    string    `json:"detail"`              // in words, for a person
	Files     []string  `json:"files,omitempty"`     // IDs of measurements that show it
	Lon       float64   `json:"lon,omitempty"`
	Lat       float64   `json:"lat,omitempty"`
}

// Claims whose trust is kept apart.
const (
	ClaimPosition = "position"
	ClaimClass    = "class" // kind and size
	ClaimIdentity = "identity"
)

// Trust is how far a feed, or one source of it, can be believed in one respect.
type Trust struct {
	Feed   string  `json:"feed"`
	Source string  `json:"source,omitempty"` // empty for the feed as a whole
	Claim  string  `json:"claim"`
	Trust  float64 `json:"trust"` // probability that what it says is sound, 0 to 1
	N      float64 `json:"observations"`
	Entity string  `json:"entity,omitempty"`
}

// Offset is the constant error that a check found in the places of a source.
type Offset struct {
	Feed    string  `json:"feed"`
	Source  string  `json:"source"`
	East    float64 `json:"east_m"`
	North   float64 `json:"north_m"`
	Sigma   float64 `json:"sigma_m"` // how well each axis is known
	N       int     `json:"observations"`
	Applied bool    `json:"applied"` // taken out of its places before they are used
}

// TrustAt is the trust of a feed, or of one source of it, at one moment, to show
// how it was learned.
type TrustAt struct {
	T      time.Time `json:"t"`
	Feed   string    `json:"feed"`
	Source string    `json:"source,omitempty"`
	Claim  string    `json:"claim"`
	Trust  float64   `json:"trust"`
	N      float64   `json:"observations"`
}

// TrustFile is <fusion>/trust.json: what a check believes now.
type TrustFile struct {
	Updated time.Time `json:"updated"` // simulated time
	Feeds   []Trust   `json:"feeds"`
	Sources []Trust   `json:"sources"` // those worth a look: low trust or many observations
	Offsets []Offset  `json:"offsets"`
	History []TrustAt `json:"history"` // of the feeds
	// SourceHistory is the same for the sources that have been doubted.
	SourceHistory []TrustAt `json:"source_history,omitempty"`
}
