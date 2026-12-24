package ingest

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kerr"
	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/jmbrittain25/in-cluster-viz/internal/orbit"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// Receive takes live data over HTTP, for sources that do not speak Kafka, and
// puts it on the same topics. It answers once Kafka has stored the data.
func Receive(ctx context.Context, brokers []string, addr string) error {
	cl, err := kgo.NewClient(kgo.SeedBrokers(brokers...), kgo.ProducerLinger(20*time.Millisecond),
		kgo.ProducerBatchCompression(kgo.Lz4Compression()), kgo.MaxBufferedRecords(100_000),
		kgo.RecordDeliveryTimeout(30*time.Second), kgo.UnknownTopicRetries(5))
	if err != nil {
		return err
	}
	defer cl.Close()
	topics := []string{wire.TopicMeasurements, wire.TopicTracks, wire.TopicOrbits}
	if made, err := kadm.NewClient(cl).CreateTopics(ctx, -1, -1, nil, topics...); err != nil {
		slog.Warn("could not look for the topics", "err", err)
	} else {
		for _, t := range made {
			if t.Err != nil && !errors.Is(t.Err, kerr.TopicAlreadyExists) {
				slog.Warn("could not make a topic; it has to exist already", "topic", t.Topic, "err", t.Err)
			}
		}
	}
	// Without sign-in, at least keep other web sites from sending data here.
	guard := http.NewCrossOriginProtection()
	srv := &http.Server{Addr: addr, Handler: guard.Handler(receiver(cl.Produce)), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		srv.Shutdown(c)
	}()
	slog.Info("receiving", "addr", addr)
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// Received is the answer to a request that sent live data.
type Received struct {
	Accepted int    `json:"accepted"`
	Rejected int    `json:"rejected"`
	Error    string `json:"error,omitempty"` // the first thing that was wrong
}

type produce func(context.Context, *kgo.Record, func(*kgo.Record, error))

func receiver(send produce) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { fmt.Fprintln(w, "ok") })
	for _, topic := range []string{wire.TopicMeasurements, wire.TopicTracks, wire.TopicOrbits} {
		mux.HandleFunc("POST /"+topic, func(w http.ResponseWriter, r *http.Request) {
			var (
				out    Received
				first  error
				failed error
				mu     sync.Mutex
				wg     sync.WaitGroup
			)
			pass := func(key string, value []byte) {
				wg.Add(1)
				rec := &kgo.Record{Topic: topic, Value: value}
				if key != "" {
					rec.Key = []byte(key)
				}
				send(r.Context(), rec, func(_ *kgo.Record, err error) {
					mu.Lock()
					if err != nil {
						failed = cmp.Or(failed, err)
					} else {
						out.Accepted++
					}
					mu.Unlock()
					wg.Done()
				})
			}
			reject := func(err error) {
				out.Rejected++
				first = cmp.Or(first, err)
			}
			var err error
			if topic == wire.TopicOrbits {
				var body []byte
				if body, err = io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20)); err == nil {
					if omms, e := orbit.Parse(body); e != nil || len(omms) == 0 {
						reject(cmp.Or(e, errors.New("no element sets")))
					} else {
						pass("", body)
					}
				}
			} else {
				err = each(r.Body, func(v json.RawMessage) {
					if key, e := check(topic, v, time.Now()); e != nil {
						reject(e)
					} else {
						pass(key, v)
					}
				})
			}
			wg.Wait()
			status := http.StatusOK
			switch {
			case failed != nil:
				status, first = http.StatusServiceUnavailable, fmt.Errorf("Kafka did not take everything; send it again: %w", failed)
			case err != nil:
				status, first = http.StatusBadRequest, fmt.Errorf("reading stopped after %d messages: %w", out.Accepted+out.Rejected, err)
			case out.Rejected > 0 && out.Accepted == 0:
				status = http.StatusBadRequest
			}
			if first != nil {
				out.Error = first.Error()
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			json.NewEncoder(w).Encode(out)
		})
	}
	return mux
}

// each calls f for every message in a JSON array, or in a stream of JSON values
// with or without line breaks between them.
func each(r io.Reader, f func(json.RawMessage)) error {
	br := bufio.NewReaderSize(r, 1<<16)
	d := json.NewDecoder(br)
	list := false
	for {
		b, err := br.ReadByte()
		if err == io.EOF {
			return nil
		} else if err != nil {
			return err
		}
		if b == ' ' || b == '\n' || b == '\r' || b == '\t' {
			continue
		}
		br.UnreadByte()
		if list = b == '['; list {
			d.Token()
		}
		break
	}
	for !list || d.More() {
		var v json.RawMessage
		if err := d.Decode(&v); err == io.EOF && !list {
			return nil
		} else if err != nil {
			return err
		}
		f(v)
	}
	_, err := d.Token() // the end of the list, or what is wrong in its place
	return err
}

// check reads one message the way ingest will, and returns its Kafka key.
// Reports of one track share a key, which keeps them in order.
func check(topic string, v []byte, now time.Time) (key string, err error) {
	if topic == wire.TopicTracks {
		var t wire.Track
		if err := json.Unmarshal(v, &t); err != nil {
			return "", err
		}
		return t.ID, t.Check(now)
	}
	var m wire.Measurement
	if err := json.Unmarshal(v, &m); err != nil {
		return "", err
	}
	return "", m.Check(now)
}
