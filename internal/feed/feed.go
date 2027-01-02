// Package feed defines the files that sensors deliver and that a tracker reads:
// one file per measurement, written under an S3 prefix at the moment it becomes
// available. docs/hifi/FEEDS.md in
// multi-int-sim describes the same for people.
//
// Conventions, for every feed: times are UTC. Positions are WGS84 degrees and
// metres above the ellipsoid, which the simulation takes to be sea level too.
// Vectors and covariances use Earth-fixed axes (ECEF), metres and seconds.
// Angles are degrees, bearings clockwise from true north. Files never say which
// true entity they come from; only the truth prefix knows.
package feed

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// The feeds. Each has a folder of its own under the input prefix.
const (
	MTI            = "mti"            // one radar detection of something that moves, with RCS and HRR
	Signals        = "signals"        // one interception of an emitter
	Imagery        = "imagery"        // one raw image, a GeoTIFF whose description tag holds an Image
	Classification = "classification" // one object that the automatic classifier found in an image
	SelfReports    = "self_reports"   // one position that an entity reported itself, such as AIS
	Tasks          = "tasks"          // one version of one planned collection: not a measurement
)

// Measurements lists the feeds that a tracker reads.
var Measurements = []string{MTI, Signals, Imagery, Classification, SelfReports}

// All lists every folder that the simulator publishes one file at a time to.
var All = append(append([]string{}, Measurements...), Tasks)

// Header starts every file.
type Header struct {
	ID        string    `json:"id"` // unique within a run
	Feed      string    `json:"feed"`
	Collected time.Time `json:"collected"` // when it was measured
	Available time.Time `json:"available"` // when this file was delivered
	Sensor    string    `json:"sensor"`    // satellite, network or algorithm
}

// Position is a measured place with its covariance: xx, xy, xz, yy, yz, zz.
type Position struct {
	Lon float64    `json:"lon"`
	Lat float64    `json:"lat"`
	Alt float64    `json:"alt"`
	Cov [6]float64 `json:"cov_ecef"`
}

// ENU gives the covariance in local east, north, up axes: ee, en, eu, nn, nu, uu.
func (p *Position) ENU() geo.Cov3 {
	r := geo.ENU(p.Lon, p.Lat)
	return geo.Cov3(p.Cov).Rotate(&r)
}

// FromENU makes a Position from a covariance in local axes.
func FromENU(lon, lat, alt float64, cov geo.Cov3) Position {
	r := geo.Transpose(geo.ENU(lon, lat))
	return Position{Lon: lon, Lat: lat, Alt: alt, Cov: cov.Rotate(&r)}
}

// Platform is where a sensor was when it measured.
type Platform struct {
	Pos geo.Vec3 `json:"pos_ecef"`
	Vel geo.Vec3 `json:"vel_ecef"`
}

// Detection is one MTI file.
type Detection struct {
	Header
	Mode     string   `json:"mode"`  // ground, maritime or air: what the radar searched for, not what it found
	Dwell    string   `json:"dwell"` // detections of one look share this
	Position Position `json:"position"`
	Platform Platform `json:"platform"`

	Range         float64 `json:"range_m"`
	RangeSigma    float64 `json:"range_sigma_m"`
	CrossSigma    float64 `json:"cross_range_sigma_m"` // across the beam, along the ground
	RangeRate     float64 `json:"range_rate_mps"`      // own motion of the radar removed; positive is moving away
	RateSigma     float64 `json:"range_rate_sigma_mps"`
	SNR           float64 `json:"snr_db"`
	RCS           float64 `json:"rcs_dbsm"`
	RCSSigma      float64 `json:"rcs_sigma_db"`
	Grazing       float64 `json:"grazing_deg"`          // elevation of the radar as seen from the target
	LookBearing   float64 `json:"bearing_to_radar_deg"` // from the target to the radar
	Frequency     float64 `json:"frequency_hz"`
	Polarization  string  `json:"polarization"`
	DwellSeconds  float64 `json:"dwell_s"`
	FalseAlarmPFA float64 `json:"pfa"`
	HRR           HRR     `json:"hrr"`
}

// HRR is a high range resolution profile: how strongly the target reflects at
// each step of range, nearest to the radar first.
type HRR struct {
	Bandwidth  float64   `json:"bandwidth_hz"`
	Resolution float64   `json:"resolution_m"`
	BinSpacing float64   `json:"bin_m"`
	Window     string    `json:"window"`
	RefBin     float64   `json:"ref_bin"`    // the bin that lies at range_m
	Noise      float64   `json:"noise_dbsm"` // mean noise in one bin
	Profile    []float32 `json:"profile_dbsm"`
}

// Signal is one signals file. How much it says about the place depends on the
// satellite: Level is detection (only that it was heard within Region), bearing
// (also a direction) or geolocation (also a Position).
type Signal struct {
	Header
	Level      string       `json:"level"`
	Collectors []string     `json:"collectors"`
	Platform   Platform     `json:"platform"` // of the first collector
	End        time.Time    `json:"end"`      // Collected is the start
	Params     SignalParams `json:"parameters"`
	// Emitters are the kinds of emitter that the parameters fit, likeliest first.
	Emitters []Guess      `json:"emitter_types"`
	Region   [][2]float64 `json:"region"` // lon, lat; not closed
	Bearing  *Bearing     `json:"bearing,omitempty"`
	Method   string       `json:"method,omitempty"` // how it was located
	Position *Position    `json:"position,omitempty"`
}

type SignalParams struct {
	Frequency      float64 `json:"frequency_mhz"`
	FrequencySigma float64 `json:"frequency_sigma_mhz"`
	Bandwidth      float64 `json:"bandwidth_mhz"`
	PRI            float64 `json:"pri_us"` // zero for signals without pulses
	PRISigma       float64 `json:"pri_sigma_us"`
	PRIType        string  `json:"pri_type"` // constant, stagger, jitter or none
	PulseWidth     float64 `json:"pulse_width_us"`
	ScanType       string  `json:"scan_type"`     // circular, sector, track, none
	ScanPeriod     float64 `json:"scan_period_s"` // zero if not seen long enough
	Power          float64 `json:"power_dbm"`     // received
	SNR            float64 `json:"snr_db"`
	Pulses         int     `json:"pulses"`
}

// Bearing is a line on the ground on which the emitter lies.
type Bearing struct {
	Azimuth float64      `json:"azimuth_deg"` // from the point below the satellite
	Sigma   float64      `json:"sigma_deg"`
	Line    [][2]float64 `json:"line"` // lon, lat, from below the satellite outwards
}

type Guess struct {
	Name string  `json:"name"`
	Prob float64 `json:"probability"`
}

// Image is the description of one raw image, in its GeoTIFF's description tag.
type Image struct {
	Header
	Kind   string `json:"kind"` // optical or sar
	Task   string `json:"task"`
	Target string `json:"target"` // name of the place that was asked for
	Width  int    `json:"width"`
	Height int    `json:"height"`
	// Corners are lon, lat of the image's upper left, upper right, lower right
	// and lower left corners.
	Corners      [4][2]float64 `json:"corners"`
	GSD          float64       `json:"gsd_m"`        // metres a pixel
	Resolution   float64       `json:"resolution_m"` // what it can tell apart
	Platform     Platform      `json:"platform"`
	OffNadir     float64       `json:"off_nadir_deg"`
	Grazing      float64       `json:"grazing_deg"`
	LookBearing  float64       `json:"bearing_to_sensor_deg"`
	SunElevation float64       `json:"sun_elevation_deg"`
	SunAzimuth   float64       `json:"sun_azimuth_deg"`
	Cloud        float64       `json:"cloud_fraction"`
	Bits         int           `json:"bits"`
	GeoSigma     float64       `json:"geolocation_sigma_m"` // one shift for the whole image, on each axis
	Polarization string        `json:"polarization,omitempty"`
	Frequency    float64       `json:"frequency_hz,omitempty"`
}

// Classified is one classification file.
type Classified struct {
	Header
	Image      string     `json:"image"`     // ID of the image it was found in
	ImageKey   string     `json:"image_key"` // object key of that image, relative to the input prefix
	Position   Position   `json:"position"`
	Box        [4]float64 `json:"box_px"`      // left, top, right, bottom in the image
	Heading    float64    `json:"heading_deg"` // of its long axis, 0 to 180: front and back are not told apart
	Length     float64    `json:"length_m"`
	Width      float64    `json:"width_m"`
	Domain     string     `json:"domain"`     // ground, maritime or air by kind of object: a parked aircraft is air
	Classes    []Guess    `json:"classes"`    // class IDs, likeliest first, adding up to 1
	Confidence float64    `json:"confidence"` // that there is an object at all
}

// Report is one self report file.
type Report struct {
	Header
	System   string   `json:"system"`  // AIS, ADS-B or FLEET
	Address  string   `json:"address"` // MMSI, ICAO address or device
	Name     string   `json:"name,omitempty"`
	Callsign string   `json:"callsign,omitempty"`
	Type     string   `json:"type,omitempty"` // as the entity states it
	Domain   string   `json:"domain"`
	Position Position `json:"position"`
	Speed    float64  `json:"speed_mps"`
	Course   float64  `json:"course_deg"`
	Heading  *float64 `json:"heading_deg,omitempty"`
	Climb    float64  `json:"climb_mps"`
	Status   string   `json:"status,omitempty"` // such as under way using engine
	Length   float64  `json:"length_m,omitempty"`
	Beam     float64  `json:"beam_m,omitempty"`
	// Aircraft measure height by air pressure against the standard atmosphere.
	// Position.Alt is geometric (GNSS) if AltSource says so, else that pressure
	// altitude, which can be wrong by hundreds of metres.
	PressureAlt float64 `json:"pressure_altitude_m,omitempty"`
	AltSource   string  `json:"altitude_source,omitempty"` // geometric or barometric
}

// TrackPoint is one track file: what the tracker believed about one track at
// one time. The first part is the message that the map takes on Kafka.
type TrackPoint struct {
	wire.Track
	Classes []Guess  `json:"classes,omitempty"`
	Name    string   `json:"name,omitempty"` // from self reports
	Names   []string `json:"addresses,omitempty"`
	Status  string   `json:"status,omitempty"`  // tentative, confirmed, coasting or dropped
	Sources []string `json:"sources,omitempty"` // IDs of the measurements used since the last point
	// Withdrawn are measurements that an earlier point of this track gave as
	// sources and that the tracker no longer takes to be of it, because it
	// changed its mind. Another track may name them again; the newest point that
	// names a measurement says where it belongs.
	Withdrawn []string `json:"withdrawn,omitempty"`
	Hits      int      `json:"hits,omitempty"`
	// Length and its deviation in metres, from trackers that estimate it.
	Length      float64 `json:"length_m,omitempty"`
	LengthSigma float64 `json:"length_sigma_m,omitempty"`
	// Close holds the sources that nearly went elsewhere: by how much the score of
	// this track was better than the next best choice, as a difference of log
	// likelihoods. From trackers that say so.
	Close map[string]float64 `json:"close,omitempty"`
	// Warnings are the kinds of finding about what the entity says of itself,
	// such as FalsePosition. From consistency checks.
	Warnings []string `json:"warnings,omitempty"`
	// Library is the ID of the library of radar signatures that classes and
	// length come from, if any did: a point is only comparable with others of
	// the same library.
	Library string `json:"library,omitempty"`
}

// Key is where a file goes under the input or output prefix: a folder for each
// minute in which files became available, so that new ones are quick to find.
func Key(folder string, available time.Time, id, ext string) string {
	a := available.UTC()
	return fmt.Sprintf("%s/%s/%s_%s.%s", folder, a.Format("20060102/1504"), a.Format("20060102T150405.000"), id, ext)
}

// File is what a key says about a file.
type File struct {
	Key       string // whole object key
	Feed      string
	ID        string
	Ext       string
	Available time.Time
	Size      int64
}

// ParseKey reads a key made by Key; prefix is the input or output prefix.
func ParseKey(prefix, key string) (File, error) {
	rest, ok := strings.CutPrefix(key, strings.TrimSuffix(prefix, "/")+"/")
	parts := strings.Split(rest, "/")
	if !ok || len(parts) != 4 {
		return File{}, fmt.Errorf("%s is not a feed file under %s", key, prefix)
	}
	ext := path.Ext(parts[3])
	at, id, ok := strings.Cut(strings.TrimSuffix(parts[3], ext), "_")
	t, err := time.Parse("20060102T150405.000", at)
	if !ok || id == "" || err != nil {
		return File{}, fmt.Errorf("%s: the name must be <time>_<id>.<extension>", key)
	}
	return File{Key: key, Feed: parts[0], ID: id, Ext: strings.TrimPrefix(ext, "."), Available: t}, nil
}

// Decode reads a file of any feed: a *Detection, *Signal, *Image, *Classified,
// *Report or *wire.Task. For an image it reads the description only.
func Decode(feedName string, data []byte) (any, error) {
	var v any
	switch feedName {
	case MTI:
		v = new(Detection)
	case Signals:
		v = new(Signal)
	case Classification:
		v = new(Classified)
	case SelfReports:
		v = new(Report)
	case Tasks:
		v = new(wire.Task)
	case Imagery:
		d, err := Description(data)
		if err != nil {
			return nil, err
		}
		v, data = new(Image), d
	default:
		return nil, errors.New("unknown feed " + feedName)
	}
	return v, json.Unmarshal(data, v)
}
