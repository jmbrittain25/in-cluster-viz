package wire

import (
	"errors"
	"fmt"
	"time"
)

// Live reports may be this much older or newer than the moment they were sent.
// A time outside that is a mistake, such as seconds in place of milliseconds,
// and storing it would open a table partition for a day nobody asked for.
const (
	oldest = 30 * 24 * time.Hour
	newest = time.Hour
)

func checkTime(name string, ms int64, sent time.Time) error {
	if t := time.UnixMilli(ms); t.Before(sent.Add(-oldest)) || t.After(sent.Add(newest)) {
		return fmt.Errorf("%s is %d, which is not a recent time in Unix milliseconds", name, ms)
	}
	return nil
}

func checkPlace(lon, lat float64) error {
	if !(lat >= -90 && lat <= 90 && lon >= -360 && lon <= 360) {
		return fmt.Errorf("lon %g, lat %g is not a place on Earth in degrees", lon, lat)
	}
	return nil
}

// Check finds mistakes in a live measurement that was sent at a given time.
func (m *Measurement) Check(sent time.Time) error {
	return errors.Join(checkTime("t", m.T, sent), checkPlace(m.Lon, m.Lat))
}

// Check finds mistakes in a live track report that was sent at a given time.
func (t *Track) Check(sent time.Time) error {
	if t.ID == "" {
		return errors.New("track is empty")
	}
	err := errors.Join(checkTime("t", t.T, sent), checkPlace(t.Lon, t.Lat))
	if t.Issued != 0 {
		err = errors.Join(err, checkTime("issued", t.Issued, sent))
	}
	return err
}

// Check finds mistakes in a task that would keep it from being stored or drawn.
func (t *Task) Check() error {
	var err error
	if t.ID == "" {
		err = errors.New("id is empty")
	}
	known := func(name string, at time.Time) {
		if at.Year() < 1980 || at.Year() > 2100 {
			err = errors.Join(err, fmt.Errorf("%s is missing or not a sensible time", name))
		}
	}
	known("start", t.Start)
	known("end", t.End)
	known("updated", t.Updated)
	if t.End.Before(t.Start) {
		err = errors.Join(err, errors.New("it ends before it starts"))
	}
	if len(t.Polygon) < 3 {
		err = errors.Join(err, errors.New("its polygon has fewer than 3 corners"))
	}
	for _, p := range t.Polygon {
		if e := checkPlace(p[0], p[1]); e != nil {
			err = errors.Join(err, e)
			break
		}
	}
	if t.Version < 0 || t.Priority < 0 || t.Priority > 255 {
		err = errors.Join(err, errors.New("version or priority is out of range"))
	}
	return err
}
