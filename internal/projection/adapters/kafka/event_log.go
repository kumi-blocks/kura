package kafka

import (
	"context"
	"fmt"

	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"
)

// EventLog reads topics from their first offset up to the end they had when the read started.
type EventLog struct {
	brokers []string
}

func NewEventLog(brokers []string) *EventLog {
	return &EventLog{brokers: brokers}
}

// ReadAll refuses to start when retention already deleted the head of a partition, since a rebuild
// from that log would silently lose history.
func (l *EventLog) ReadAll(ctx context.Context, topics []string, fn func(ctx context.Context, record *kgo.Record) error) error {
	client, err := kgo.NewClient(kgo.SeedBrokers(l.brokers...))
	if err != nil {
		return fmt.Errorf("kafka client: %w", err)
	}
	defer client.Close()
	remaining, err := listPartitionEnds(ctx, kadm.NewClient(client), topics)
	if err != nil {
		return err
	}
	if len(remaining) == 0 {
		return nil
	}
	offsets := map[string]map[int32]kgo.Offset{}
	for p := range remaining {
		if offsets[p.topic] == nil {
			offsets[p.topic] = map[int32]kgo.Offset{}
		}
		offsets[p.topic][p.partition] = kgo.NewOffset().AtStart()
	}
	client.AddConsumePartitions(offsets)
	return consumeUntil(ctx, client, remaining, fn)
}

type partition struct {
	topic     string
	partition int32
}

func listPartitionEnds(ctx context.Context, admin *kadm.Client, topics []string) (map[partition]int64, error) {
	starts, err := admin.ListStartOffsets(ctx, topics...)
	if err != nil {
		return nil, fmt.Errorf("list start offsets: %w", err)
	}
	if startsErr := starts.Error(); startsErr != nil {
		return nil, fmt.Errorf("list start offsets: %w", startsErr)
	}
	ends, err := admin.ListEndOffsets(ctx, topics...)
	if err != nil {
		return nil, fmt.Errorf("list end offsets: %w", err)
	}
	if endsErr := ends.Error(); endsErr != nil {
		return nil, fmt.Errorf("list end offsets: %w", endsErr)
	}
	remaining := map[partition]int64{}
	var truncated error
	starts.Each(func(o kadm.ListedOffset) {
		if o.Offset > 0 && truncated == nil {
			truncated = fmt.Errorf("topic %s partition %d starts at offset %d: retention deleted events, so the log cannot rebuild the read model", o.Topic, o.Partition, o.Offset)
		}
	})
	if truncated != nil {
		return nil, truncated
	}
	ends.Each(func(o kadm.ListedOffset) {
		if o.Offset > 0 {
			remaining[partition{topic: o.Topic, partition: o.Partition}] = o.Offset
		}
	})
	return remaining, nil
}

func consumeUntil(ctx context.Context, client *kgo.Client, remaining map[partition]int64, fn func(ctx context.Context, record *kgo.Record) error) error {
	for len(remaining) > 0 {
		fetches := client.PollFetches(ctx)
		if err := ctx.Err(); err != nil {
			return err
		}
		var fetchErr error
		fetches.EachError(func(topic string, p int32, err error) {
			fetchErr = fmt.Errorf("fetch %s/%d: %w", topic, p, err)
		})
		if fetchErr != nil {
			return fetchErr
		}
		for iter := fetches.RecordIter(); !iter.Done(); {
			record := iter.Next()
			key := partition{topic: record.Topic, partition: record.Partition}
			end, wanted := remaining[key]
			if !wanted || record.Offset >= end {
				continue
			}
			if err := fn(ctx, record); err != nil {
				return err
			}
			if record.Offset+1 >= end {
				delete(remaining, key)
			}
		}
	}
	return nil
}
