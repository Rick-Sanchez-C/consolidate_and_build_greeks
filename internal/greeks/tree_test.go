package greeks

import (
	"math"
	"testing"
)

func base() Input {
	return Input{S: 100, K: 100, T: 1, R: 0.05, Q: 0, Sigma: 0.2, Call: true, Style: European}
}

// Put-call parity is an identity of the payoff, independent of any model, so
// a European tree must satisfy it to machine precision.
func TestEuropeanPutCallParity(t *testing.T) {
	for _, n := range []int{100, 400} {
		c := base()
		p := base()
		p.Call = false
		lhs := Price(c, n) - Price(p, n)
		rhs := c.S*math.Exp(-c.Q*c.T) - c.K*math.Exp(-c.R*c.T)
		if math.Abs(lhs-rhs) > 1e-9 {
			t.Errorf("steps=%d parity error %g", n, lhs-rhs)
		}
	}
}

// With no dividend an American call is never exercised early, so the two
// styles must agree exactly.
func TestAmericanCallEqualsEuropeanWithoutDividend(t *testing.T) {
	for _, n := range []int{100, 400} {
		e := base()
		a := base()
		a.Style = American
		if d := math.Abs(Price(a, n) - Price(e, n)); d != 0 {
			t.Errorf("steps=%d american-european difference %g, want 0", n, d)
		}
	}
}

// An American put dominates its European twin and can never trade below
// intrinsic value.
func TestAmericanPutDominates(t *testing.T) {
	e := base()
	e.Call, e.S = false, 40
	a := e
	a.Style = American
	for _, n := range []int{100, 400} {
		pa, pe := Price(a, n), Price(e, n)
		if pa < pe {
			t.Errorf("steps=%d american %g below european %g", n, pa, pe)
		}
		if intr := e.K - e.S; pa < intr-1e-12 {
			t.Errorf("steps=%d american %g below intrinsic %g", n, pa, intr)
		}
	}
}

// Refining the tree must settle rather than drift.
func TestConvergence(t *testing.T) {
	prev, prevDiff := Price(base(), 100), math.Inf(1)
	for _, n := range []int{200, 400, 800} {
		cur := Price(base(), n)
		diff := math.Abs(cur - prev)
		if diff > prevDiff && prevDiff < math.Inf(1) {
			t.Errorf("steps=%d difference %g grew from %g", n, diff, prevDiff)
		}
		prev, prevDiff = cur, diff
	}
	if math.Abs(prev-10.45) > 0.02 {
		t.Errorf("converged to %g, outside the measured neighbourhood of 10.45", prev)
	}
}

// Deep in the money with no time left, the tree must return intrinsic value.
func TestDeepITMApproachesIntrinsic(t *testing.T) {
	in := Input{S: 147.36, K: 55, T: 0.5 / 365, R: 0.044, Q: 0.009, Sigma: 0.5,
		Call: true, Style: American}
	got := Price(in, Steps)
	if intr := in.S - in.K; math.Abs(got-intr) > 0.05 {
		t.Errorf("got %g, intrinsic %g", got, intr)
	}
}

// Delta of a call lies in [0,1] and of a put in [-1,0]; gamma of a vanilla
// near the money is positive.
func TestTreeGreeksRanges(t *testing.T) {
	c := base()
	c.Style = American
	_, dc, gc, thc := Tree(c, Steps)
	if dc < 0 || dc > 1 {
		t.Errorf("call delta %g out of [0,1]", dc)
	}
	if gc <= 0 {
		t.Errorf("at-the-money gamma %g, want positive", gc)
	}
	if thc >= 0 {
		t.Errorf("at-the-money theta %g, want negative", thc)
	}
	p := c
	p.Call = false
	_, dp, _, _ := Tree(p, Steps)
	if dp > 0 || dp < -1 {
		t.Errorf("put delta %g out of [-1,0]", dp)
	}
}

// Theta is reported per day, so it must be about 1/365 of the annual decay.
func TestThetaIsPerDay(t *testing.T) {
	in := base()
	in.Style = American
	_, _, _, th := Tree(in, Steps)
	if math.Abs(th) > 0.5 {
		t.Errorf("theta %g per day is implausibly large; units may be annual", th)
	}
}

// The node price at step i, up-move count j must be S*u^(2j-i). A wrong index
// silently corrupts every greek, so it is asserted directly.
func TestNodeGeometry(t *testing.T) {
	in := Input{S: 100, K: 100, T: 1, R: 0, Q: 0, Sigma: 0.2, Call: true, Style: European}
	n := 4
	dt := in.T / float64(n)
	u := math.Exp(in.Sigma * math.Sqrt(dt))
	for i := 0; i <= n; i++ {
		for j := 0; j <= i; j++ {
			want := in.S * math.Pow(u, float64(2*j-i))
			got := nodeSpot(in, n, j, i)
			if math.Abs(got-want)/want > 1e-12 {
				t.Fatalf("i=%d j=%d got %g want %g", i, j, got, want)
			}
		}
	}
}

// Tree's greek extraction needs the step-2 node values, one step deeper than
// Price's minimum. At steps==2 the step-2 arrays are never populated, so Tree
// must report NaN rather than a plausible-looking but garbage theta, while
// Price at the same depth still has enough of a tree to return a real price.
func TestTreeRequiresThreeStepsForGreeks(t *testing.T) {
	in := base()
	_, delta, gamma, theta := Tree(in, 2)
	if !math.IsNaN(delta) {
		t.Errorf("delta at steps=2: got %g, want NaN", delta)
	}
	if !math.IsNaN(gamma) {
		t.Errorf("gamma at steps=2: got %g, want NaN", gamma)
	}
	if !math.IsNaN(theta) {
		t.Errorf("theta at steps=2: got %g, want NaN", theta)
	}
	if p := Price(in, 2); math.IsNaN(p) || p <= 0 {
		t.Errorf("Price at steps=2: got %g, want a finite positive price", p)
	}
}
