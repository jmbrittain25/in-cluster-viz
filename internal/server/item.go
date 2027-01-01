package server

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"math"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/objstore"
	"github.com/jmbrittain25/in-cluster-viz/internal/render"
	"github.com/jmbrittain25/in-cluster-viz/internal/runs"
	"github.com/jmbrittain25/in-cluster-viz/internal/store"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// words turns a name such as marine_navigation_radar into words.
func words(id string) string {
	s := render.ClassTitle(id)
	if s != id || id == "" {
		return s
	}
	s = id
	for _, b := range []string{"x", "s", "c", "l"} {
		if t, ok := strings.CutSuffix(id, "_"+b); ok {
			s = t + "_(" + strings.ToUpper(b) + " band)"
		}
	}
	s = strings.ReplaceAll(s, "_", " ")
	return strings.ToUpper(s[:1]) + s[1:]
}

func lower(s string) string {
	if len(s) > 1 && (s[1] >= 'A' && s[1] <= 'Z' || s[1] == ' ') {
		return s // an abbreviation, or a letter such as that of L band
	}
	return strings.ToLower(s[:min(1, len(s))]) + s[min(1, len(s)):]
}

func itemTitle(m *store.Item) string {
	switch m.Feed {
	case feed.MTI:
		return "Radar detection by " + m.Sensor
	case feed.Signals:
		return [2]string{"Signal", words(m.Class)}[min(1, len(m.Class))]
	case feed.Imagery:
		return "Image of " + m.Name
	case feed.Classification:
		return fmt.Sprintf("%s, %.0f%% sure", words(m.Class), 100*m.Prob)
	case feed.SelfReports:
		return m.Name
	}
	return m.ID
}

func itemNote(m *store.Item) string {
	what := ""
	switch m.Feed {
	case feed.MTI:
		what = fmt.Sprintf("%s radar, %s", m.Level, along(float64(m.Speed)))
	case feed.Signals:
		what = map[string]string{"detection": "heard", "bearing": "bearing", "geolocation": "located"}[m.Level] + " by " + m.Sensor
	case feed.Imagery:
		what = map[string]string{"sar": "radar image", "optical": "optical image"}[m.Level] + " by " + m.Sensor
	case feed.Classification:
		what = "found in an image"
	case feed.SelfReports:
		what = m.Level + " self report"
	}
	return what + ", " + m.Collected.Format("15:04:05")
}

func along(rate float64) string {
	switch {
	case rate > 0.05:
		return fmt.Sprintf("moving away at %.1f m/s", rate)
	case rate < -0.05:
		return fmt.Sprintf("coming closer at %.1f m/s", -rate)
	}
	return "moving across the line of sight"
}

// speed gives a speed in m/s and in the unit that people use there.
func speed(v float64, kind string) string {
	if kind == "ground" {
		return fmt.Sprintf("%.1f m/s (%.0f km/h)", v, v*3.6)
	}
	return fmt.Sprintf("%.1f m/s (%.0f kn)", v, v*3600/1852)
}

// article puts the right article before a name.
// noted puts in words what the truth remarks about a file.
func noted(from, note string) string {
	if note == "" {
		return ""
	}
	if from == feed.Signals {
		what, slip, _ := strings.Cut(note, " ")
		out := "What was heard: " + article(lower(words(what))) + "."
		switch slip {
		case "pri_halved":
			out += " The pulse interval came out as half of the true one."
		case "pri_doubled":
			out += " The pulse interval came out as twice the true one."
		}
		return out
	}
	if t := map[string]string{
		"status_wrong":  "The status that it reports is wrong.",
		"rotating_part": "The echo came from a part that turns, such as a rotor, so its speed is not that of the whole.",
		"split":         "The classifier took one object for several.",
		"duplicate":     "The classifier reported this object twice.",
		"sea_spike":     "A false alarm: a breaking wave.",
		"spurious":      "A false signal: no emitter was there.",
	}[note]; t != "" || from == "" {
		return t
	}
	return words(note) + "."
}

func article(name string) string {
	// A letter that is said by its name, as in "an L band radar", has sounds of its own.
	if strings.ContainsRune("aeiouAEIOU", rune((name + " ")[0])) || len(name) > 1 && name[1] == ' ' && strings.ContainsRune("FHLMNRSX", rune(name[0])) {
		return "an " + name
	}
	return "a " + name
}

func micro(us float64) string {
	if us >= 10_000 {
		return fmt.Sprintf("%.1f ms", us/1000)
	}
	return fmt.Sprintf("%.1f µs", us)
}

func compass(deg float64) string {
	names := [8]string{"north", "north-east", "east", "south-east", "south", "south-west", "west", "north-west"}
	return names[int(math.Mod(deg+360+22.5, 360)/45)%8]
}

func degrees(v float64) string { return strconv.FormatFloat(v, 'f', 1, 64) + "°" }

func bearing(v float64) string { return fmt.Sprintf("%.1f° (%s)", v, compass(v)) }

// lasted puts a delay in words.
func lasted(d time.Duration) string {
	switch {
	case d < 0:
		return "none"
	case d < 90*time.Second:
		return fmt.Sprintf("%.1f s", d.Seconds())
	case d < 90*time.Minute:
		return fmt.Sprintf("%.0f min", d.Minutes())
	case d < 48*time.Hour:
		return fmt.Sprintf("%.1f h", d.Hours())
	}
	return fmt.Sprintf("%.1f days", d.Hours()/24)
}

// extent is the part of a range profile that stands out from the noise.
type extent struct {
	From      float64 `json:"from"` // metres from the first bin
	To        float64 `json:"to"`
	Metres    float64 `json:"metres"`
	Threshold float64 `json:"threshold"` // dBsm
}

// standOut finds the echoes of the target in a profile: from the first to the
// last bin that is 10 dB over the mean noise and within 30 dB of the peak, which
// leaves out the sidelobes of strong points. One noise bin in 20,000 is as high.
// It walks out from the peak and stops at a gap of 15 m or a third of what it
// has, so that a lone spike far away does not count.
func standOut(h feed.HRR) *extent {
	if len(h.Profile) == 0 || h.BinSpacing <= 0 {
		return nil
	}
	peak := 0
	for i, v := range h.Profile {
		if v > h.Profile[peak] {
			peak = i
		}
	}
	limit := max(h.Noise+10, float64(h.Profile[peak])-30)
	if float64(h.Profile[peak]) < limit {
		return nil
	}
	lo, hi := peak, peak
	walk := func(step int) {
		gap := 0
		for i := peak + step; i >= 0 && i < len(h.Profile); i += step {
			gap++
			if float64(h.Profile[i]) >= limit {
				lo, hi, gap = min(lo, i), max(hi, i), 0
			} else if float64(gap)*h.BinSpacing > max(15, float64(hi-lo)*h.BinSpacing/3) {
				return
			}
		}
	}
	walk(-1)
	walk(1)
	return &extent{From: float64(lo) * h.BinSpacing, To: float64(hi+1) * h.BinSpacing, Metres: float64(hi-lo+1) * h.BinSpacing, Threshold: limit}
}

// answer is what a popup shows of one file.
type answer struct {
	Feed      string    `json:"feed"`
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Summary   string    `json:"summary"`
	Collected time.Time `json:"collected"`
	Available time.Time `json:"available"`
	Delay     string    `json:"delay"`
	Sensor    string    `json:"sensor"`
	Kind      string    `json:"kind"`
	Key       string    `json:"key"`
	Size      int64     `json:"size"`
	Lon       float64   `json:"lon"`
	Lat       float64   `json:"lat"`
	Facts     []fact    `json:"facts"`
	Data      any       `json:"data"` // the file itself, or the description of an image
	// Major and Minor are the half axes in metres of the area that holds the
	// true place with the chosen confidence, and Angle that of the major one,
	// clockwise from north.
	Major   float64           `json:"major,omitempty"`
	Minor   float64           `json:"minor,omitempty"`
	Angle   float64           `json:"angle,omitempty"`
	Conf    float64           `json:"conf,omitempty"`
	Extent  *extent           `json:"extent,omitempty"`
	Boxes   []boxed           `json:"boxes,omitempty"`
	Names   map[string]string `json:"names,omitempty"` // classes and emitters in words
	Sources []store.Item      `json:"sources,omitempty"`
	UsedBy  []store.TrackFile `json:"usedBy,omitempty"`
	Truth   *reality          `json:"truth,omitempty"`
	// Where it came from and how far that can be trusted, at the selected time.
	About *sourceReport `json:"about,omitempty"`
}

// boxed is an object that the classifier found in an image.
type boxed struct {
	ID    string     `json:"id"`
	Box   [4]float64 `json:"box"`
	Title string     `json:"title"`
	Prob  float32    `json:"prob"`
	Kind  string     `json:"kind"`
}

// reality is what the truth says about a file.
type reality struct {
	Known    bool   `json:"known"` // the truth goes this far
	Note     string `json:"note,omitempty"`
	Entities []real `json:"entities"`
}

type real struct {
	ID     string   `json:"id"`
	Title  string   `json:"title"`
	Name   string   `json:"name"`
	Facts  []fact   `json:"facts"`
	Error  *float64 `json:"error,omitempty"` // metres
	Inside *bool    `json:"inside,omitempty"`
	Right  *bool    `json:"right,omitempty"` // the likeliest class is the true one
	Length float64  `json:"length"`
}

func (s *Server) findItem(ctx context.Context, r *http.Request) (*store.Dataset, *store.Item, error) {
	set, err := s.d.dataset(ctx, r.PathValue("ds"))
	if err != nil {
		return nil, nil, err
	}
	id := r.PathValue("id")
	items, err := s.st.ItemsByID(ctx, set.Name, id)
	if err != nil {
		return nil, nil, err
	}
	if len(items) > 0 {
		return set, &items[0], nil
	}
	f, err := s.st.TrackFileByID(ctx, set.Name, id)
	if err != nil {
		return nil, nil, err
	}
	if f == nil {
		return nil, nil, errNoItem
	}
	return set, &store.Item{Feed: feed.Tracks, ID: f.ID, Key: f.Key, Collected: f.T, Available: f.Issued, Ref: f.Track}, nil
}

// item describes one measurement, from its file in S3.
func (s *Server) item(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	set, m, err := s.findItem(ctx, r)
	if err != nil {
		return err
	}
	conf := 0.95
	if c, err := strconv.ParseFloat(r.URL.Query().Get("conf"), 64); err == nil && c > 0 && c < 1 {
		conf = c
	}
	a := &answer{Feed: m.Feed, ID: m.ID, Title: itemTitle(m), Collected: m.Collected, Available: m.Available, Sensor: m.Sensor, Kind: m.Kind.String(), Key: m.Key, Size: m.Size, Lon: m.Lon, Lat: m.Lat, Conf: conf, Names: map[string]string{}}
	a.Delay = lasted(m.Available.Sub(m.Collected))
	var point *feed.TrackPoint // of a track file
	if m.Feed == feed.Imagery {
		d, err := runs.ReadImage(ctx, s.obj, m.Key)
		if err != nil {
			return gone(err)
		}
		a.Data = d
		if err := s.aboutImage(ctx, set, a, d); err != nil {
			return err
		}
	} else {
		b, _, err := s.obj.GetRange(ctx, m.Key, 0, 0)
		if err != nil {
			return gone(err)
		}
		a.Data, a.Size = json.RawMessage(b), int64(len(b))
		if m.Feed == feed.Tracks {
			point = &feed.TrackPoint{}
			if err := json.Unmarshal(b, point); err != nil {
				return err
			}
			if err := s.aboutPoint(ctx, set, a, point); err != nil {
				return err
			}
		} else {
			v, err := feed.Decode(m.Feed, b)
			if err != nil {
				return err
			}
			a.describe(v)
		}
	}
	if m.Feed != feed.Tracks {
		if a.UsedBy, err = s.st.UsedBy(ctx, set.Name, m.ID); err != nil {
			return err
		}
		if r.URL.Query().Get("truth") == "1" {
			if a.Truth, err = s.reality(ctx, set, m, a); err != nil {
				return err
			}
		}
	}
	if set.Run {
		q, err := s.parse(r)
		if err != nil {
			return err
		}
		if a.About, err = s.aboutSource(ctx, q, m, point, r.URL.Query().Get("truth") == "1" && set.Truth > 0); err != nil {
			return err
		}
	}
	return reply(w, a)
}

func gone(err error) error {
	if objstore.IsMissing(err) {
		return errGone
	}
	return err
}

func (a *answer) fact(name, value string) { a.Facts = append(a.Facts, fact{name, value}) }

// place adds a position with its uncertainty.
func (a *answer) place(p *feed.Position) {
	a.Lon, a.Lat = p.Lon, p.Lat
	c := p.ENU()
	major, minor, angle := geo.Ellipse(c[0], c[1], c[3])
	k := geo.Scale2D(a.Conf)
	a.Major, a.Minor, a.Angle = major*k, minor*k, math.Mod(450-angle/geo.Deg, 180)
	a.fact("Position", position(p.Lon, p.Lat))
	a.fact("Uncertainty", ellipse(float32(c[0]), float32(c[1]), float32(c[3]), a.Conf))
	a.fact("Altitude", height(float32(p.Alt), float32(c[5]), a.Conf))
}

func (a *answer) guesses(gs []feed.Guess) {
	for _, g := range gs {
		a.Names[g.Name] = words(g.Name)
	}
}

func (a *answer) describe(v any) {
	switch v := v.(type) {
	case *feed.Detection:
		looking := map[string]string{"ground": "vehicles on land", "maritime": "ships", "air": "aircraft"}[v.Mode]
		what := "something " + along(v.RangeRate)
		if a.Extent = standOut(v.HRR); a.Extent != nil {
			a.Summary = fmt.Sprintf(" The echo is about %.0f m long along the line of sight.", a.Extent.Metres)
			if a.Extent.Metres < 1 {
				a.Summary = " Only one point of it stands out of the noise, which says little about its length."
			}
		}
		a.Summary = fmt.Sprintf("Radar satellite %s saw %s, while it searched for %s. The radar was to the %s, %.0f° above the horizon.", v.Sensor, what, looking, compass(v.LookBearing), v.Grazing) + a.Summary
		a.place(&v.Position)
		a.fact("Range rate", fmt.Sprintf("%+.2f ± %.2f m/s", v.RangeRate, v.RateSigma))
		a.fact("Radar cross-section", fmt.Sprintf("%.1f ± %.1f dBsm (%s m²)", v.RCS, v.RCSSigma, short(math.Pow(10, v.RCS/10))))
		a.fact("Signal to noise", fmt.Sprintf("%.1f dB", v.SNR))
		a.fact("Range", fmt.Sprintf("%.1f km ± %.1f m", v.Range/1000, v.RangeSigma))
		a.fact("Across the beam", fmt.Sprintf("± %.0f m", v.CrossSigma))
		a.fact("Bearing to the radar", bearing(v.LookBearing))
		a.fact("Grazing angle", degrees(v.Grazing))
		a.fact("Radar", fmt.Sprintf("%.2f GHz, %s, %.2f s look", v.Frequency/1e9, v.Polarization, v.DwellSeconds))
		a.fact("Profile", fmt.Sprintf("%.0f MHz, %.2f m resolution", v.HRR.Bandwidth/1e6, v.HRR.Resolution))
		a.fact("Look", v.Dwell)
	case *feed.Signal:
		a.guesses(v.Emitters)
		who := "an emitter"
		if len(v.Emitters) > 0 {
			who = fmt.Sprintf("an emitter that is most likely %s", article(lower(words(v.Emitters[0].Name))))
		}
		by := "Satellite " + strings.Join(v.Collectors, ", ")
		if len(v.Collectors) > 1 {
			by = "Satellites " + strings.Join(v.Collectors, ", ")
		}
		switch v.Level {
		case "bearing":
			a.Summary = fmt.Sprintf("%s heard %s and measured its direction. It lies somewhere along that line.", by, who)
		case "geolocation":
			a.Summary = fmt.Sprintf("%s heard %s and located it.", by, who)
		default:
			a.Summary = fmt.Sprintf("%s heard %s, somewhere within the region that it can hear.", by, who)
		}
		if d := v.Available.Sub(v.Collected); d > 0 {
			a.Summary += " The news took " + lasted(d) + " to arrive."
		}
		if v.Position != nil {
			a.place(v.Position)
			by := cmp.Or(v.Method, "not said")
			if strings.HasPrefix(by, "TDOA/FDOA") {
				by = fmt.Sprintf("differences in time and frequency between %d satellites", len(v.Collectors))
			}
			a.fact("Located by", by)
		}
		if v.Bearing != nil {
			a.fact("Bearing", fmt.Sprintf("%s ± %.2f°", bearing(v.Bearing.Azimuth), v.Bearing.Sigma))
		}
		p := v.Params
		a.fact("Frequency", fmt.Sprintf("%.3f MHz ± %.3f", p.Frequency, p.FrequencySigma))
		a.fact("Bandwidth", fmt.Sprintf("%.2f MHz", p.Bandwidth))
		if p.PRI > 0 {
			a.fact("Pulse interval", fmt.Sprintf("%s (%.0f a second), %s", micro(p.PRI), 1e6/p.PRI, p.PRIType))
			a.fact("Pulse width", fmt.Sprintf("%.2f µs", p.PulseWidth))
			a.fact("Pulses heard", strconv.Itoa(p.Pulses))
		}
		scan := p.ScanType
		if p.ScanPeriod > 0 {
			scan += fmt.Sprintf(", once every %.1f s", p.ScanPeriod)
		}
		a.fact("Scan", cmp.Or(scan, "not seen"))
		a.fact("Received", fmt.Sprintf("%.0f dBm, %.1f dB over noise", p.Power, p.SNR))
		a.fact("Heard for", lasted(v.End.Sub(v.Collected)))
	case *feed.Classified:
		a.guesses(v.Classes)
		a.Summary = "The classifier found an object in an image"
		if len(v.Classes) > 0 {
			a.Summary = fmt.Sprintf("The classifier found an object in an image and takes it for %s, with a probability of %.0f%%", article(lower(words(v.Classes[0].Name))), 100*v.Classes[0].Prob)
		}
		a.Summary += fmt.Sprintf(". It measures %.0f × %.0f m.", v.Length, v.Width)
		a.place(&v.Position)
		a.fact("Size", fmt.Sprintf("%.1f × %.1f m", v.Length, v.Width))
		a.fact("Long axis", fmt.Sprintf("%.0f° or %.0f°", v.Heading, v.Heading+180))
		a.fact("It is an object", fmt.Sprintf("%.0f%% sure", 100*v.Confidence))
		a.fact("Domain", words(v.Domain))
		a.fact("Classifier", v.Sensor)
	case *feed.Report:
		name := cmp.Or(v.Name, v.Callsign, v.Address)
		a.Summary = fmt.Sprintf("%s reported its own position over %s: %s, heading %s.", name, v.System, speed(v.Speed, v.Domain), compass(v.Course))
		if v.Speed < 0.3 {
			a.Summary = fmt.Sprintf("%s reported its own position over %s. It was not moving.", name, v.System)
		}
		a.place(&v.Position)
		a.fact("Speed", speed(v.Speed, v.Domain))
		a.fact("Course", bearing(v.Course))
		if v.Heading != nil {
			a.fact("Heading", bearing(*v.Heading))
		}
		if v.Climb != 0 {
			a.fact("Climb", fmt.Sprintf("%+.1f m/s", v.Climb))
		}
		a.fact("Received by", v.Sensor)
	}
}

// short writes a number with two or three digits that count.
func short(v float64) string {
	switch {
	case v >= 1e6:
		return fmt.Sprintf("%.1f million", v/1e6)
	case v >= 100:
		return fmt.Sprintf("%.0f", v)
	case v >= 1:
		return fmt.Sprintf("%.1f", v)
	}
	return strconv.FormatFloat(v, 'g', 2, 64)
}

func (s *Server) aboutImage(ctx context.Context, set *store.Dataset, a *answer, d *feed.Image) error {
	what := "a photograph"
	if d.Kind == "sar" {
		what = "a radar image"
	}
	a.Lon, a.Lat = (d.Corners[0][0]+d.Corners[2][0])/2, (d.Corners[0][1]+d.Corners[2][1])/2
	found, err := s.st.ItemsOf(ctx, set.Name, d.ID)
	if err != nil {
		return err
	}
	n := map[wire.Kind]int{}
	for _, m := range found {
		n[m.Kind]++
	}
	a.Summary = fmt.Sprintf("Satellite %s took %s of %s. It arrived %s later.", d.Sensor, what, d.Target, lasted(d.Available.Sub(d.Collected)))
	switch len(found) {
	case 0:
		a.Summary += " No object found in it has been delivered yet."
	case 1:
		a.Summary += " The classifier found one object in it."
	default:
		a.Summary += fmt.Sprintf(" The classifier found %d objects in it.", len(found))
	}
	a.fact("Position", position(a.Lon, a.Lat))
	a.fact("Covers", fmt.Sprintf("%.1f × %.1f km", float64(d.Width)*d.GSD/1000, float64(d.Height)*d.GSD/1000))
	a.fact("Pixels", fmt.Sprintf("%d × %d, %d bits", d.Width, d.Height, d.Bits))
	a.fact("Pixel size", fmt.Sprintf("%.2f m", d.GSD))
	a.fact("Resolution", fmt.Sprintf("%.2f m", d.Resolution))
	a.fact("Off straight down", degrees(d.OffNadir))
	a.fact("Bearing to the satellite", bearing(d.LookBearing))
	a.fact("Placed on the map", fmt.Sprintf("± %.0f m", d.GeoSigma*geo.Scale2D(a.Conf)))
	if d.Kind == "sar" {
		a.fact("Radar", fmt.Sprintf("%.2f GHz, %s, grazing %.0f°", d.Frequency/1e9, d.Polarization, d.Grazing))
	} else {
		a.fact("Sun", fmt.Sprintf("%.0f° up, in the %s", d.SunElevation, compass(d.SunAzimuth)))
		a.fact("Cloud", fmt.Sprintf("%.0f%%", 100*d.Cloud))
	}
	a.fact("Task", d.Task)
	return nil
}

// boxes lists what the classifier found in an image, with its place in it. That
// is only in the files, so it is a request of its own, after the picture.
func (s *Server) boxes(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	set, m, err := s.findItem(ctx, r)
	if err != nil {
		return err
	}
	found, err := s.st.ItemsOf(ctx, set.Name, m.ID)
	if err != nil {
		return err
	}
	out, err := fetch(ctx, s.files, fmt.Sprintf("boxes|%s|%s|%d", set.Key(), m.ID, len(found)), func() ([]boxed, int, time.Duration, error) {
		out := make([]boxed, len(found))
		err := each(ctx, len(found), 16, func(ctx context.Context, i int) error {
			b, _, err := s.obj.GetRange(ctx, found[i].Key, 0, 0)
			if err != nil {
				return gone(err)
			}
			v := &feed.Classified{}
			if err := json.Unmarshal(b, v); err != nil {
				return err
			}
			out[i] = boxed{ID: v.ID, Box: v.Box, Title: words(found[i].Class), Prob: found[i].Prob, Kind: v.Domain}
			return nil
		})
		return out, 200 * len(out), 10 * time.Minute, err
	})
	if err != nil {
		return err
	}
	return reply(w, out)
}

func (s *Server) aboutPoint(ctx context.Context, set *store.Dataset, a *answer, p *feed.TrackPoint) error {
	a.guesses(p.Classes)
	a.Title, a.Kind, a.Sensor = "Track "+p.ID, p.Kind.String(), "tracker"
	what := p.Kind.String() + " object"
	if len(p.Classes) > 0 {
		what = fmt.Sprintf("%s (%.0f%%)", lower(words(p.Classes[0].Name)), 100*p.Classes[0].Prob)
	}
	r := geo.ENU(p.Lon, p.Lat)
	v := geo.Vec3{float64(p.Vel[0]), float64(p.Vel[1]), float64(p.Vel[2])}.Mul(&r)
	over := math.Hypot(v[0], v[1])
	course := math.Mod(math.Atan2(v[0], v[1])/geo.Deg+360, 360)
	a.Summary = fmt.Sprintf("What the tracker believed at this time: %s, moving %s at %s.", article(what), compass(course), speed(over, a.Kind))
	switch p.Status {
	case "dropped":
		a.Summary = "The tracker gave this track up: nothing fitted it any more."
	case "coasting":
		a.Summary += " Nothing has been seen of it for a while, so this is a prediction."
	}
	c := p.Cov
	pos := feed.Position{Lon: p.Lon, Lat: p.Lat, Alt: float64(p.Alt), Cov: [6]float64{float64(c[0]), float64(c[1]), float64(c[2]), float64(c[6]), float64(c[7]), float64(c[11])}}
	if p.Name != "" {
		a.fact("Name", p.Name)
	}
	if len(p.Names) > 0 {
		a.fact("Address", strings.Join(p.Names, ", "))
	}
	a.fact("Status", words(p.Status))
	if len(p.Warnings) > 0 {
		a.fact("Flagged for", kinds(nil, p.Warnings))
	}
	a.place(&pos)
	a.fact("Speed", speed(over, a.Kind))
	a.fact("Course", bearing(course))
	a.fact("Measurements so far", strconv.Itoa(p.Hits))
	var err error
	if a.Sources, err = s.st.ItemsByID(ctx, set.Name, p.Sources[:min(len(p.Sources), 100)]...); err != nil {
		return err
	}
	slices.SortFunc(a.Sources, func(x, y store.Item) int { return x.Collected.Compare(y.Collected) })
	for i := range a.Sources {
		a.Sources[i].Name = itemNote(&a.Sources[i])
	}
	return nil
}

// reality looks up which entities a file came from, and how far off it was.
func (s *Server) reality(ctx context.Context, set *store.Dataset, m *store.Item, a *answer) (*reality, error) {
	out := &reality{Entities: []real{}}
	ls, err := s.st.LinksOf(ctx, set.Name, m.ID)
	if err != nil {
		return nil, err
	}
	if len(ls) == 0 {
		out.Note = "The truth of this moment has yet to be written. The simulator saves it about once a minute."
		return out, nil
	}
	out.Known = true
	info, err := s.about(ctx, set)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, l := range ls {
		if l.Entity != "" {
			ids = append(ids, l.Entity)
		}
	}
	note := ls[0].Note
	if len(ids) == 0 {
		out.Note = "A false alarm: nothing was there."
		if note != "" && note != "false_alarm" {
			out.Note = cmp.Or(noted("", note), "Not an entity: "+strings.ReplaceAll(note, "_", " ")+".")
		}
		return out, nil
	}
	out.Note = noted(m.Feed, note)
	at, err := s.st.StatesAt(ctx, set.Name, m.Collected, ids...)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		e := info.entities[id]
		o := real{ID: id, Title: cmp.Or(e.Title, "Entity"), Name: e.Name, Length: e.Length}
		add := func(n, v string) { o.Facts = append(o.Facts, fact{n, v}) }
		st, ok := at[id]
		if ok && m.Located {
			d := geo.Distance(m.Lon, m.Lat, st.Lon, st.Lat)
			o.Error = &d
			e, n := geo.Offset(m.Lon, m.Lat, st.Lon, st.Lat)
			ee, en, nn := float64(m.EE), float64(m.EN), float64(m.NN)
			if det := ee*nn - en*en; det > 0 {
				k := geo.Scale2D(a.Conf)
				in := (nn*e*e-2*en*e*n+ee*n*n)/det <= k*k
				o.Inside = &in
			}
		}
		if m.Feed == feed.Classification {
			right := m.Class == e.Class
			o.Right = &right
		}
		add("Size", fmt.Sprintf("%.1f × %.1f × %.1f m", e.Length, e.Width, e.Height))
		add("Role", cmp.Or(e.Persona, "unknown")+", "+e.Kind)
		if ok {
			add("Speed", speed(st.Speed, st.Kind.String()))
			if st.Speed >= 0.1 { // what stands still has no course
				add("Course", bearing(math.Mod(math.Atan2(st.VE, st.VN)/geo.Deg+360, 360)))
			}
			phase := st.Phase
			if p, ok := info.sites[st.Site]; ok {
				phase += " at " + p.Name
			}
			add("Doing", phase)
			if m.Feed == feed.MTI {
				// What the radar should have measured of this motion.
				if d, ok := a.Data.(json.RawMessage); ok {
					v := &feed.Detection{}
					if json.Unmarshal(d, v) == nil {
						b, g := v.LookBearing*geo.Deg, v.Grazing*geo.Deg
						add("True range rate", fmt.Sprintf("%+.2f m/s without climb", -(st.VE*math.Sin(b)+st.VN*math.Cos(b))*math.Cos(g)))
						aspect := math.Abs(math.Remainder(v.LookBearing-st.Heading, 360))
						add("Seen from", fmt.Sprintf("%.0f° off its nose", aspect))
						h := math.Abs(e.Length*math.Cos(aspect*geo.Deg)*math.Cos(g)) + math.Abs(e.Width*math.Sin(aspect*geo.Deg)*math.Cos(g)) + e.Height*math.Sin(g)
						add("Length in sight", fmt.Sprintf("%.0f m at most", h))
					}
				}
			}
		}
		out.Entities = append(out.Entities, o)
	}
	return out, nil
}

// raw sends the file as it is in S3.
func (s *Server) raw(w http.ResponseWriter, r *http.Request) error {
	_, m, err := s.findItem(r.Context(), r)
	if err != nil {
		return err
	}
	b, _, err := s.obj.GetRange(r.Context(), m.Key, 0, 0)
	if err != nil {
		return gone(err)
	}
	kind := "application/json"
	if strings.HasSuffix(m.Key, ".tif") {
		kind = "image/tiff"
	}
	w.Header().Set("Content-Type", kind)
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", path.Base(m.Key)))
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	_, err = w.Write(b)
	return err
}

// picture sends a raw image, or a box of it, as something a browser can show.
func (s *Server) picture(w http.ResponseWriter, r *http.Request) error {
	_, m, err := s.findItem(r.Context(), r)
	if err != nil {
		return err
	}
	if m.Feed != feed.Imagery {
		return badRequest("only images have a picture")
	}
	v := r.URL.Query()
	px := 1024
	if t := v.Get("px"); t != "" {
		if px, err = strconv.Atoi(t); err != nil || px < 16 || px > 2048 {
			return badRequest("px must be from 16 to 2048")
		}
	}
	var box *[4]int
	if t := v.Get("box"); t != "" {
		parts := strings.Split(t, ",")
		box = &[4]int{}
		if len(parts) != 4 {
			return badRequest("box must be left,top,right,bottom")
		}
		for i, p := range parts {
			if box[i], err = strconv.Atoi(p); err != nil {
				return badRequest("box must hold whole numbers")
			}
		}
	}
	desc, raw, err := s.rawImage(r.Context(), m.Key)
	if err != nil {
		return gone(err)
	}
	if box != nil && (box[2] <= max(0, box[0]) || box[3] <= max(0, box[1]) || box[0] >= desc.Width || box[1] >= desc.Height) {
		return badRequest("the box lies outside the image")
	}
	g, err := s.preview(r.Context(), m.Key, raw, px, box)
	if err != nil {
		return err
	}
	b, err := encodeGray(g)
	if err != nil {
		return err
	}
	return sendPNG(w, b, "private, max-age=600")
}

func encodeGray(g *image.Gray) ([]byte, error) {
	var b bytes.Buffer
	e := png.Encoder{CompressionLevel: png.BestSpeed}
	err := e.Encode(&b, g)
	return b.Bytes(), err
}
