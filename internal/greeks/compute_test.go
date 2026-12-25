package greeks

import (
	"math"
	"testing"
)

func fp(v float64) *float64 { return &v }

func quote() Quote {
	return Quote{Spot: fp(100), Strike: fp(100), EodBid: fp(9.0), EodAsk: fp(9.2),
		Rate: fp(0.04), Dividend: fp(0.01), DTE: 182, Call: true}
}

func TestComputeSucceedsOnCleanInputs(t *testing.T) {
	r := Compute(quote(), Steps, VegaBump)
	if r.Status != StatusInterior {
		t.Fatalf("status %d want %d", r.Status, StatusInterior)
	}
	if r.IV <= IVMin || r.IV >= IVMax {
		t.Errorf("iv %g outside the open interval", r.IV)
	}
	if r.Delta <= 0 || r.Delta >= 1 {
		t.Errorf("call delta %g out of (0,1)", r.Delta)
	}
	if r.Gamma <= 0 {
		t.Errorf("gamma %g want positive", r.Gamma)
	}
	if r.Theta >= 0 {
		t.Errorf("theta %g want negative", r.Theta)
	}
	if r.Vega <= 0 {
		t.Errorf("vega %g want positive", r.Vega)
	}
}

// The solved volatility must reprice the option at the mid it came from. This
// is the property the production validation re-checks on a sample.
func TestComputeReprices(t *testing.T) {
	q := quote()
	r := Compute(q, Steps, VegaBump)
	in := Input{S: *q.Spot, K: *q.Strike, T: float64(q.DTE) / 365,
		R: *q.Rate, Q: *q.Dividend, Sigma: r.IV, Call: q.Call, Style: American}
	mid := (*q.EodBid + *q.EodAsk) / 2
	if got := Price(in, Steps); math.Abs(got-mid) > 1e-6 {
		t.Errorf("repriced to %g, mid was %g", got, mid)
	}
}

// Status precedence, in the order of spec section 3.3.
func TestStatusPrecedence(t *testing.T) {
	cases := []struct {
		name string
		mut  func(*Quote)
		want Status
	}{
		{"no spot", func(q *Quote) { q.Spot = nil }, StatusNoSpot},
		{"no bid", func(q *Quote) { q.EodBid = nil }, StatusNoQuote},
		{"no ask", func(q *Quote) { q.EodAsk = nil }, StatusNoQuote},
		// A missing rate or dividend yield is reference data, not a quote:
		// spec section 3.3 defines status 4 as an EOD side still absent
		// after the fill, so reporting it here would send anyone debugging
		// a run to the fill rather than to the input's reference columns.
		{"no rate", func(q *Quote) { q.Rate = nil }, StatusNoReferenceData},
		{"no dividend", func(q *Quote) { q.Dividend = nil }, StatusNoReferenceData},
		{"no rate and no dividend", func(q *Quote) { q.Rate, q.Dividend = nil, nil }, StatusNoReferenceData},
		// Precedence is unchanged by the renumbering: an absent quote still
		// outranks absent reference data, and missing spot outranks both.
		{"quote missing wins over reference data",
			func(q *Quote) { q.EodBid, q.Rate = nil, nil }, StatusNoQuote},
		{"spot missing wins over reference data",
			func(q *Quote) { q.Spot, q.Rate = nil, nil }, StatusNoSpot},
		{"reference data missing wins over dte",
			func(q *Quote) { q.Rate = nil; q.DTE = 0 }, StatusNoReferenceData},
		{"expires today", func(q *Quote) { q.DTE = 0 }, StatusExpiresToday},
		{"already expired", func(q *Quote) { q.DTE = -3 }, StatusExpiresToday},
		{"spot missing wins over dte", func(q *Quote) { q.Spot = nil; q.DTE = 0 }, StatusNoSpot},
		{"quote missing wins over dte", func(q *Quote) { q.EodBid = nil; q.DTE = 0 }, StatusNoQuote},
	}
	for _, c := range cases {
		q := quote()
		c.mut(&q)
		r := Compute(q, Steps, VegaBump)
		if r.Status != c.want {
			t.Errorf("%s: status %d want %d", c.name, r.Status, c.want)
		}
		if r.Status >= StatusNoSpot && !math.IsNaN(r.IV) {
			t.Errorf("%s: failing status must leave iv NaN, got %g", c.name, r.IV)
		}
	}
}

// A zero quote must never reach the solver: the fill is responsible for
// removing zeros, and anything still zero here is absent data.
func TestZeroQuoteIsTreatedAsMissing(t *testing.T) {
	q := quote()
	q.EodBid = fp(0)
	if r := Compute(q, Steps, VegaBump); r.Status != StatusNoQuote {
		t.Errorf("status %d want %d", r.Status, StatusNoQuote)
	}
}

func TestBelowIntrinsicSurfacesFromCompute(t *testing.T) {
	q := Quote{Spot: fp(147.36), Strike: fp(55), EodBid: fp(80), EodAsk: fp(82),
		Rate: fp(0.044), Dividend: fp(0.009), DTE: 30, Call: true}
	if r := Compute(q, Steps, VegaBump); r.Status != StatusBelowIntrinsic {
		t.Errorf("status %d want %d", r.Status, StatusBelowIntrinsic)
	}
}

// Vega is a central difference of the tree price, so a wider bump must give a
// larger absolute step in price but a similar per-point sensitivity.
func TestVegaIsCentralDifferencePerPoint(t *testing.T) {
	q := quote()
	a := Compute(q, Steps, 0.01)
	b := Compute(q, Steps, 0.001)
	if math.Abs(a.Vega-b.Vega)/b.Vega > 0.05 {
		t.Errorf("vega %g at bump 0.01 versus %g at 0.001 differ by more than 5%%", a.Vega, b.Vega)
	}
	if a.Vega > 100 {
		t.Errorf("vega %g looks like a per-unit figure, not per point", a.Vega)
	}
}
