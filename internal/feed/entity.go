package feed

import "time"

// What the fusion beside a tracker holds of each entity. A tracker's track IDs
// may change while the tracker changes its mind, and one entity may lie in
// several of its tracks, one after the other. The fusion keeps an ID of its own
// for the entity: it is never renumbered and never given to another entity.
//
// Each change of an entity is a new version, written to <fusion>/entities/ with
// a key as made by Key. Versions are never changed or removed, so what was
// believed at any time can be read again: for each entity, the newest version
// issued by then.

// Statuses of an entity record.
const (
	// EntityOpen is an entity that is being followed.
	EntityOpen = "open"
	// EntityMerged turned out to be another entity, Into. It is the last version,
	// unless the fusion changes its mind again: then a later version is open.
	EntityMerged = "merged"
	// EntityDormant has not been seen for longer than its horizon and is no
	// longer joined by place and motion. One that reports itself comes back by
	// its address, with a new open version.
	EntityDormant = "dormant"
)

// EntityRecord is one version of an entity.
type EntityRecord struct {
	Entity  string    `json:"entity"` // the fusion's own ID: stable, never reused
	Version int       `json:"version"`
	Issued  time.Time `json:"issued"` // when this was believed first
	Status  string    `json:"status"` // EntityOpen, EntityMerged or EntityDormant
	Into    string    `json:"into,omitempty"`

	// What became of the identity with this version.
	SplitFrom  string   `json:"split_from,omitempty"`  // in its first version: the entity that it was split off from
	MergedFrom []string `json:"merged_from,omitempty"` // entities that went into this one with this version
	SplitOff   []string `json:"split_off,omitempty"`   // entities split off from this one with this version

	Domain    string    `json:"domain"`
	Classes   []Guess   `json:"classes"`
	Length    float64   `json:"length_m"`
	Sigma     float64   `json:"length_sigma_m"`
	Name      string    `json:"name,omitempty"`
	Address   string    `json:"address,omitempty"` // system and address of its self reports, as "AIS:237000001"
	AddressP  float64   `json:"address_probability,omitempty"`
	FirstSeen time.Time `json:"first_seen"`
	LastSeen  time.Time `json:"last_seen"`
	// Settings that applied to it when this version was made.
	Settings *EntitySettings `json:"settings,omitempty"`
	// Library is the ID of the library of radar signatures that the evidence
	// of class and size came from.
	Library string `json:"library,omitempty"`

	// Parts are the stretches of the tracker's tracks that are this entity, in
	// order of time. Track is the tracker's own ID, so one entity often has
	// parts of several tracks.
	Parts    []EntityPart    `json:"parts"`
	Emitters []EntityEmitter `json:"emitters,omitempty"`
	Images   []string        `json:"images,omitempty"` // IDs of the classifications of it in images
	Reports  int             `json:"reports"`
	Warnings []string        `json:"warnings,omitempty"`                 // kinds of Finding on what it says of itself
	Loose    []string        `json:"detections_without_track,omitempty"` // detections that no track took
	Sides    []EntitySide    `json:"radar_looks,omitempty"`              // from which sides radar saw it, over all passes
	Path     []EntityPlace   `json:"path"`                               // smoothed with all that is known by now
}

// EntityPart is one stretch of one track of the tracker. The detections of it
// are the sources of the track's points from From to To.
type EntityPart struct {
	Track string    `json:"track"`
	Part  int       `json:"part"` // the fusion cuts tracks where they are in doubt; this counts the pieces of one track
	From  time.Time `json:"from"`
	To    time.Time `json:"to"`
	Hits  int       `json:"detections"`
	Prob  float64   `json:"probability"` // that it follows the part before it in this list
}

// EntityEmitter is a signal that the entity is taken to have sent.
type EntityEmitter struct {
	Type       string  `json:"type"`
	Freq       float64 `json:"frequency_mhz"`
	SF         float64 `json:"frequency_sigma_mhz"`
	PRI        float64 `json:"pri_us"` // 0 without pulses
	SP         float64 `json:"pri_sigma_us"`
	ID         string  `json:"signal"`
	Confidence float64 `json:"probability"` // that this entity sent it
}

// EntitySide is how radar saw an entity from one side.
type EntitySide struct {
	Az  float64 `json:"azimuth_deg"` // from the bow, 0 to 180: left and right look the same
	El  float64 `json:"elevation_deg"`
	N   int     `json:"looks"`
	RCS float64 `json:"rcs_dbsm"` // mean of the decibels
}

// EntityPlace is one place of an entity's history.
type EntityPlace struct {
	T     int64   `json:"t"` // Unix milliseconds
	Lon   float64 `json:"lon"`
	Lat   float64 `json:"lat"`
	Speed float64 `json:"speed_mps"`
	Sigma float64 `json:"sigma_m"` // of the place, per axis
}

// EntitySettings are the settings of the fusion that applied to an entity:
// how long it may go unseen and still be joined, how sure a join must be, and
// at which level they were set (global, or a domain, type or class).
type EntitySettings struct {
	Level     string  `json:"level"` // as "global", "domain:maritime", "type:ship", "class:cargo"
	Horizon   float64 `json:"horizon_s"`
	Threshold float64 `json:"match_threshold"` // least probability for a join
	Learned   bool    `json:"learned,omitempty"`
}
