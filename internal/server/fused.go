package server

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/render"
	"github.com/jmbrittain25/in-cluster-viz/internal/store"
)

// A fusion beside the tracker keeps entities of its own, each of which may lie
// in several of the tracker's tracks. This file answers for one entity: as
// believed at the selected time, which is the newest version issued by then, or
// as known now, which is the newest of all.

// fusedSet is the dataset of a run's fused tracks.
func fusedSet(set *store.Dataset) *store.Dataset {
	f := *set
	f.Name = store.Fused(set.Name)
	return &f
}

// entityVersions returns every version of an entity, oldest first.
func (s *Server) entityVersions(ctx context.Context, set *store.Dataset, id string) ([]store.Entity, error) {
	return fetch(ctx, s.d.cache, "versions|"+set.Key()+"|"+id, func() ([]store.Entity, int, time.Duration, error) {
		vs, err := s.st.EntityVersions(ctx, set.Name, id)
		ttl := 5 * time.Minute
		if set.Status != "ready" {
			ttl = 3 * time.Second
		}
		return vs, 400 * len(vs), ttl, err
	})
}

// believing is an entity as believed at a moment, or as known now, with all the
// files that belong to it.
type believing struct {
	versions []store.Entity // all of them, oldest first
	shown    int            // the version shown, in versions
	future   bool           // there was none yet at the selected time: this is the first
	rec      feed.EntityRecord
	before   int                     // a merged version holds nothing: what it was is taken from this version, if not 0
	items    []store.Item            // its files, oldest first
	spots    map[string][]store.Spot // where the tracker had its parts
	tied     map[string]bool
	by       time.Time // what had arrived and been said by then counts; zero for now
}

func (b *believing) row() *store.Entity { return &b.versions[b.shown] }

var errNoEntity = fmt.Errorf("%w: no such entity in this run", errNotFound)

// believed finds an entity at a moment and the files that belong to it.
func (s *Server) believed(ctx context.Context, set *store.Dataset, id string, at time.Time, now bool) (*believing, error) {
	vs, err := s.entityVersions(ctx, set, id)
	if err != nil {
		return nil, err
	}
	if len(vs) == 0 {
		return nil, errNoEntity
	}
	shown, future := len(vs)-1, false
	if !now {
		shown = -1
		for i := range vs {
			if !vs[i].Issued.After(at) {
				shown = i
			}
		}
		if shown < 0 {
			shown, future = 0, true
		}
	}
	key := fmt.Sprintf("believed|%s|%s|%d|%v", set.Key(), id, vs[shown].Version, now)
	b, err := fetch(ctx, s.d.cache, key, func() (*believing, int, time.Duration, error) {
		b := &believing{versions: vs, shown: shown, future: future}
		if !now {
			b.by = vs[shown].Issued
		}
		body, err := s.st.EntityBody(ctx, set.Name, id, vs[shown].Version)
		if err != nil {
			return nil, 0, 0, err
		}
		if err := json.Unmarshal(body, &b.rec); err != nil {
			return nil, 0, 0, err
		}
		if err := s.before(ctx, set, b); err != nil {
			return nil, 0, 0, err
		}
		f := store.EntityFiles{From: b.rec.FirstSeen, To: b.rec.LastSeen, By: b.by}
		f.System, f.Address, _ = strings.Cut(b.rec.Address, ":")
		if f.Address == "" {
			f.System, f.Address = "", f.System
		}
		for _, p := range b.rec.Parts {
			f.Stretches = append(f.Stretches, store.Stretch{Track: p.Track, From: p.From, To: p.To})
		}
		f.IDs = append(append(f.IDs, b.rec.Images...), b.rec.Loose...)
		for _, e := range b.rec.Emitters {
			f.IDs = append(f.IDs, e.ID)
		}
		// Its files and the places of its parts are asked for side by side.
		var spotErr error
		done := make(chan struct{})
		go func() { b.spots, spotErr = s.st.Stretches(ctx, set.Name, f.Stretches, b.by); close(done) }()
		b.items, err = s.st.ItemsOfEntity(ctx, set.Name, f)
		<-done
		if err = cmp.Or(err, spotErr); err != nil {
			return nil, 0, 0, err
		}
		// The images that its objects were found in belong to it too.
		var images []string
		for _, m := range b.items {
			if m.Feed == feed.Classification && m.Ref != "" && !slices.Contains(images, m.Ref) {
				images = append(images, m.Ref)
			}
		}
		more, err := s.st.ItemsByID(ctx, set.Name, images...)
		if err != nil {
			return nil, 0, 0, err
		}
		b.items = append(b.items, more...)
		slices.SortStableFunc(b.items, func(a, b store.Item) int { return a.Collected.Compare(b.Collected) })
		b.tied = make(map[string]bool, len(b.items))
		for _, m := range b.items {
			b.tied[m.ID] = true
		}
		ttl := lasting(set)
		if ttl > 0 {
			ttl = 5 * time.Second
		}
		n := 0
		for _, sp := range b.spots {
			n += len(sp)
		}
		return b, len(body) + len(b.items)*int(unsafe.Sizeof(store.Item{})+80) + n*int(unsafe.Sizeof(store.Spot{})), ttl, nil
	})
	return b, err
}

// before fills a merged version, which says only where it went, with what the
// newest version before it held: so that one can see what went into the other.
func (s *Server) before(ctx context.Context, set *store.Dataset, b *believing) error {
	r := &b.rec
	if r.Status != feed.EntityMerged || len(r.Parts)+len(r.Path) > 0 {
		return nil
	}
	for i := b.shown - 1; i >= 0; i-- {
		if b.versions[i].Status == feed.EntityMerged {
			continue
		}
		body, err := s.st.EntityBody(ctx, set.Name, r.Entity, b.versions[i].Version)
		if err != nil {
			return err
		}
		var was feed.EntityRecord
		if err := json.Unmarshal(body, &was); err != nil {
			return err
		}
		was.Entity, was.Version, was.Issued, was.Status, was.Into = r.Entity, r.Version, r.Issued, r.Status, r.Into
		was.SplitFrom, was.MergedFrom, was.SplitOff = r.SplitFrom, r.MergedFrom, r.SplitOff
		*r, b.before = was, b.versions[i].Version
		return nil
	}
	return nil
}

// focus is what the map draws of the entity in focus, if there is one. One that
// cannot be found leaves the map as it is.
func (s *Server) focus(ctx context.Context, q *request) (*render.Focus, error) {
	if q.focus == "" || !q.set.Run {
		return nil, nil
	}
	b, err := s.believed(ctx, q.set, q.focus, q.at, q.focusNow)
	if err == errNoEntity || err != nil && strings.Contains(err.Error(), "no such entity") {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	f := &render.Focus{Items: b.items, Tied: b.tied, Tracks: map[string]bool{b.rec.Entity: true}}
	for _, p := range b.rec.Parts {
		f.Tracks[p.Track] = true
	}
	return f, nil
}

// The answer for the entity panel.
type (
	partView struct {
		Track string    `json:"track"`
		Part  int       `json:"part"`
		From  time.Time `json:"from"`
		To    time.Time `json:"to"`
		Hits  int       `json:"hits"`
		Prob  float64   `json:"prob"`
		// Path is where the tracker had it: time in milliseconds, longitude, latitude.
		Path [][3]float64 `json:"path"`
	}
	guessView struct {
		Name  string  `json:"name"`
		Title string  `json:"title"`
		Prob  float64 `json:"prob"`
	}
	versionView struct {
		Version int       `json:"version"`
		Last    int       `json:"last"` // the last of the versions this row stands for
		Issued  time.Time `json:"issued"`
		Status  string    `json:"status"`
		Changes []string  `json:"changes"`
		Links   []string  `json:"links,omitempty"` // other entities that it names
		Shown   bool      `json:"shown,omitempty"`
		Later   bool      `json:"later,omitempty"` // issued after the selected time
	}
	relation struct {
		Entity string    `json:"entity"`
		Title  string    `json:"title"`
		Words  string    `json:"words"` // how it is related
		Status string    `json:"status"`
		At     time.Time `json:"at"` // when it was said
	}
	fileView struct {
		ID   string `json:"id"`
		Feed string `json:"feed"`
		T    int64  `json:"t"` // when it was measured
	}
	entityView struct {
		Entity   string               `json:"entity"`
		Title    string               `json:"title"`
		Note     string               `json:"note"`
		Version  int                  `json:"version"`
		Versions int                  `json:"versions"`
		Issued   time.Time            `json:"issued"`
		Status   string               `json:"status"`
		Into     string               `json:"into,omitempty"`
		Future   bool                 `json:"future,omitempty"`
		Newer    bool                 `json:"newer,omitempty"`  // a later version exists than the one shown
		Before   int                  `json:"before,omitempty"` // a merged one shows what this version held
		Domain   string               `json:"domain"`
		Classes  []guessView          `json:"classes"`
		Facts    []fact               `json:"facts"`
		Warnings []string             `json:"warnings,omitempty"`
		Parts    []partView           `json:"parts"`
		Path     [][4]float64         `json:"path"` // fused: milliseconds, longitude, latitude, sigma in metres
		First    time.Time            `json:"first"`
		Last     time.Time            `json:"last"`
		Lon      *float64             `json:"lon,omitempty"` // at the selected time, if it was seen around then
		Lat      *float64             `json:"lat,omitempty"`
		Counts   map[string]int       `json:"counts"`
		Radar    []int64              `json:"radar"`   // when its detections were measured
		Reports  []int64              `json:"reports"` // and its self reports
		Files    []fileView           `json:"files"`   // images, objects in them, signals
		Times    []int64              `json:"times"`   // when each version was issued, in milliseconds
		History  []versionView        `json:"history"`
		Related  []relation           `json:"related"`
		Settings *feed.EntitySettings `json:"settings,omitempty"`
		Box      [4]float64           `json:"box"` // west, south, east, north of all it did
	}
)

// fused answers for the panel of one entity.
func (s *Server) fused(w http.ResponseWriter, r *http.Request) error {
	q, err := s.parse(r)
	if err != nil {
		return err
	}
	if !q.set.Run {
		return badRequest("only runs of the simulator have entities")
	}
	if q.focus == "" {
		return badRequest("focus must name an entity")
	}
	b, err := s.believed(r.Context(), q.set, q.focus, q.at, q.focusNow)
	if err != nil {
		return err
	}
	row, rec := b.row(), &b.rec
	out := entityView{Entity: rec.Entity, Title: cmp.Or(rec.Name, rec.Entity), Version: rec.Version, Versions: len(b.versions), Issued: rec.Issued,
		Status: rec.Status, Into: rec.Into, Future: b.future, Before: b.before, Newer: b.shown < len(b.versions)-1, Domain: rec.Domain,
		First: rec.FirstSeen, Last: rec.LastSeen, Settings: rec.Settings, Counts: map[string]int{}, Radar: []int64{}, Reports: []int64{}, Files: []fileView{}}
	kind := ""
	if len(rec.Classes) > 0 {
		kind = lower(words(rec.Classes[0].Name))
	}
	switch rec.Status {
	case feed.EntityMerged:
		out.Note = "Merged into " + rec.Into
	case feed.EntityDormant:
		out.Note = "Dormant: not seen for longer than it may be"
	default:
		out.Note = cmp.Or(kind, rec.Domain+" entity")
	}
	if rec.Name != "" {
		out.Note = rec.Entity + " · " + out.Note
	}
	for i, g := range rec.Classes {
		if i < 4 {
			out.Classes = append(out.Classes, guessView{g.Name, words(g.Name), g.Prob})
		}
	}
	out.Facts = append(out.Facts, fact{"Seen", between(rec.FirstSeen, rec.LastSeen)})
	if rec.Length > 0 {
		out.Facts = append(out.Facts, fact{"Length", fmt.Sprintf("%.0f m ± %.*f", rec.Length, map[bool]int{true: 1}[rec.Sigma < 10], rec.Sigma)})
	}
	if rec.Name != "" {
		out.Facts = append(out.Facts, fact{"Name", rec.Name})
	}
	if rec.Address != "" {
		a := strings.NewReplacer(":", " ").Replace(rec.Address)
		if rec.AddressP > 0 {
			a += fmt.Sprintf(", %.0f%% sure", 100*rec.AddressP)
		}
		out.Facts = append(out.Facts, fact{"Address", a})
	}
	out.Facts = append(out.Facts, fact{"Self reports", strconv.Itoa(rec.Reports)})
	for _, k := range rec.Warnings {
		out.Warnings = append(out.Warnings, kindTitle(k))
	}
	if s := rec.Settings; s != nil {
		v := "horizon " + horizon(s.Horizon)
		if s.Threshold > 0 {
			v = "match ≥ " + strconv.FormatFloat(s.Threshold, 'f', -1, 64) + ", " + v
		}
		if s.Learned {
			v += ", learned"
		}
		out.Facts = append(out.Facts, fact{"Settings, " + strings.ReplaceAll(s.Level, ":", " "), v})
	}
	for _, v := range b.versions {
		out.Times = append(out.Times, v.Issued.UnixMilli())
	}
	box := geo.NoBox()
	for _, p := range rec.Path {
		out.Path = append(out.Path, [4]float64{float64(p.T), p.Lon, p.Lat, p.Sigma})
		box.Add(p.Lon, p.Lat)
	}
	if lon, lat, ok := placeAt(rec.Path, q.at); ok {
		out.Lon, out.Lat = &lon, &lat
	}
	// Where the tracker had each part.
	spots := b.spots
	for _, p := range rec.Parts {
		v := partView{Track: p.Track, Part: p.Part, From: p.From, To: p.To, Hits: p.Hits, Prob: p.Prob, Path: [][3]float64{}}
		for _, x := range spots[p.Track] {
			if x.T >= p.From.UnixMilli() && x.T <= p.To.UnixMilli() {
				v.Path = append(v.Path, [3]float64{float64(x.T), x.Lon, x.Lat})
				box.Add(x.Lon, x.Lat)
			}
		}
		v.Path = thinPath(v.Path, 1500)
		out.Parts = append(out.Parts, v)
	}
	for _, m := range b.items {
		out.Counts[m.Feed]++
		switch m.Feed {
		case feed.MTI:
			out.Radar = append(out.Radar, m.Collected.UnixMilli())
		case feed.SelfReports:
			out.Reports = append(out.Reports, m.Collected.UnixMilli())
		default:
			out.Files = append(out.Files, fileView{m.ID, m.Feed, m.Collected.UnixMilli()})
		}
		if m.Located {
			box.Add(m.Lon, m.Lat)
		}
	}
	if box.Lon0 <= box.Lon1 {
		out.Box = [4]float64{box.Lon0, box.Lat0, box.Lon1, box.Lat1}
	}
	out.History = history(b.versions, b.shown, q.at, q.focusNow)
	if out.Related, err = s.related(r.Context(), q.set, b.versions); err != nil {
		return err
	}
	_ = row
	return reply(w, out)
}

// placeAt is where a path was at a moment, if it was seen within a few minutes of it.
func placeAt(path []feed.EntityPlace, at time.Time) (lon, lat float64, ok bool) {
	t := at.UnixMilli()
	const near = 10 * 60e3
	n := len(path)
	if n == 0 || t < path[0].T-near || t > path[n-1].T+near {
		return 0, 0, false
	}
	i, _ := slices.BinarySearchFunc(path, t, func(p feed.EntityPlace, t int64) int { return cmp.Compare(p.T, t) })
	switch {
	case i == 0:
		return path[0].Lon, path[0].Lat, true
	case i == n:
		return path[n-1].Lon, path[n-1].Lat, true
	}
	a, b := path[i-1], path[i]
	k := float64(t-a.T) / float64(max(1, b.T-a.T))
	return a.Lon + math.Remainder(b.Lon-a.Lon, 360)*k, a.Lat + (b.Lat-a.Lat)*k, true
}

// thinPath keeps at most n points of a path, evenly.
func thinPath(p [][3]float64, n int) [][3]float64 {
	if len(p) <= n {
		return p
	}
	out := make([][3]float64, 0, n+1)
	for i := 0; i < len(p); i++ {
		if i*n/len(p) != (i+1)*n/len(p) || i == len(p)-1 {
			out = append(out, p[i])
		}
	}
	return out
}

// history says what changed with each version. Versions that only took in more
// of the same, such as detections and reports, are told as one.
func history(vs []store.Entity, shown int, at time.Time, now bool) []versionView {
	out := []versionView{}
	for i := range vs {
		v := &vs[i]
		var before *store.Entity
		if i > 0 {
			before = &vs[i-1]
			// A merged version holds nothing: what came after is told against
			// what it held before the merge.
			for j := i - 1; j >= 0 && before.Status == feed.EntityMerged && len(before.Tracks) == 0; j-- {
				if vs[j].Status != feed.EntityMerged || j == 0 {
					was := vs[j]
					was.Status, was.Into = vs[i-1].Status, vs[i-1].Into
					before = &was
				}
			}
		}
		ch, links, notable := changes(before, v)
		row := versionView{Version: v.Version, Last: v.Version, Issued: v.Issued, Status: v.Status, Changes: ch, Links: links,
			Shown: i == shown, Later: !now && v.Issued.After(at)}
		if n := len(out); !notable && n > 0 && out[n-1].Links == nil && len(out[n-1].Changes) > 0 && strings.HasPrefix(out[n-1].Changes[0], "More ") &&
			out[n-1].Later == row.Later && !row.Shown && !out[n-1].Shown {
			last := &out[n-1]
			last.Last = v.Version
			continue
		}
		out = append(out, row)
	}
	return out
}

// changes puts in words how a version differs from the one before, and says
// whether it is more than taking in more of the same.
func changes(a, b *store.Entity) (out []string, links []string, notable bool) {
	if a == nil {
		w := "First seen, in " + strings.Join(b.Tracks, ", ")
		if len(b.Tracks) == 0 {
			w = "First seen"
		}
		out = append(out, w)
		if b.SplitFrom != "" {
			out = append(out, "Split off from "+b.SplitFrom)
			links = append(links, b.SplitFrom)
		}
		return out, links, true
	}
	if b.Status != a.Status {
		switch b.Status {
		case feed.EntityMerged:
			out = append(out, "Merged into "+b.Into)
			links = append(links, b.Into)
		case feed.EntityDormant:
			out = append(out, "Dormant: not seen for longer than it may be")
		case feed.EntityOpen:
			if a.Status == feed.EntityMerged {
				out = append(out, "Its merge with "+a.Into+" was undone")
				links = append(links, a.Into)
			} else {
				out = append(out, "Seen again")
			}
		}
	}
	if b.Status == feed.EntityMerged {
		return out, links, true // it holds nothing more to compare
	}
	if b.SplitFrom != "" && !(a.Status == feed.EntityMerged && a.Into == b.SplitFrom) {
		out = append(out, "Split off from "+b.SplitFrom)
		links = append(links, b.SplitFrom)
	}
	if len(b.MergedFrom) > 0 {
		out = append(out, "Took in "+strings.Join(b.MergedFrom, ", "))
		links = append(links, b.MergedFrom...)
	}
	if len(b.SplitOff) > 0 {
		out = append(out, "Split off "+strings.Join(b.SplitOff, ", "))
		links = append(links, b.SplitOff...)
	}
	var took, lost []string
	for _, t := range b.Tracks {
		if !slices.Contains(a.Tracks, t) {
			took = append(took, t)
		}
	}
	for _, t := range a.Tracks {
		if !slices.Contains(b.Tracks, t) {
			lost = append(lost, t)
		}
	}
	if len(took) > 0 {
		out = append(out, "Joined track "+strings.Join(took, ", "))
	}
	if len(lost) > 0 {
		out = append(out, "Let go of track "+strings.Join(lost, ", "))
	}
	if len(took)+len(lost) == 0 && len(b.Parts) != len(a.Parts) {
		out = append(out, fmt.Sprintf("Now %d parts of tracks, was %d", len(b.Parts), len(a.Parts)))
	}
	if b.Class != a.Class && b.Class != "" {
		out = append(out, fmt.Sprintf("Taken for %s, %.0f%%", lower(words(b.Class)), 100*b.Prob))
	}
	if b.Name != a.Name && b.Name != "" {
		out = append(out, "Named "+b.Name)
	}
	if b.Address != a.Address {
		if b.Address == "" {
			out = append(out, "No longer matched to "+a.Address)
		} else {
			out = append(out, "Matched to "+b.Address)
		}
	}
	if b.Level != a.Level && b.Level != "" {
		out = append(out, "Settings of "+strings.ReplaceAll(b.Level, ":", " "))
	}
	if d := b.Images - a.Images; d != 0 {
		out = append(out, plural(d, "image"))
	}
	if d := b.Signals - a.Signals; d != 0 {
		out = append(out, plural(d, "signal"))
	}
	for _, w := range b.Warnings {
		if !slices.Contains(a.Warnings, w) {
			out = append(out, "Doubted: "+lower(kindTitle(w)))
		}
	}
	notable = len(out) > 0
	if !notable {
		out = append(out, "More detections or reports")
	}
	return out, links, notable
}

func plural(d int, what string) string {
	sign := "+"
	if d < 0 {
		sign = "−"
	}
	n := max(d, -d)
	if n != 1 {
		what += "s"
	}
	return fmt.Sprintf("%s%d %s", sign, n, what)
}

// related lists the entities that the versions of one name, with how.
func (s *Server) related(ctx context.Context, set *store.Dataset, vs []store.Entity) ([]relation, error) {
	out := []relation{}
	add := func(id, words string, at time.Time) {
		if id == "" || slices.ContainsFunc(out, func(r relation) bool { return r.Entity == id && r.Words == words }) {
			return
		}
		out = append(out, relation{Entity: id, Words: words, At: at})
	}
	for i, v := range vs {
		if i == 0 || !(vs[i-1].Status == feed.EntityMerged && vs[i-1].Into == v.SplitFrom) {
			add(v.SplitFrom, "split off from it", v.Issued)
		}
		for _, x := range v.MergedFrom {
			add(x, "went into this one", v.Issued)
		}
		for _, x := range v.SplitOff {
			add(x, "split off from this one", v.Issued)
		}
		if v.Status == feed.EntityMerged {
			add(v.Into, "this one went into it", v.Issued)
		}
		if i > 0 && vs[i-1].Status == feed.EntityMerged && v.Status != feed.EntityMerged {
			add(vs[i-1].Into, "a merge into it was undone", v.Issued)
		}
	}
	var ids []string
	for _, r := range out {
		ids = append(ids, r.Entity)
	}
	now, err := s.st.EntitiesAt(ctx, set.Name, ids, time.Time{})
	if err != nil {
		return nil, err
	}
	for i := range out {
		for _, e := range now {
			if e.Entity == out[i].Entity {
				out[i].Title, out[i].Status = cmp.Or(e.Name, words(e.Class)), e.Status
			}
		}
	}
	return out, nil
}

// entityTime is the moment at which entities are taken as believed: zero for as
// known now.
func (q *request) entityTime() time.Time {
	if q.focusNow {
		return time.Time{}
	}
	return q.at
}

// entityHit is a search result or a click for an entity.
func entityHit(e *store.Entity, track string) hit {
	note := "fused entity"
	if e.Class != "" {
		note += ", " + lower(words(e.Class))
	}
	switch {
	case track != "" && slices.Contains(e.Tracks, track):
		note += ", holds track " + track
	case len(e.Tracks) > 0:
		note += ", " + plural(len(e.Tracks), "track")[1:]
	}
	if e.Status != feed.EntityOpen {
		note += ", " + e.Status
	}
	title := e.Entity
	if e.Name != "" {
		title = e.Name + " · " + e.Entity
	}
	return hit{Kind: "entity", ID: e.Entity, Title: title, Note: note, Lon: e.Lon, Lat: e.Lat}
}

// between gives two times in UTC, the day only once if they share it.
func between(a, b time.Time) string {
	a, b = a.UTC(), b.UTC()
	if a.Format("20060102") == b.Format("20060102") {
		return a.Format("2 Jan 15:04:05") + " to " + b.Format("15:04:05")
	}
	return a.Format("2 Jan 15:04") + " to " + b.Format("2 Jan 15:04")
}

// horizon puts a number of seconds in words.
func horizon(s float64) string {
	switch {
	case s >= 48*3600:
		return strconv.FormatFloat(math.Round(s/86400*10)/10, 'f', -1, 64) + " days"
	case s >= 3600:
		return strconv.FormatFloat(math.Round(s/3600*10)/10, 'f', -1, 64) + " h"
	}
	return strconv.FormatFloat(math.Round(s/60), 'f', -1, 64) + " min"
}
