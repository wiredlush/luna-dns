package tree

import (
	"runtime"
	"strconv"
	"testing"
)

func BenchmarkBlocklistSize(b *testing.B) {
	for _, count := range []int{100000, 1000000, 5000000} {
		b.Run(strconv.Itoa(count), func(b *testing.B) {
			for range b.N {
				var before, after runtime.MemStats
				runtime.GC()
				runtime.ReadMemStats(&before)
				tr := NewTree()
				for i := range count {
					if !tr.Add("ad"+strconv.Itoa(i)+".site"+strconv.Itoa(i%10000)+".example", "0.0.0.0") {
						b.Fatal(i)
					}
				}
				runtime.GC()
				runtime.ReadMemStats(&after)
				b.ReportMetric(float64(after.HeapAlloc-before.HeapAlloc)/float64(count), "retained-B/name")
				runtime.KeepAlive(tr)
			}
		})
	}
}
