package server

// What consistency checks beside a tracker found and how far they trust the
// feeds and their sources, and, while the truth shows, what really was false.
// All of it is as of the selected time: only what had been said by then.

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/render"
	"github.com/jmbrittain25/in-cluster-viz/internal/store"
)

// quality is what is known about the data of a run.
type quality struct {
	findings []feed.Finding // every version: those of one together, oldest first
	trust    *feed.TrustFile
	lies     []feed.Lie
	offsets  []feed.SensorOffset
	// Whether the run holds a record of what was falsified at all: without one,
	// nothing can be said to be wrong.
	knowsLies, knowsOffsets bool
}

// checked says that a consistency check has looked at the run.
func (q *quality) checked() bool { return q.trust != nil || len(q.findings) > 0 }

func (s *Server) quality(ctx context.Context, set *store.Dataset) (*quality, error) {
	if !set.Run {
		return &quality{}, nil
	}
	return fetch(ctx, s.d.cache, "quality|"+set.Key(), func() (*quality, int, time.Duration, error) {
		q := &quality{}
		var err error
		if q.findings, err = s.st.Findings(ctx, set.Name); err != nil {
			return nil, 0, 0, err
		}
		size := 1000
		for i := range q.findings {
			size += 300 + len(q.findings[i].Detail) + 40*len(q.findings[i].Files)
		}
		var trust feed.TrustFile
		for kind, into := range map[string]any{store.DocTrust: &trust, store.DocLies: &q.lies, store.DocOffsets: &q.offsets} {
			docs, err := s.st.Docs(ctx, set.Name, kind)
			if err != nil {
				return nil, 0, 0, err
			}
			for _, d := range docs {
				size += 2 * len(d.Body)
				if err := json.Unmarshal(d.Body, into); err != nil {
					return nil, 0, 0, err
				}
				switch kind {
				case store.DocTrust:
					q.trust = &trust
				case store.DocLies:
					q.knowsLies = true
				case store.DocOffsets:
					q.knowsOffsets = true
				}
			}
		}
		ttl := 10 * time.Second
		if set.Status != "ready" {
			ttl = 2 * time.Second
		}
		return q, size, ttl, nil
	})
}

// at gives every finding as it stood at a moment, withdrawn or not, those that
// were issued last first.
func (q *quality) at(t time.Time) []feed.Finding {
	var out []feed.Finding
	for i := range q.findings {
		f := &q.findings[i]
		if f.Issued.After(t) {
			continue
		}
		if n := len(out); n > 0 && out[n-1].ID == f.ID {
			out[n-1] = *f // the versions come in order
		} else {
			out = append(out, *f)
		}
	}
	slices.SortStableFunc(out, func(a, b feed.Finding) int { return b.Issued.Compare(a.Issued) })
	return out
}

// open gives those that were still believed at a moment.
func (q *quality) open(t time.Time) []feed.Finding {
	return slices.DeleteFunc(q.at(t), func(f feed.Finding) bool { return f.Withdrawn })
}

// liesAt lists what had begun by a moment.
func (q *quality) liesAt(t time.Time) []feed.Lie {
	return slices.DeleteFunc(slices.Clone(q.lies), func(l feed.Lie) bool { return l.From.After(t) })
}

// doubt reports whether a finding says that what an entity reports of itself is
// false, rather than that a sensor or a classifier errs.
func doubt(kind string) bool {
	switch kind {
	case feed.FalsePosition, feed.CopiedID, feed.IDChange, feed.FalseType:
		return true
	}
	return false
}

// bare takes the system off an address: "AIS:237000001" of a track of the fusion
// and "AIS/237000001" of the basic tracker are "237000001" of a self report.
func bare(a string) string {
	return a[strings.LastIndexAny(a, ":/")+1:]
}

var kindTitles = map[string]string{
	feed.FalsePosition: "False position",
	feed.CopiedID:      "Copied address",
	feed.IDChange:      "Changed address",
	feed.FalseType:     "False type",
	feed.SensorOff:     "Sensor offset",
	feed.Overconfident: "Overconfident classifier",
}

// kindTitle is the name of a kind of finding.
func kindTitle(kind string) string {
	if t, ok := kindTitles[kind]; ok {
		return t
	}
	return words(kind)
}

// title says in a few words what a finding is about.
func title(f *feed.Finding) string {
	who := bare(f.Source)
	switch {
	case who == "":
		return kindTitle(f.Kind)
	case f.Kind == feed.IDChange && f.Other != "":
		return fmt.Sprintf("%s: %s, was %s", kindTitle(f.Kind), who, bare(f.Other))
	}
	return kindTitle(f.Kind) + ": " + who
}

// flagged is what the checks doubt of the things of one picture or lookup.
type flagged struct {
	tracks map[string][]*feed.Finding // by track ID
	items  map[string][]*feed.Finding // by file ID
	places []*feed.Finding            // those that none of them carries
}

// flag matches the doubts that are open to tracks and files. A finding marks the
// track of the entity that it names, or else the tracks that send its address.
// It marks the files that it names, and the newest self report of its address.
func flag(open []feed.Finding, tracks []store.Track, items []store.Item) flagged {
	out := flagged{tracks: map[string][]*feed.Finding{}, items: map[string][]*feed.Finding{}}
	there, sends := map[string]bool{}, map[string][]string{}
	for i := range tracks {
		there[tracks[i].ID] = true
		for _, a := range tracks[i].Note.Addresses {
			sends[bare(a)] = append(sends[bare(a)], tracks[i].ID)
		}
	}
	var files map[string][]*feed.Finding
	reports := map[string]string{} // the newest self report of each address
	if len(items) > 0 {
		files = map[string][]*feed.Finding{}
		newest := map[string]time.Time{}
		for i := range items {
			if m := &items[i]; m.Feed == feed.SelfReports && m.Address != "" && !m.Collected.Before(newest[m.Address]) {
				reports[m.Address], newest[m.Address] = m.ID, m.Collected
			}
		}
		for i := range items {
			files[items[i].ID] = nil
		}
	}
	for i := range open {
		f := &open[i]
		if !doubt(f.Kind) {
			continue
		}
		carried := false
		to := []string{f.Entity}
		if !there[f.Entity] {
			to = sends[bare(f.Source)]
		}
		for _, id := range to {
			out.tracks[id] = append(out.tracks[id], f)
			carried = true
		}
		for _, id := range f.Files {
			if _, ok := files[id]; ok {
				out.items[id] = append(out.items[id], f)
				carried = true
			}
		}
		if id, ok := reports[bare(f.Source)]; ok {
			if !slices.Contains(out.items[id], f) {
				out.items[id] = append(out.items[id], f)
			}
			carried = true
		}
		if !carried {
			out.places = append(out.places, f)
		}
	}
	return out
}

// kinds puts in words what is doubted, each thing once.
func kinds(fs []*feed.Finding, warnings []string) string {
	var out []string
	add := func(k string) {
		if t := lower(kindTitle(k)); !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	for _, f := range fs {
		add(f.Kind)
	}
	for _, w := range warnings {
		add(w)
	}
	return strings.Join(out, ", ")
}

// lieWords says what an entity does that is false.
func lieWords(l *feed.Lie, a *about) string {
	switch l.Kind {
	case feed.FalsePosition:
		d, to := math.Hypot(l.East, l.North), math.Mod(math.Atan2(l.East, l.North)/geo.Deg+360, 360)
		if d == 0 {
			return "reports places where it is not"
		}
		return fmt.Sprintf("reports places %s %s of where it is", metres(d), compass(to))
	case feed.CopiedID:
		if v := who(l.Victim, a); v != "" {
			return fmt.Sprintf("sends %s, the address of %s", bare(l.Address), v)
		}
		return "sends the address of another, " + bare(l.Address)
	case feed.IDChange:
		return fmt.Sprintf("sends %s instead of its own %s", bare(l.Address), bare(l.Own))
	case feed.FalseType:
		if l.Type != "" {
			return "says that it is " + article(lower(words(l.Type)))
		}
		return "states another type than it is"
	}
	return lower(kindTitle(l.Kind))
}

// who names an entity of the truth, given its ID or its address.
func who(id string, a *about) string {
	if id == "" {
		return ""
	}
	if a != nil {
		if e, ok := a.entities[id]; ok {
			return e.Name + " (" + id + ")"
		}
		for _, e := range a.entities {
			if e.Address == bare(id) {
				return e.Name + " (" + e.ID + ")"
			}
		}
	}
	return id
}

// offsetWords says how far off a source places things.
func offsetWords(east, north float64) string {
	part := func(v float64, up, down string) string {
		if v < 0 {
			return metres(-v) + " " + down
		}
		return metres(v) + " " + up
	}
	return part(east, "east", "west") + " and " + part(north, "north", "south")
}

// matches reports whether a lie is what a finding speaks of: it names the same
// address, or one of its files came from the liar.
func matches(f *feed.Finding, l *feed.Lie, from map[string][]string) bool {
	if l.From.After(f.Issued) {
		return false
	}
	for _, a := range []string{l.Address, l.Own} {
		if a != "" && (bare(f.Source) == bare(a) || f.Kind == feed.IDChange && bare(f.Other) == bare(a)) {
			return true
		}
	}
	for _, id := range f.Files {
		if slices.Contains(from[id], l.Entity) {
			return true
		}
	}
	return false
}

// verdict tells by the truth whether a finding is right: right, partly, wrong
// or unknown, and why. from gives the entities behind its files.
func (q *quality) verdict(f *feed.Finding, from map[string][]string, a *about) (verdict, why string) {
	switch {
	case f.Kind == feed.SensorOff && q.knowsOffsets:
		for _, o := range q.offsets {
			if o.Feed == f.Feed && o.Sensor == f.Source && math.Hypot(o.East, o.North) > 0 {
				return "right", "It really places things " + offsetWords(o.East, o.North) + " of where they are."
			}
		}
		return "wrong", "The simulator gave it no constant error."
	case !doubt(f.Kind) || !q.knowsLies:
		return "unknown", "The truth keeps no record of this."
	}
	var near *feed.Lie
	for i := range q.lies {
		if l := &q.lies[i]; matches(f, l, from) {
			near = l
			if l.Kind == f.Kind {
				break
			}
		}
	}
	switch {
	case near == nil:
		return "wrong", "Nothing was falsified here."
	case near.Kind != f.Kind:
		return "partly", "Something is false, but not this: " + who(near.Entity, a) + " " + lieWords(near, a) + "."
	}
	return "right", who(near.Entity, a) + " " + lieWords(near, a) + "."
}

// sources gives the entities behind some files.
func (s *Server) sources(ctx context.Context, set *store.Dataset, ids []string) (map[string][]string, error) {
	ls, err := s.st.LinksOf(ctx, set.Name, ids[:min(len(ids), 5000)]...)
	if err != nil {
		return nil, err
	}
	out := map[string][]string{}
	for _, l := range ls {
		if l.Entity != "" {
			out[l.ID] = append(out[l.ID], l.Entity)
		}
	}
	return out, nil
}

// findingView is a finding as the page shows it.
type findingView struct {
	feed.Finding
	Title string `json:"title"`
	// Where to go from it: the track of what it is about, or the newest self
	// report of its source.
	Track string `json:"track,omitempty"`
	Item  string `json:"item,omitempty"`
	// While the truth shows: right, partly, wrong or unknown, and why.
	Verdict string `json:"verdict,omitempty"`
	Why     string `json:"why,omitempty"`
}

// views puts findings as the page shows them, with where to go from each, and
// with the truth whether each is right.
func (s *Server) views(ctx context.Context, q *request, qual *quality, fs []feed.Finding, truth bool) ([]findingView, error) {
	out := make([]findingView, len(fs))
	if len(fs) == 0 {
		return out, nil
	}
	ts, err := s.d.tracksAt(ctx, q.set, q.at, false)
	if err != nil {
		return nil, err
	}
	var addresses, files []string
	for i := range fs {
		if doubt(fs[i].Kind) {
			addresses = append(addresses, bare(fs[i].Source))
		}
		files = append(files, fs[i].Files...)
	}
	senders, err := s.st.Senders(ctx, q.set.Name, addresses, q.at)
	if err != nil {
		return nil, err
	}
	var from map[string][]string
	var a *about
	if truth {
		slices.Sort(files)
		if from, err = s.sources(ctx, q.set, slices.Compact(files)); err != nil {
			return nil, err
		}
		if a, err = s.about(ctx, q.set); err != nil {
			return nil, err
		}
	}
	carried := flag(fs, ts, nil)
	track := map[string]string{}
	for id, of := range carried.tracks {
		for _, f := range of {
			if track[f.ID] == "" || id < track[f.ID] {
				track[f.ID] = id
			}
		}
	}
	for i := range fs {
		f := &fs[i]
		v := findingView{Finding: *f, Title: title(f), Track: track[f.ID]}
		if x, ok := senders[bare(f.Source)]; ok && doubt(f.Kind) {
			v.Item = x.Item
			if f.Lon == 0 && f.Lat == 0 {
				v.Lon, v.Lat = x.Lon, x.Lat
			}
		} else if len(f.Files) > 0 {
			v.Item = f.Files[len(f.Files)-1]
		}
		if truth {
			v.Verdict, v.Why = qual.verdict(f, from, a)
		}
		out[i] = v
	}
	return out, nil
}

// sourceTrust is a row of the trust in one source, with where to go to it.
type sourceTrust struct {
	feed.Trust
	Name  string  `json:"name,omitempty"`
	Track string  `json:"track,omitempty"`
	Item  string  `json:"item,omitempty"`
	Lon   float64 `json:"lon,omitempty"`
	Lat   float64 `json:"lat,omitempty"`
	// History is the trust in it up to the selected time, where it was kept.
	History []trustPoint `json:"history,omitempty"`
}

type trustPoint struct {
	T     time.Time `json:"t"`
	Trust float64   `json:"trust"`
}

type offsetView struct {
	feed.Offset
	// While the truth shows: what the simulator gave the source.
	True *[2]float64 `json:"true,omitempty"` // metres east and north
}

type lieView struct {
	Kind    string    `json:"kind"`
	Title   string    `json:"title"`
	Entity  string    `json:"entity"`
	From    time.Time `json:"from"`
	Words   string    `json:"words"`
	Address string    `json:"address"`
}

// trustAnswer is what the Trust window shows.
type trustAnswer struct {
	At      time.Time `json:"at"`
	Checked bool      `json:"checked"` // a consistency check has looked at the run
	// Updated is when the check wrote what it says of sources and offsets. Later
	// says that this was after the selected time: nothing older is known.
	Updated  time.Time      `json:"updated"`
	Later    bool           `json:"later,omitempty"`
	Feeds    []feed.Trust   `json:"feeds"`
	History  []feed.TrustAt `json:"history"` // up to the selected time
	Sources  []sourceTrust  `json:"sources"` // the least trusted first
	Offsets  []offsetView   `json:"offsets"`
	Findings []findingView  `json:"findings"`
	Total    int            `json:"total"` // of findings, of which Findings are the newest
	// While the truth shows.
	Truth    bool      `json:"truth,omitempty"`
	Missed   []lieView `json:"missed,omitempty"`   // what is false and no open finding says so
	Unfound  []lieView `json:"unfound,omitempty"`  // offsets that no finding says
	Verdicts [3]int    `json:"verdicts,omitempty"` // of the open findings: right, partly and wrong
}

// trustOf picks what was said of sources and offsets by a moment.
func (s *Server) trustOf(ctx context.Context, set *store.Dataset, qual *quality, at time.Time) (*feed.TrustFile, bool, error) {
	if qual.trust == nil || !qual.trust.Updated.After(at) {
		return qual.trust, false, nil
	}
	docs, err := s.st.TrustBefore(ctx, set.Name, at)
	if err != nil {
		return nil, false, err
	}
	for _, d := range docs {
		var t feed.TrustFile
		if err := json.Unmarshal(d.Body, &t); err != nil {
			return nil, false, err
		}
		if !t.Updated.After(at) {
			return &t, false, nil
		}
	}
	return qual.trust, true, nil
}

// feedTrust gives the trust of each feed in each claim at a moment: the newest
// of its history by then, or else what was said then.
func feedTrust(history []feed.TrustAt, then *feed.TrustFile, at time.Time) []feed.Trust {
	newest := map[[2]string]feed.TrustAt{}
	for _, h := range history {
		if k := [2]string{h.Feed, h.Claim}; !h.T.After(at) && !h.T.Before(newest[k].T) {
			newest[k] = h
		}
	}
	out := []feed.Trust{}
	for _, h := range newest {
		out = append(out, feed.Trust{Feed: h.Feed, Claim: h.Claim, Trust: h.Trust, N: h.N})
	}
	if then != nil && !then.Updated.After(at) {
		for _, t := range then.Feeds {
			if _, ok := newest[[2]string{t.Feed, t.Claim}]; !ok {
				out = append(out, t)
			}
		}
	}
	slices.SortFunc(out, func(a, b feed.Trust) int {
		return cmp.Or(strings.Compare(a.Feed, b.Feed), claimRank(a.Claim)-claimRank(b.Claim))
	})
	return out
}

// claimRank puts the claims in the order in which people see them.
func claimRank(c string) int {
	return slices.Index([]string{feed.ClaimPosition, feed.ClaimClass, feed.ClaimIdentity}, c)
}

// mostFindings bounds how many the Trust window lists.
const mostFindings = 400

// trust answers for the Trust window.
func (s *Server) trust(w http.ResponseWriter, r *http.Request) error {
	q, err := s.parse(r)
	if err != nil {
		return err
	}
	if !q.set.Run {
		return badRequest("only runs of the simulator have data quality")
	}
	ctx := r.Context()
	qual, err := s.quality(ctx, q.set)
	if err != nil {
		return err
	}
	truth := r.URL.Query().Get("truth") == "1" && q.set.Truth > 0
	out := trustAnswer{At: q.at, Checked: qual.checked(), Truth: truth, History: []feed.TrustAt{}, Sources: []sourceTrust{}, Offsets: []offsetView{}, Findings: []findingView{}}
	then, later, err := s.trustOf(ctx, q.set, qual, q.at)
	if err != nil {
		return err
	}
	if qual.trust != nil {
		for _, h := range qual.trust.History {
			if !h.T.After(q.at) {
				out.History = append(out.History, h)
			}
		}
		slices.SortStableFunc(out.History, func(a, b feed.TrustAt) int { return a.T.Compare(b.T) })
	}
	out.Feeds = feedTrust(out.History, then, q.at)
	all := qual.at(q.at)
	out.Total = len(all)
	if out.Findings, err = s.views(ctx, q, qual, all[:min(len(all), mostFindings)], truth); err != nil {
		return err
	}
	if then != nil {
		out.Updated, out.Later = then.Updated, later
		if err := s.sourceRows(ctx, q, qual, then, &out, truth); err != nil {
			return err
		}
	}
	if truth {
		if err := s.judge(ctx, q, qual, &out); err != nil {
			return err
		}
	}
	return reply(w, out)
}

// sourceRows adds the least trusted sources and the offsets.
func (s *Server) sourceRows(ctx context.Context, q *request, qual *quality, then *feed.TrustFile, out *trustAnswer, truth bool) error {
	src := slices.Clone(then.Sources)
	slices.SortStableFunc(src, func(a, b feed.Trust) int {
		switch {
		case a.Trust < b.Trust:
			return -1
		case a.Trust > b.Trust:
			return 1
		}
		return 0
	})
	src = src[:min(len(src), 100)]
	ts, err := s.d.tracksAt(ctx, q.set, q.at, false)
	if err != nil {
		return err
	}
	sends := map[string]*store.Track{}
	for i := range ts {
		for _, a := range ts[i].Note.Addresses {
			sends[bare(a)] = &ts[i]
		}
	}
	var addresses []string
	for _, t := range src {
		addresses = append(addresses, bare(t.Source))
	}
	senders, err := s.st.Senders(ctx, q.set.Name, addresses, q.at)
	if err != nil {
		return err
	}
	history := map[[3]string][]trustPoint{}
	if qual.trust != nil {
		for _, h := range qual.trust.SourceHistory {
			if !h.T.After(q.at) {
				k := [3]string{h.Feed, h.Source, h.Claim}
				history[k] = append(history[k], trustPoint{h.T, h.Trust})
			}
		}
	}
	for _, t := range src {
		row := sourceTrust{Trust: t, History: history[[3]string{t.Feed, t.Source, t.Claim}]}
		slices.SortStableFunc(row.History, func(a, b trustPoint) int { return a.T.Compare(b.T) })
		if n := len(row.History); n > 60 {
			row.History = row.History[n-60:]
		}
		if x, ok := senders[bare(t.Source)]; ok {
			row.Name, row.Item, row.Lon, row.Lat = x.Name, x.Item, x.Lon, x.Lat
		}
		if x := sends[bare(t.Source)]; x != nil {
			row.Name, row.Track, row.Lon, row.Lat = x.Title(), x.ID, x.Lon, x.Lat
		}
		out.Sources = append(out.Sources, row)
	}
	for _, o := range then.Offsets {
		v := offsetView{Offset: o}
		if truth && qual.knowsOffsets {
			t := [2]float64{}
			for _, x := range qual.offsets {
				if x.Feed == o.Feed && x.Sensor == o.Source {
					t = [2]float64{x.East, x.North}
				}
			}
			v.True = &t
		}
		out.Offsets = append(out.Offsets, v)
	}
	return nil
}

// judge adds what the truth holds that no finding says, and counts the verdicts
// on those that are open.
func (s *Server) judge(ctx context.Context, q *request, qual *quality, out *trustAnswer) error {
	a, err := s.about(ctx, q.set)
	if err != nil {
		return err
	}
	for _, v := range out.Findings {
		if !v.Withdrawn {
			switch v.Verdict {
			case "right":
				out.Verdicts[0]++
			case "partly":
				out.Verdicts[1]++
			case "wrong":
				out.Verdicts[2]++
			}
		}
	}
	open := qual.open(q.at)
	var files []string
	for i := range open {
		files = append(files, open[i].Files...)
	}
	slices.Sort(files)
	from, err := s.sources(ctx, q.set, slices.Compact(files))
	if err != nil {
		return err
	}
	for _, l := range qual.liesAt(q.at) {
		if !slices.ContainsFunc(open, func(f feed.Finding) bool { return doubt(f.Kind) && matches(&f, &l, from) }) {
			out.Missed = append(out.Missed, lieView{Kind: l.Kind, Title: kindTitle(l.Kind), Entity: l.Entity, From: l.From, Words: who(l.Entity, a) + " " + lieWords(&l, a), Address: bare(l.Address)})
		}
	}
	for _, o := range qual.offsets {
		said := slices.ContainsFunc(open, func(f feed.Finding) bool { return f.Kind == feed.SensorOff && f.Feed == o.Feed && f.Source == o.Sensor }) ||
			slices.ContainsFunc(out.Offsets, func(v offsetView) bool { return v.Feed == o.Feed && v.Source == o.Sensor })
		if !said && math.Hypot(o.East, o.North) > 0 {
			out.Unfound = append(out.Unfound, lieView{Kind: feed.SensorOff, Title: kindTitle(feed.SensorOff), Entity: o.Sensor, Words: o.Sensor + " places things " + offsetWords(o.East, o.North) + " of where they are"})
		}
	}
	return nil
}

// sourceReport is what is known about where one file came from.
type sourceReport struct {
	Feed     []feed.Trust  `json:"feed,omitempty"`   // trust in the feed as a whole
	Source   []feed.Trust  `json:"source,omitempty"` // and in this source of it
	Offsets  []feed.Offset `json:"offsets,omitempty"`
	Findings []findingView `json:"findings,omitempty"`
	Updated  *time.Time    `json:"updated,omitempty"`
	Later    bool          `json:"later,omitempty"`
	// While the truth shows: what really was false about it.
	Truth []string `json:"truth,omitempty"`
}

// aboutSource gathers what is known about the source of a file: a measurement,
// or a track point with its addresses.
func (s *Server) aboutSource(ctx context.Context, q *request, m *store.Item, point *feed.TrackPoint, truth bool) (*sourceReport, error) {
	qual, err := s.quality(ctx, q.set)
	if err != nil {
		return nil, err
	}
	out := &sourceReport{}
	// Who it may be: the address or the sensor, or the entity of a track.
	var names []string
	if m.Address != "" {
		names = append(names, m.Address)
	}
	if m.Sensor != "" && point == nil {
		names = append(names, m.Sensor)
	}
	if point != nil {
		for _, a := range point.Names {
			names = append(names, bare(a))
		}
	}
	named := func(source string) bool { return source != "" && slices.Contains(names, bare(source)) }
	if point == nil && qual.checked() {
		then, later, err := s.trustOf(ctx, q.set, qual, q.at)
		if err != nil {
			return nil, err
		}
		var history []feed.TrustAt
		if qual.trust != nil {
			history = qual.trust.History
		}
		for _, t := range feedTrust(history, then, q.at) {
			if t.Feed == m.Feed {
				out.Feed = append(out.Feed, t)
			}
		}
		if then != nil {
			for _, t := range then.Sources {
				if t.Feed == m.Feed && named(t.Source) {
					out.Source = append(out.Source, t)
				}
			}
			for _, o := range then.Offsets {
				if o.Feed == m.Feed && named(o.Source) {
					out.Offsets = append(out.Offsets, o)
				}
			}
			if len(out.Source)+len(out.Offsets) > 0 {
				out.Updated, out.Later = &then.Updated, later
			}
		}
	}
	about := slices.DeleteFunc(qual.open(q.at), func(f feed.Finding) bool {
		switch {
		case point != nil:
			return !(doubt(f.Kind) && (f.Entity == point.ID || named(f.Source)))
		case slices.Contains(f.Files, m.ID):
			return false
		}
		return !(f.Feed == m.Feed && named(f.Source))
	})
	if out.Findings, err = s.views(ctx, q, qual, about, truth); err != nil {
		return nil, err
	}
	if truth && point == nil {
		if out.Truth, err = s.falseIn(ctx, q.set, qual, m); err != nil {
			return nil, err
		}
	}
	if len(out.Feed)+len(out.Source)+len(out.Offsets)+len(out.Findings)+len(out.Truth) == 0 {
		return nil, nil
	}
	return out, nil
}

// falseIn says what the truth knows to be false in a file.
func (s *Server) falseIn(ctx context.Context, set *store.Dataset, qual *quality, m *store.Item) ([]string, error) {
	var out []string
	for _, o := range qual.offsets {
		if o.Feed == m.Feed && o.Sensor == m.Sensor && math.Hypot(o.East, o.North) > 0 {
			out = append(out, fmt.Sprintf("%s places things %s of where they are.", o.Sensor, offsetWords(o.East, o.North)))
		}
	}
	if m.Feed != feed.SelfReports || len(qual.lies) == 0 {
		return out, nil
	}
	from, err := s.sources(ctx, set, []string{m.ID})
	if err != nil {
		return nil, err
	}
	a, err := s.about(ctx, set)
	if err != nil {
		return nil, err
	}
	lied := false
	for _, l := range qual.lies {
		if l.From.After(m.Collected) {
			continue
		}
		switch {
		case slices.Contains(from[m.ID], l.Entity):
			out, lied = append(out, "It was false: the sender "+lieWords(&l, a)+"."), true
		case l.Kind == feed.CopiedID && (slices.Contains(from[m.ID], l.Victim) || bare(l.Victim) == m.Address):
			out, lied = append(out, "This is its owner's report, but "+who(l.Entity, a)+" sends the same address."), true
		}
	}
	if !lied && len(from[m.ID]) > 0 {
		out = append(out, "Nothing that it says was falsified.")
	}
	return out, nil
}

// qualityCount is what the page needs to offer the Trust window.
type qualityCount struct {
	Checked bool `json:"checked"`
	Open    int  `json:"open"`           // findings believed at the selected time
	Lies    int  `json:"lies,omitempty"` // only while the truth shows
}

func (s *Server) countQuality(ctx context.Context, q *request) (*qualityCount, error) {
	qual, err := s.quality(ctx, q.set)
	if err != nil {
		return nil, err
	}
	out := &qualityCount{Checked: qual.checked(), Open: len(qual.open(q.at))}
	if q.layers["truth"] {
		out.Lies = len(qual.liesAt(q.at))
	}
	if !out.Checked && out.Lies == 0 {
		return nil, nil
	}
	return out, nil
}

// warn marks in a picture the tracks and files that a check doubts, and the
// places of findings of late that none of them carries.
func (s *Server) warn(ctx context.Context, q *request, sc *render.Scene) error {
	qual, err := s.quality(ctx, q.set)
	if err != nil {
		return err
	}
	if q.selKind == "finding" {
		for _, f := range qual.at(q.at) {
			if f.ID == q.selID && (f.Lon != 0 || f.Lat != 0) {
				sc.Warnings = append(sc.Warnings, render.Warning{Lon: f.Lon, Lat: f.Lat, Selected: true})
			}
		}
	}
	if !q.layers["warnings"] {
		return nil
	}
	got := flag(qual.open(q.at), sc.Tracks, sc.Items)
	for i := range sc.Tracks {
		t := &sc.Tracks[i]
		if len(got.tracks[t.ID]) > 0 || len(t.Note.Warnings) > 0 {
			sc.Warnings = append(sc.Warnings, render.Warning{Lon: t.Lon, Lat: t.Lat, On: render.OnTrack})
		}
	}
	for i := range sc.Items {
		if m := &sc.Items[i]; len(got.items[m.ID]) > 0 {
			sc.Warnings = append(sc.Warnings, render.Warning{Lon: m.Lon, Lat: m.Lat, On: render.OnItem})
		}
	}
	for _, f := range got.places {
		if !f.Issued.Before(q.at.Add(-q.back)) && (f.Lon != 0 || f.Lat != 0) && f.ID != q.selID {
			sc.Warnings = append(sc.Warnings, render.Warning{Lon: f.Lon, Lat: f.Lat})
		}
	}
	return nil
}

// alert is a doubt about something, as the details panel shows it.
type alert struct {
	ID     string  `json:"id,omitempty"` // of the finding
	Title  string  `json:"title"`
	Detail string  `json:"detail"`
	Prob   float64 `json:"prob,omitempty"`
}

func alertOf(f *feed.Finding) alert {
	return alert{ID: f.ID, Title: kindTitle(f.Kind), Detail: f.Detail, Prob: f.Prob}
}

var feedTitles = map[string]string{feed.MTI: "Radar detections", feed.Signals: "Signals", feed.Imagery: "Images", feed.Classification: "Objects in images", feed.SelfReports: "Self reports"}

// feedName is what a feed is called.
func feedName(f string) string {
	if t, ok := feedTitles[f]; ok {
		return t
	}
	return words(f)
}

// doubtItems notes on the files under a click what is doubted about them.
func (s *Server) doubtItems(ctx context.Context, q *request, open []feed.Finding, hits []hit) error {
	if len(open) == 0 {
		return nil
	}
	var ids []string
	for _, h := range hits {
		ids = append(ids, h.ID)
	}
	items, err := s.st.ItemsByID(ctx, q.set.Name, ids...)
	if err != nil {
		return err
	}
	address := map[string]string{}
	for i := range items {
		address[items[i].ID] = items[i].Address
	}
	for i := range hits {
		var fs []*feed.Finding
		for j := range open {
			f := &open[j]
			if doubt(f.Kind) && (slices.Contains(f.Files, hits[i].ID) || address[hits[i].ID] != "" && address[hits[i].ID] == bare(f.Source)) {
				fs = append(fs, f)
			}
		}
		if len(fs) > 0 {
			hits[i].Note += ", ⚠ " + kinds(fs, nil)
		}
	}
	return nil
}
