package ingest

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/twmb/franz-go/pkg/kerr"
	"github.com/twmb/franz-go/pkg/kgo"
	"github.com/twmb/franz-go/pkg/kmsg"
)

type partition struct {
	topic string
	n     int32
}

// progress is how far this process has read. Kafka's own idea of it is not
// enough: when a reader was away for too long, say on a laptop that slept,
// Kafka gives up on it, refuses its next commit and sends the same records
// again.
type progress struct {
	next  map[partition]int64 // the record to read next
	first map[partition]int64 // the first record since the last commit
}

func newProgress() *progress {
	return &progress{next: map[partition]int64{}, first: map[partition]int64{}}
}

// skip returns the records that were not seen before.
func (p *progress) skip(topic string, n int32, rs []*kgo.Record) []*kgo.Record {
	at := partition{topic, n}
	for len(rs) > 0 && rs[0].Offset < p.next[at] {
		rs = rs[1:]
	}
	if len(rs) > 0 {
		if _, ok := p.first[at]; !ok {
			p.first[at] = rs[0].Offset
		}
		p.next[at] = rs[len(rs)-1].Offset + 1
	}
	return rs
}

// start tells where everything read since the last commit begins, as one number
// that only grows. Reading the same again gives the same number.
func (p *progress) start(cl *kgo.Client) int64 {
	return p.startAfter(cl.CommittedOffsets())
}

func (p *progress) startAfter(committed map[string]map[int32]kgo.EpochOffset) (sum int64) {
	for _, o := range p.first {
		sum += o
	}
	for topic, parts := range committed { // those that sent nothing yet
		for n, o := range parts {
			if _, ok := p.first[partition{topic, n}]; !ok {
				sum += max(0, o.Offset)
			}
		}
	}
	return sum
}

// commit tells Kafka that everything read so far is stored. If Kafka has given
// up on this reader, it tries until it is let in again.
func (p *progress) commit(ctx context.Context, cl *kgo.Client, patience time.Duration) error {
	all := map[string]map[int32]kgo.EpochOffset{}
	for at, o := range p.next {
		if all[at.topic] == nil {
			all[at.topic] = map[int32]kgo.EpochOffset{}
		}
		all[at.topic][at.n] = kgo.EpochOffset{Epoch: -1, Offset: o}
	}
	for end := time.Now().Add(patience); ; {
		var err error
		cl.CommitOffsetsSync(ctx, all, func(_ *kgo.Client, _ *kmsg.OffsetCommitRequest, res *kmsg.OffsetCommitResponse, e error) {
			if err = e; err != nil || res == nil {
				return
			}
			for _, t := range res.Topics {
				for _, q := range t.Partitions {
					err = errors.Join(err, kerr.ErrorForCode(q.ErrorCode))
				}
			}
		})
		if err == nil {
			for at, o := range p.next {
				p.first[at] = o
			}
			return nil
		}
		if ctx.Err() != nil || time.Now().After(end) {
			return err
		}
		slog.Warn("Kafka did not take the new place yet", "err", err)
		select {
		case <-time.After(2 * time.Second):
		case <-ctx.Done():
		}
	}
}
