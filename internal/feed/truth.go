package feed

// The records under truth/, which only the simulator writes. A tracker never
// reads them; the map and whatever measures a tracker do.

// StateRow is one true state in truth/states. Kind is the domain it is in.
type StateRow struct {
	Object  string  `parquet:"object,dict"`
	Kind    string  `parquet:"type,dict"`
	T       int64   `parquet:"t,timestamp(millisecond),delta"`
	Lon     float64 `parquet:"lon"`
	Lat     float64 `parquet:"lat"`
	Alt     float32 `parquet:"alt"`
	VE      float32 `parquet:"ve"`
	VN      float32 `parquet:"vn"`
	VU      float32 `parquet:"vu"`
	Heading float32 `parquet:"heading_deg"`
	Pitch   float32 `parquet:"pitch_deg"`
	Roll    float32 `parquet:"roll_deg"`
	Class   string  `parquet:"class,dict"`
	Phase   string  `parquet:"phase,dict"`
	Site    string  `parquet:"site,dict"`
}

// LinkRow says which entity a file in the feeds came from: one row for each
// entity, or one with no entity for a false alarm.
type LinkRow struct {
	ID        string `parquet:"id"`
	Feed      string `parquet:"feed,dict"`
	Entity    string `parquet:"entity,dict"`
	Note      string `parquet:"note,dict"`
	Collected int64  `parquet:"collected,timestamp(millisecond)"`
	Available int64  `parquet:"available,timestamp(millisecond)"`
}

// Entry describes one entity in truth/entities.json.
type Entry struct {
	ID       string  `json:"id"`
	Class    string  `json:"class"`
	Title    string  `json:"title"`
	Kind     string  `json:"kind"`
	Persona  string  `json:"persona"`
	Name     string  `json:"name"`
	Callsign string  `json:"callsign"`
	Address  string  `json:"address"`
	Length   float64 `json:"length_m"`
	Width    float64 `json:"width_m"`
	Height   float64 `json:"height_m"`
	// Reports is how it reports itself, such as "sometimes AIS" or "never".
	Reports string `json:"self_reports"`
}

// Site is what readers need of a place in truth/sites.json, which also holds its layout.
type Site struct {
	ID, Name, Kind string
	Lon, Lat       float64
	Radius         float64 // metres
}
