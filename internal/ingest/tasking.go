package ingest

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// fetchTasks asks a tasking API for tasks changed after since.
func fetchTasks(ctx context.Context, url string, since time.Time) ([]wire.Task, error) {
	u := url + "/tasks"
	if !since.IsZero() {
		u += "?updated_since=" + since.UTC().Format(time.RFC3339Nano)
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return nil, err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, fmt.Errorf("%s: %s", u, res.Status)
	}
	var each []json.RawMessage
	if err := json.NewDecoder(http.MaxBytesReader(nil, res.Body, 64<<20)).Decode(&each); err != nil {
		return nil, fmt.Errorf("%s: %w", u, err)
	}
	var out []wire.Task
	for _, b := range each { // one that cannot be read must not hold up the others
		var t wire.Task
		if err := json.Unmarshal(b, &t); err != nil {
			slog.Warn("cannot read a task", "err", err)
			continue
		}
		out = append(out, t)
	}
	return out, nil
}
