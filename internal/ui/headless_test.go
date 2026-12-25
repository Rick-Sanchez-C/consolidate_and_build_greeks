package ui

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/progress"
)

func TestRenderJSON(t *testing.T) {
	s := progress.Snapshot{TS: "2026-01-01T00:00:00Z", Phase: "phase2", Pct: 50,
		RowsDone: 5, RowsTotal: 10, RowsPerSec: 1, ETASec: 5, Shard: 2, ShardsTotal: 65}
	line := RenderJSON(s)
	if strings.Contains(line, "\n") {
		t.Fatal("must be a single line")
	}
	var back progress.Snapshot
	if err := json.Unmarshal([]byte(line), &back); err != nil {
		t.Fatal(err)
	}
	if back != s {
		t.Fatalf("%+v != %+v", back, s)
	}
}
