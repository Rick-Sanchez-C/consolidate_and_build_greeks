package greeks

import "math"

// The solver interval recovered from the vendor's output. Solutions landing on
// either end are valid answers, not failures: a mid equal to intrinsic value
// means the implied volatility really is zero (spec section 0.4).
const (
	IVMin = 1e-4
	IVMax = 5.0

	ivTol     = 1e-8
	ivMaxIter = 200
	priceEps  = 1e-9
)

// Status records how (or whether) implied volatility was determined for a
// row. The numeric values are written verbatim into the output parquet's
// greeks_status column and are read back by later stages, so this order is a
// data contract: do not reorder, renumber, or insert values.
type Status uint8

const (
	StatusInterior        Status = 0
	StatusAtBound         Status = 1
	StatusCopied          Status = 2
	StatusNoSpot          Status = 3
	StatusNoQuote         Status = 4
	StatusExpiresToday    Status = 5
	StatusBelowIntrinsic  Status = 6
	StatusAboveUpperBound Status = 7
	// StatusNoReferenceData is the risk-free rate or the dividend yield
	// being null. It is appended rather than slotted into its place in the
	// precedence order of spec section 3.3, because the numbers below it are
	// already written into a parquet column that other packages read back:
	// renumbering them to keep the table in numeric order would silently
	// reinterpret every existing value. Precedence is unchanged — it is
	// still resolved with the quote checks, between spot and expiry day.
	StatusNoReferenceData Status = 8
)

// Intrinsic is the immediate-exercise value, which is the lower no-arbitrage
// bound for an American option.
func Intrinsic(in Input) float64 {
	if in.Call {
		return math.Max(in.S-in.K, 0)
	}
	return math.Max(in.K-in.S, 0)
}

// ImpliedVol solves for the volatility that reprices the option at target.
// The no-arbitrage bounds are checked before the solver runs, so a violating
// price never reaches Brent.
//
// A solution that lands exactly on IVMin or IVMax is StatusAtBound, not a
// failure: about 22,000 rows in the real data have a mid exactly equal to
// intrinsic value, whose true implied volatility is zero, and the tree
// priced at IVMin reproduces that mid with zero residual. Returning a
// failure status for them would silently discard valid rows. The two bounds
// are asymmetric in this respect: at or below the price achievable at the
// upper bound is StatusAtBound (a valid answer at IVMax), while strictly
// above it there is no root in [IVMin, IVMax] at all, which is
// StatusAboveUpperBound, a genuine failure. The order of the comparisons
// below is what keeps those two cases from collapsing into one branch.
func ImpliedVol(in Input, target float64, steps int) (float64, Status) {
	if target < Intrinsic(in)-priceEps {
		return 0, StatusBelowIntrinsic
	}
	lo, hi := in, in
	lo.Sigma, hi.Sigma = IVMin, IVMax
	pLo, pHi := Price(lo, steps), Price(hi, steps)
	if target <= pLo+priceEps {
		return IVMin, StatusAtBound
	}
	if target >= pHi-priceEps {
		if target > pHi+priceEps {
			return 0, StatusAboveUpperBound
		}
		return IVMax, StatusAtBound
	}
	f := func(s float64) float64 {
		probe := in
		probe.Sigma = s
		return Price(probe, steps) - target
	}
	sigma, ok := brent(f, IVMin, IVMax, ivTol, ivMaxIter)
	if !ok {
		return 0, StatusAboveUpperBound
	}
	return sigma, StatusInterior
}
