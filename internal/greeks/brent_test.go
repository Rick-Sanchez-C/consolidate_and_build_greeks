package greeks

import (
	"math"
	"testing"
)

func TestBrentFindsRoots(t *testing.T) {
	cases := []struct {
		name string
		f    func(float64) float64
		a, b float64
		want float64
	}{
		{"linear", func(x float64) float64 { return 2*x - 3 }, 0, 10, 1.5},
		{"cubic", func(x float64) float64 { return x*x*x - 2*x - 5 }, 2, 3, 2.0945514815},
		{"flat then steep", func(x float64) float64 { return math.Exp(x) - 5 }, -1, 5, math.Log(5)},
		{"root at lower end", func(x float64) float64 { return x - 1 }, 1, 9, 1},
		{"root at upper end", func(x float64) float64 { return x - 9 }, 1, 9, 9},
	}
	for _, c := range cases {
		got, ok := brent(c.f, c.a, c.b, 1e-12, 200)
		if !ok {
			t.Errorf("%s: no root found", c.name)
			continue
		}
		if math.Abs(got-c.want) > 1e-8 {
			t.Errorf("%s: got %.12g want %.12g", c.name, got, c.want)
		}
	}
}

func TestBrentRejectsUnbracketedInterval(t *testing.T) {
	if _, ok := brent(func(x float64) float64 { return x*x + 1 }, -1, 1, 1e-12, 200); ok {
		t.Error("reported a root for a function that never crosses zero")
	}
}

func TestBrentStopsAtIterationLimit(t *testing.T) {
	// A pathological function with a root: the limit must be honoured rather
	// than looping forever.
	if _, ok := brent(func(x float64) float64 { return math.Cbrt(x) }, -1, 8, 0, 3); ok {
		t.Error("claimed convergence within 3 iterations at zero tolerance")
	}
}
