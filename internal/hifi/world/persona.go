package world

import (
	"fmt"
	"math/rand/v2"

	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// Every name, call sign and number here is invented. Numbers have the form of
// real ones, with the country codes of the region (ITU maritime identification
// digits; ICAO address blocks), so that decoders see plausible data.

var flags = []struct {
	mid  int    // MMSI country code
	icao uint32 // first address of the state's block
	reg  string // aircraft registration prefix
	at   int    // weight
}{
	{237, 0x468000, "SX", 5}, {239, 0x468800, "SX", 3}, {271, 0x4B8000, "TC", 8}, {209, 0x4C8000, "5B", 3}, {622, 0x010000, "SU", 5},
	{450, 0x748000, "OD", 2}, {428, 0x738000, "4X", 3}, {438, 0x740000, "JY", 2}, {248, 0x4D2000, "9H", 2}, {636, 0x050000, "A8", 2}, {352, 0x0C2000, "HP", 2}, {538, 0x900000, "V7", 2},
}

// Words for ships: weather, birds, stones and virtues, joined at random.
var (
	first = []string{"Amber", "Azure", "Boreal", "Calm", "Cedar", "Copper", "Coral", "Dawn", "Eastern", "Ember", "Gentle", "Golden", "Granite", "Halcyon", "Indigo", "Ivory", "Jade", "Laurel", "Lunar", "Marble", "Misty", "Noble", "Olive", "Opal", "Quiet", "Saffron", "Scarlet", "Silver", "Solar", "Sturdy", "Tidal", "Umber", "Verdant", "Western", "Winter"}
	last  = []string{"Albatross", "Anchor", "Beacon", "Bittern", "Breeze", "Compass", "Cormorant", "Crest", "Current", "Curlew", "Drifter", "Egret", "Gannet", "Harbour", "Heron", "Horizon", "Kestrel", "Lantern", "Meridian", "Osprey", "Pelican", "Petrel", "Pioneer", "Plover", "Promise", "Ranger", "Reef", "Sextant", "Spirit", "Summit", "Tern", "Trader", "Venture", "Voyager", "Willet"}
	lines = []string{"KVX", "QZA", "ZEP", "NIM", "OQL", "VRD", "TQX", "HZN"} // airlines that do not exist
	firms = []string{"Kestrel Haulage", "Blue Lantern Freight", "Cedar Gate Logistics", "Quickstone Couriers", "Meridian Bulk", "Olive Road Transport", "Saffron Lines", "Granite Works"}
)

// dress gives an entity its size, persona and identity. The numbers in names and
// addresses come from ids: made from the entity's number, they would tell its
// place in the list, and with it its class, to whoever reads a self report.
func dress(e *Entity, r, ids *rand.Rand, taken map[string]bool) {
	c := e.Class
	k := 1 + 0.045*r.NormFloat64()
	k = max(0.91, min(1.09, k))
	e.Length, e.Width, e.Height = c.Length*k, c.Width*(0.5*k+0.5), c.Height*(0.5*k+0.5)
	if c.Kind != wire.Maritime { // these come in standard sizes
		e.Length = c.Length * max(0.95, min(1.05, k))
	}
	pick := func(s []string) string { return s[r.IntN(len(s))] }
	sum := 0
	flag := flags[0]
	for _, f := range flags {
		if sum += f.at; r.IntN(sum) < f.at {
			flag = f
		}
	}
	e.Persona = Civil
	x := r.Float64()
	switch c.ID {
	case "tracked_vehicle", "radar_vehicle", "frigate", "fighter", "drone", "transport", "amphibious_vehicle":
		e.Persona = Military
	case "patrol_boat":
		e.Persona = Government
	case "helicopter":
		if x < 0.35 {
			e.Persona = Military
		} else if x < 0.6 {
			e.Persona = Government
		}
	case "seaplane":
		if x < 0.35 {
			e.Persona = Government // fire fighting and rescue
		}
	case "fast_boat":
		if x < 0.25 {
			e.Persona = Covert
		} else if x < 0.4 {
			e.Persona = Government
		}
	case "airliner", "widebody", "turboprop", "ferry":
	case "business_jet", "light_aircraft":
		if x < 0.04 {
			e.Persona = Covert
		} else if x < 0.1 {
			e.Persona = Government
		}
	case "car", "pickup", "box_truck", "bus", "tractor_trailer":
		if x < 0.02 {
			e.Persona = Covert
		} else if x < 0.06 {
			e.Persona = Government
		}
	default: // merchant ships and fishing boats
		if x < 0.05 {
			e.Persona = Covert
		}
	}
	unique := func(address func() string) string {
		a := address()
		for taken[a] {
			a = address()
		}
		taken[a] = true
		return a
	}
	switch c.Kind {
	case wire.Maritime:
		e.Name = pick(first) + " " + pick(last)
		e.Callsign = fmt.Sprintf("%c%c%c%d", 'A'+r.IntN(26), 'A'+r.IntN(26), 'A'+r.IntN(26), r.IntN(10))
		e.Address = unique(func() string { return fmt.Sprintf("%d%06d", flag.mid, ids.IntN(1000000)) })
		if e.Persona == Military {
			e.Name = fmt.Sprintf("Warship %d", 100+ids.IntN(800))
		} else if e.Persona == Government {
			e.Name = fmt.Sprintf("Coast Guard %d", 100+ids.IntN(800))
		}
	case wire.Air:
		e.Address = unique(func() string { return fmt.Sprintf("%06X", flag.icao+ids.Uint32N(2048)) })
		reg := fmt.Sprintf("%s-%c%c%c", flag.reg, 'A'+r.IntN(26), 'A'+r.IntN(26), 'A'+r.IntN(26))
		e.Name, e.Callsign = reg, reg
		switch {
		case e.Persona == Military:
			e.Name = fmt.Sprintf("Air Force %03d", ids.IntN(1000))
			e.Callsign = fmt.Sprintf("%s%02d", pick([]string{"TALON", "RAVEN", "ATLAS", "SABRE", "ONYX"}), r.IntN(100))
		case c.ID == "airliner" || c.ID == "widebody" || c.ID == "turboprop":
			l := pick(lines)
			e.Name, e.Callsign = l+" "+reg, fmt.Sprintf("%s%d", l, 100+r.IntN(8900))
		}
	default:
		e.Address = unique(func() string { return fmt.Sprintf("%015d", 350000000000000+ids.Int64N(1e12)) }) // a fleet tracker's device number
		e.Name = pick(firms)
		if c.ID == "car" || c.ID == "pickup" {
			e.Name = "Private vehicle"
		}
		if e.Persona == Military {
			e.Name = fmt.Sprintf("Army %s", c.Title)
		}
		e.Callsign = fmt.Sprintf("%s %04d", flag.reg, ids.IntN(10000))
	}
}
