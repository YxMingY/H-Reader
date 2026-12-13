package syncer

import (
	"fmt"
	"testing"
	"time"

	"hreader/services/database"
	"hreader/services/exchange"
)

func BenchmarkSyntheticPreviewSnapshotReuse(b *testing.B) {
	const recordCount = 2000
	state := exchange.NewState()
	for index := range recordCount {
		id := fmt.Sprintf("%040x:note-%08d", index+1, index)
		state.Records[exchange.Key{Entity: "notes", ID: id}] = exchange.Record{
			Version: database.Change{ID: fmt.Sprintf("change-%08d", index), Device: "synthetic-device", Operation: "insert", ChangedMS: int64(index + 1)},
			Data:    fmt.Sprintf(`{"id":"note-%08d","text":"synthetic QA note"}`, index),
		}
	}
	service := New()
	var coldTotal, hotTotal time.Duration
	for i := 0; i < b.N; i++ {
		service.InvalidateAll()
		start := time.Now()
		_, metrics, err := service.syntheticSnapshot(state)
		if err != nil {
			b.Fatal(err)
		}
		coldTotal += time.Since(start)
		b.ReportMetric(float64(metrics.Snapshots), "snapshot-reads/op")
		if metrics.Snapshots != 1 {
			b.Fatal("cold path did not build exactly one snapshot")
		}
		start = time.Now()
		_, hotMetrics, err := service.syntheticSnapshot(state)
		if err != nil {
			b.Fatal(err)
		}
		if hotMetrics.CacheHits != 1 || hotMetrics.Snapshots != 0 {
			b.Fatalf("hot path missed the cache: %+v", hotMetrics)
		}
		hotTotal += time.Since(start)
	}
	b.ReportMetric(float64((coldTotal / time.Duration(b.N)).Microseconds()), "cold-µs/op")
	b.ReportMetric(float64((hotTotal / time.Duration(b.N)).Microseconds()), "hot-µs/op")
	b.ReportMetric(float64(recordCount), "synthetic-notes")
}

func TestSyntheticPreviewSnapshotReuse(t *testing.T) {
	state := exchange.NewState()
	state.Records[exchange.Key{Entity: "notes", ID: fmt.Sprintf("%040x:note", 1)}] = exchange.Record{
		Version: database.Change{ID: "synthetic-change", Device: "synthetic-device", Operation: "insert", ChangedMS: 1},
		Data:    `{"id":"note","text":"synthetic QA note"}`,
	}
	service := New()
	if _, metrics, err := service.syntheticSnapshot(state); err != nil || metrics.Snapshots != 1 {
		t.Fatalf("cold snapshot = %+v, %v", metrics, err)
	}
	if _, metrics, err := service.syntheticSnapshot(state); err != nil || metrics.CacheHits != 1 || metrics.Snapshots != 0 {
		t.Fatalf("hot snapshot = %+v, %v", metrics, err)
	}
}
