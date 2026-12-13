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
		start = time.Now()
		if _, _, err := service.syntheticSnapshot(state); err != nil {
			b.Fatal(err)
		}
		hotTotal += time.Since(start)
	}
	b.ReportMetric(float64((coldTotal / time.Duration(b.N)).Microseconds()), "cold-µs/op")
	b.ReportMetric(float64((hotTotal / time.Duration(b.N)).Microseconds()), "hot-µs/op")
	b.ReportMetric(float64(recordCount), "synthetic-notes")
}
