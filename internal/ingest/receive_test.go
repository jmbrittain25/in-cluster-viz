package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
)

func TestReceive(t *testing.T) {
	m := fmt.Sprintf(`{"t":%d,"lon":1,"lat":2,"type":"air"}`, time.Now().UnixMilli())
	track := fmt.Sprintf(`{"track":"A1","t":%d,"lon":1,"lat":2,"type":"air"}`, time.Now().UnixMilli())
	tle := "SAT\n1 00005U 58002B   26002.12500000  .00000000  00000-0  00000-0 0  4757\n2 00005  85.0000  10.0000 0010000   0.0000   0.0000 15.20000000413660"
	for _, c := range []struct {
		path, body         string
		status, took, left int
	}{
		{"/measurements", m, 200, 1, 0},
		{"/measurements", m + "\n" + m + "\n", 200, 2, 0},
		{"/measurements", " [" + m + "," + m + "," + m + "]", 200, 3, 0},
		{"/measurements", "[]", 200, 0, 0},
		{"/measurements", "", 200, 0, 0},
		{"/measurements", m + `{"t":5,"lon":1,"lat":2}`, 200, 1, 1},
		{"/measurements", `{"t":5,"lon":1,"lat":2}`, 400, 0, 1},
		{"/measurements", m + "{oops", 400, 1, 0},
		{"/measurements", "[" + m, 400, 1, 0},
		{"/tracks", track, 200, 1, 0},
		{"/tracks", m, 400, 0, 1},
		{"/orbits", tle, 200, 1, 0},
		{"/orbits", "nothing", 400, 0, 1},
	} {
		sent := 0
		h := receiver(func(_ context.Context, r *kgo.Record, done func(*kgo.Record, error)) {
			sent++
			if c.path == "/tracks" && string(r.Key) != "A1" {
				t.Errorf("key %q", r.Key)
			}
			go done(r, nil)
		})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("POST", c.path, strings.NewReader(c.body)))
		var got Received
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != c.status || got.Accepted != c.took || got.Rejected != c.left || sent != c.took {
			t.Errorf("%s %q: %d %s", c.path, c.body, w.Code, w.Body)
		}
	}
	w := httptest.NewRecorder()
	receiver(func(_ context.Context, r *kgo.Record, done func(*kgo.Record, error)) { done(r, errors.New("down")) }).
		ServeHTTP(w, httptest.NewRequest("POST", "/measurements", strings.NewReader(m)))
	if w.Code != 503 {
		t.Errorf("Kafka down: %d %s", w.Code, w.Body)
	}
}
