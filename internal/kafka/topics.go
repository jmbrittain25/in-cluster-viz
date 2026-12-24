package kafka

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kerr"
	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// partitions lets a dozen programs share 100,000 measurements a second. Tracks
// have keys, so that the reports of one track stay in order.
var partitions = map[string]int32{wire.TopicMeasurements: 12, wire.TopicTracks: 4, wire.TopicOrbits: 1}

// MakeTopics makes the topics that do not exist yet, and waits until Kafka is
// there to do so. Whichever program is first makes them all alike. Where a
// program may not make topics, they have to exist, and it only says so.
func MakeTopics(ctx context.Context, cl *kgo.Client) error {
	adm := kadm.NewClient(cl)
	for topic, n := range partitions {
		for {
			_, err := adm.CreateTopic(ctx, n, -1, nil, topic)
			if err == nil || errors.Is(err, kerr.TopicAlreadyExists) {
				break
			}
			if errors.Is(err, kerr.TopicAuthorizationFailed) || errors.Is(err, kerr.ClusterAuthorizationFailed) || errors.Is(err, kerr.PolicyViolation) {
				slog.Warn("could not make a topic; it has to exist already", "topic", topic, "err", err)
				break
			}
			slog.Warn("waiting for Kafka", "err", err)
			select {
			case <-time.After(2 * time.Second):
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
	return nil
}
