package ui

import "testing"

func TestSparkline(t *testing.T) {
	got := Sparkline([]float64{0, 1, 2, 3, 4, 5, 6, 7}, 8)
	want := "▁▂▃▄▅▆▇█"
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestSparklineClipsToWidth(t *testing.T) {
	// keeps the LAST width values and rescales over that window
	got := Sparkline([]float64{1, 2, 3, 4}, 2)
	if got != "▁█" {
		t.Fatalf("got %q", got)
	}
}

func TestSparklineFlat(t *testing.T) {
	if got := Sparkline([]float64{5, 5, 5}, 3); got != "▁▁▁" {
		t.Fatalf("got %q", got)
	}
	if got := Sparkline(nil, 3); got != "" {
		t.Fatalf("got %q", got)
	}
}
