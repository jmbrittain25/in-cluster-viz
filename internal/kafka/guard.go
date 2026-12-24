// Package kafka holds what every Kafka client here needs besides the library.
package kafka

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"
)

// ErrReplaced means that Kafka lost its topics, for example with its disk, and
// may have new ones under the same names. Clients wait for the old ones for
// ever, so the program should end and be started again.
var ErrReplaced = errors.New("the Kafka topics were lost or replaced; this program must start over")

// Guard returns a context that ends with ErrReplaced once the topic is not the
// one it was. Call stop when done.
func Guard(ctx context.Context, cl *kgo.Client, topic string) (guarded context.Context, stop func()) {
	ctx, cancel := context.WithCancelCause(ctx)
	go func() {
		adm := kadm.NewClient(cl)
		var w watch
		for {
			select {
			case <-time.After(5 * time.Second):
			case <-ctx.Done():
				return
			}
			c, done := context.WithTimeout(ctx, 5*time.Second)
			ts, err := adm.ListTopics(c, topic)
			done()
			if err != nil {
				continue // an outage; the client rides it out
			}
			t := ts[topic]
			if w.lost(t.ID, t.Err == nil) {
				slog.Error("Kafka", "err", ErrReplaced)
				cancel(ErrReplaced)
				return
			}
		}
	}()
	return ctx, func() { cancel(nil) }
}

// Replaced reports whether a guarded context ended because of lost topics.
func Replaced(ctx context.Context) bool { return errors.Is(context.Cause(ctx), ErrReplaced) }

// watch decides from one look after another. A broker that is starting may not
// know its topics yet, so it takes three looks in a row.
type watch struct {
	first  kadm.TopicID
	strike int
}

func (w *watch) lost(id kadm.TopicID, found bool) bool {
	none := kadm.TopicID{}
	if found && w.first == none {
		w.first = id
	}
	if w.first == none || (found && id == w.first) {
		w.strike = 0
		return false
	}
	w.strike++
	return w.strike >= 3
}
