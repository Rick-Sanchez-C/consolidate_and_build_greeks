package progress

import (
	"testing"
	"time"
)

func TestSnapshotMath(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	tr := NewTracker(clock)
	tr.SetPhase("phase1")
	tr.SetTotalRows(1000)
	tr.AddRows(250)
	tr.AddBytes(1 << 20)
	tr.SetShards(3, 65)
	now = now.Add(10 * time.Second)
	s := tr.Snapshot()
	if s.Phase != "phase1" || s.Pct != 25 || s.RowsDone != 250 || s.RowsTotal != 1000 {
		t.Fatalf("%+v", s)
	}
	if s.RowsPerSec != 25 || s.BytesPerSec != float64(1<<20)/10 {
		t.Fatalf("%+v", s)
	}
	if s.ETASec != 30 { // 750 remaining / 25 rps
		t.Fatalf("eta = %v", s.ETASec)
	}
	if s.Shard != 3 || s.ShardsTotal != 65 {
		t.Fatalf("%+v", s)
	}
}

func TestSteps(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	tr := NewTracker(clock)
	stop := tr.StartStep("list-s3")
	now = now.Add(2 * time.Second)
	stop()
	steps := tr.Steps()
	if len(steps) != 1 || steps[0].Name != "list-s3" || steps[0].Seconds != 2 {
		t.Fatalf("%+v", steps)
	}
}

func TestUnknownTotal(t *testing.T) {
	tr := NewTracker(time.Now)
	tr.AddRows(10)
	s := tr.Snapshot()
	if s.Pct != 0 || s.ETASec != 0 {
		t.Fatalf("%+v", s)
	}
}

func TestResetRows(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	tr := NewTracker(clock)
	tr.AddRows(500)
	tr.ResetRows()
	if s := tr.Snapshot(); s.RowsDone != 0 {
		t.Fatalf("%+v", s)
	}
}
