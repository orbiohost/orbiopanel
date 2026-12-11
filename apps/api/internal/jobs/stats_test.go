package jobs

import (
	"testing"
	"time"
)

func TestRatesBetween(t *testing.T) {
	t0 := time.Unix(1000, 0)
	prev := &Counters{At: t0, CPUSeconds: 10, Rx: 1000, Tx: 2000, ReadBytes: 0, WriteBytes: 600, Requests: 50}
	cur := Counters{At: t0.Add(time.Minute), CPUSeconds: 40, Rx: 7000, Tx: 2000, ReadBytes: 60, WriteBytes: 0, Requests: 80}
	r, ok := RatesBetween(prev, cur)
	if !ok {
		t.Fatal("no rates")
	}
	// CPU 30 s over 60 s = half a core; WriteBytes went down: a reset, so
	// the new value (0) is all growth.
	if r.CPU != 0.5 || r.RxBps != 100 || r.TxBps != 0 || r.ReadBps != 1 || r.WrBps != 0 || r.Requests != 30 {
		t.Fatalf("got %+v", r)
	}
	if _, ok := RatesBetween(nil, cur); ok {
		t.Error("rates without a previous read")
	}
	stale := cur
	stale.At = t0.Add(10 * time.Minute)
	if _, ok := RatesBetween(prev, stale); ok {
		t.Error("rates over a 10-minute gap")
	}
	soon := cur
	soon.At = t0.Add(time.Second)
	if _, ok := RatesBetween(prev, soon); ok {
		t.Error("rates over one second")
	}
	reset := cur
	reset.CPUSeconds = 3 // container restarted
	if r, _ := RatesBetween(prev, reset); r.CPU != 0.05 {
		t.Errorf("reset cpu = %v", r.CPU)
	}
}

func TestDiskLimitBytes(t *testing.T) {
	for in, want := range map[string]int64{
		``: 0, `{}`: 0, `{"disk_mb": 0}`: 0, `{"disk_mb": -5}`: 0, `not json`: 0,
		`{"disk_mb": 1024, "memory_mb": 512}`: 1 << 30,
	} {
		if got := DiskLimitBytes([]byte(in)); got != want {
			t.Errorf("%q = %d, want %d", in, got, want)
		}
	}
}
