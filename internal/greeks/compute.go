package greeks

import "math"

// VegaBump is the half-width of the central difference used to estimate vega,
// in absolute volatility. The result is normalised by the realised spread and
// scaled to one volatility point, so a smaller bump approaches the true
// derivative rather than shrinking the answer. Task 7 fit this against the
// vendor's own output (TestVegaBumpFit in internal/greeks/parity_test.go).
// The median vega error fell strictly monotonically as the bump shrank, with
// no interior minimum: 0.0001 -> 5.3e-10, 0.001 -> 5.08e-9, 0.005 -> 2.6e-7,
// 0.01 -> 9.8e-7, 0.02 -> 5.1e-6, 0.05 -> 3.1e-4. That shape does not
// identify a bump the vendor used; it shows the vendor's stored vega matches
// the analytic derivative (the limit as the bump goes to zero) to about
// 5.3e-10 on this sample. 0.0001 is kept here only because it is small
// enough to reproduce that derivative, not because it is a discovered
// vendor parameter.
const VegaBump = 0.0001

// Quote is one row's pricing inputs, already filled. Nil or zero quote sides
// mean absent data: the fill removes every zero, so a zero reaching here is
// not a price.
type Quote struct {
	Spot, Strike   *float64
	EodBid, EodAsk *float64
	Rate, Dividend *float64
	DTE            int16
	Call           bool
}

// Result carries the five greeks and the outcome. When Status is StatusNoSpot
// or worse (every status above StatusCopied), every value is NaN rather than
// zero, so a caller writing parquet nulls can tell "no answer" apart from a
// real value of zero.
type Result struct {
	IV, Delta, Gamma, Theta, Vega float64
	Status                        Status
}

func failed(st Status) Result {
	n := math.NaN()
	return Result{IV: n, Delta: n, Gamma: n, Theta: n, Vega: n, Status: st}
}

// present reports whether a quote side carries real data. A nil pointer is
// missing by construction; a present-but-zero value is also treated as
// missing, since the fill stage that runs before this code removes every
// zero, so a zero arriving here is absent data, never a price of nothing.
func present(v *float64) bool { return v != nil && *v > 0 }

// Compute solves implied volatility from the EOD mid and derives the five
// greeks, applying the status precedence of spec section 3.3: missing spot
// outranks a missing quote, which outranks expiry day, which outranks the
// no-arbitrage checks performed inside ImpliedVol.
func Compute(q Quote, steps int, vegaBump float64) Result {
	if q.Spot == nil || *q.Spot <= 0 || q.Strike == nil || *q.Strike <= 0 {
		return failed(StatusNoSpot)
	}
	if !present(q.EodBid) || !present(q.EodAsk) {
		return failed(StatusNoQuote)
	}
	// A missing rate or dividend yield is not a missing quote: spec section
	// 3.3 defines status 4 as an EOD side still absent after the fill, and
	// reporting that here would send anyone debugging a run to the fill
	// instead of to the reference-data columns, which this stage copies from
	// the input and never recomputes.
	if q.Rate == nil || q.Dividend == nil {
		return failed(StatusNoReferenceData)
	}
	if q.DTE <= 0 {
		// At or past expiry the tree is undefined and implied volatility is
		// not identifiable: the price stops depending on it (spec section
		// 3.3). Every value stays NaN, not zero, so a caller writing parquet
		// nulls can tell "no answer" apart from a real value of zero.
		return failed(StatusExpiresToday)
	}

	in := Input{S: *q.Spot, K: *q.Strike, T: float64(q.DTE) / 365,
		R: *q.Rate, Q: *q.Dividend, Call: q.Call, Style: American}
	mid := (*q.EodBid + *q.EodAsk) / 2

	sigma, st := ImpliedVol(in, mid, steps)
	if st != StatusInterior && st != StatusAtBound {
		// StatusBelowIntrinsic or StatusAboveUpperBound: no valid volatility
		// reprices this mid. Every value stays NaN, not zero, so a caller
		// writing parquet nulls can tell "no answer" apart from a real
		// value of zero.
		return failed(st)
	}

	solved := in
	solved.Sigma = sigma
	_, delta, gamma, thetaPerDay := Tree(solved, steps)

	// Vega: a central difference of the tree price around the solved
	// volatility, normalised by the realised spread between the two probes
	// and then scaled to one volatility point (0.01), so the result does not
	// depend on the bump size. The low probe is floored near zero, so when
	// the solved volatility is tiny the two probes are not symmetric about
	// it; that is why the divisor is the realised high-minus-low spread and
	// not simply twice the bump.
	up, down := solved, solved
	hiSig := sigma + vegaBump
	loSig := math.Max(sigma-vegaBump, IVMin/10)
	up.Sigma, down.Sigma = hiSig, loSig
	vega := (Price(up, steps) - Price(down, steps)) / (hiSig - loSig) * 0.01

	return Result{IV: sigma, Delta: delta, Gamma: gamma, Theta: thetaPerDay,
		Vega: vega, Status: st}
}
