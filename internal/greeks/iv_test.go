package greeks

import (
	"math"
	"testing"
)

func ivInput(sigma float64) Input {
	return Input{S: 100, K: 100, T: 0.5, R: 0.04, Q: 0.01, Sigma: sigma,
		Call: true, Style: American}
}

// The round trip is the core correctness property: price at a known
// volatility, solve, and recover it.
func TestImpliedVolRoundTrip(t *testing.T) {
	for _, want := range []float64{0.05, 0.15, 0.4, 1.0, 2.5, 4.5} {
		in := ivInput(want)
		target := Price(in, Steps)
		got, st := ImpliedVol(in, target, Steps)
		if st != StatusInterior {
			t.Errorf("sigma=%g: status %d want %d", want, st, StatusInterior)
			continue
		}
		if math.Abs(got-want) > 1e-6 {
			t.Errorf("sigma=%g: recovered %.9g", want, got)
		}
	}
}

// A mid equal to intrinsic value has zero implied volatility; the lower bound
// is the right answer and the row is valid, not a failure.
func TestMidAtIntrinsicSolvesAtLowerBound(t *testing.T) {
	in := Input{S: 147.36, K: 55, T: 30.0 / 365, R: 0.044, Q: 0.009,
		Call: true, Style: American}
	got, st := ImpliedVol(in, Intrinsic(in), Steps)
	if st != StatusAtBound {
		t.Fatalf("status %d want %d", st, StatusAtBound)
	}
	if got != IVMin {
		t.Errorf("sigma %g want %g", got, IVMin)
	}
}

func TestMidBelowIntrinsicIsRejectedWithoutSolving(t *testing.T) {
	in := Input{S: 147.36, K: 55, T: 30.0 / 365, R: 0.044, Q: 0.009,
		Call: true, Style: American}
	if _, st := ImpliedVol(in, Intrinsic(in)-1.0, Steps); st != StatusBelowIntrinsic {
		t.Errorf("status %d want %d", st, StatusBelowIntrinsic)
	}
}

func TestMidAboveUpperBoundIsReported(t *testing.T) {
	in := ivInput(0)
	ceiling := Price(ivInput(IVMax), Steps)
	if _, st := ImpliedVol(in, ceiling+1.0, Steps); st != StatusAboveUpperBound {
		t.Errorf("status %d want %d", st, StatusAboveUpperBound)
	}
}

func TestMidAtUpperBoundSolvesAtBound(t *testing.T) {
	in := ivInput(0)
	ceiling := Price(ivInput(IVMax), Steps)
	got, st := ImpliedVol(in, ceiling, Steps)
	if st != StatusAtBound {
		t.Fatalf("status %d want %d", st, StatusAtBound)
	}
	if got != IVMax {
		t.Errorf("sigma %g want %g", got, IVMax)
	}
}

func TestIntrinsicByType(t *testing.T) {
	c := Input{S: 110, K: 100, Call: true}
	p := Input{S: 110, K: 100, Call: false}
	if got := Intrinsic(c); got != 10 {
		t.Errorf("call intrinsic %g want 10", got)
	}
	if got := Intrinsic(p); got != 0 {
		t.Errorf("put intrinsic %g want 0", got)
	}
}
