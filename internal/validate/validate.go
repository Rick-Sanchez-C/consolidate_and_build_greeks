// Package validate enforces the invariants of spec section 7. Invariants
// abort the run; Diagnostics only counts, because some patterns the run must
// report are legitimate: American options deep in the money can show positive
// theta, and the vendor's own method produces negative gamma at a low rate.
package validate

import (
	"fmt"
	"math"

	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/dates"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/fill"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/greeks"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/model"
)

type sideCheck struct {
	name string
	val  *float64
	code uint8
}

// nanCheck names one float32-valued output column to scan for NaN/Inf.
type nanCheck struct {
	name string
	val  *float32
}

// nanCheck64 names one float64-valued output column to scan for NaN/Inf.
type nanCheck64 struct {
	name string
	val  *float64
}

// Invariants returns the first violation it finds, naming the row.
func Invariants(rows []model.V2Row) error {
	seen := make(map[string]struct{}, len(rows))
	for i := range rows {
		r := &rows[i]
		key := r.Ticker + "|" + dates.ToISO(r.Date)
		if _, dup := seen[key]; dup {
			return fmt.Errorf("duplicate key %s", key)
		}
		seen[key] = struct{}{}

		// A null expiry would leave DTE at its zero value, which is not a
		// null but a claim that the contract expires today: the column would
		// be wrong and greeks_status would report StatusExpiresToday about a
		// contract whose expiry is simply unknown. The input has never been
		// observed to carry one, so this aborts rather than degrading.
		if r.ExpiryDate == nil {
			return fmt.Errorf("%s %s: expiry_date is null; dte and greeks_status cannot be derived", r.Ticker, key)
		}

		for _, c := range []sideCheck{
			{"sod_bid", r.SodBid, r.SodBidFill}, {"sod_ask", r.SodAsk, r.SodAskFill},
			{"sod15_bid", r.Sod15Bid, r.Sod15BidFill}, {"sod15_ask", r.Sod15Ask, r.Sod15AskFill},
			{"eod_bid", r.EodBid, r.EodBidFill}, {"eod_ask", r.EodAsk, r.EodAskFill},
		} {
			if c.val != nil && *c.val == 0 {
				return fmt.Errorf("%s %s: zero survived the fill in %s", r.Ticker, key, c.name)
			}
			if c.val != nil && *c.val < 0 {
				return fmt.Errorf("%s %s: negative %s", r.Ticker, key, c.name)
			}
			none := c.code&^fill.CodeZeroFlag == fill.CodeNone
			if none != (c.val == nil) {
				return fmt.Errorf("%s %s: %s code %d disagrees with value %v",
					r.Ticker, key, c.name, c.code, c.val)
			}
		}

		hasAll := r.IV != nil && r.Delta != nil && r.Gamma != nil &&
			r.Theta != nil && r.Vega != nil
		hasAny := r.IV != nil || r.Delta != nil || r.Gamma != nil ||
			r.Theta != nil || r.Vega != nil
		carries := greeks.Status(r.GreeksStatus) <= greeks.StatusCopied
		if carries && !hasAll {
			return fmt.Errorf("%s %s: status %d must carry all five greeks",
				r.Ticker, key, r.GreeksStatus)
		}
		if !carries && hasAny {
			return fmt.Errorf("%s %s: status %d must leave the greeks null",
				r.Ticker, key, r.GreeksStatus)
		}
		if r.GreeksStatus > uint8(greeks.StatusNoReferenceData) {
			return fmt.Errorf("%s %s: unknown status %d", r.Ticker, key, r.GreeksStatus)
		}

		// A NaN or Inf value compares false against every "<= 0" guard above,
		// so it would otherwise flow straight through into a float32 parquet
		// column looking like a plausible number. Every greek, every quote,
		// and the pricing inputs (spot, strike, rate, dividend yield) must be
		// finite.
		for _, c := range []nanCheck{
			{"iv", r.IV}, {"delta", r.Delta}, {"gamma", r.Gamma},
			{"theta", r.Theta}, {"vega", r.Vega},
			{"risk_free_rate", r.RiskFreeRate}, {"dividend_yield", r.DividendYield},
		} {
			if c.val != nil && (math.IsNaN(float64(*c.val)) || math.IsInf(float64(*c.val), 0)) {
				return fmt.Errorf("%s %s: %s is not finite (%v)", r.Ticker, key, c.name, *c.val)
			}
		}
		for _, c := range []nanCheck64{
			{"sod_bid", r.SodBid}, {"sod_ask", r.SodAsk},
			{"sod15_bid", r.Sod15Bid}, {"sod15_ask", r.Sod15Ask},
			{"eod_bid", r.EodBid}, {"eod_ask", r.EodAsk},
			{"underlying_close", r.UnderlyingClose}, {"strike", r.Strike},
		} {
			if c.val != nil && (math.IsNaN(*c.val) || math.IsInf(*c.val, 0)) {
				return fmt.Errorf("%s %s: %s is not finite (%v)", r.Ticker, key, c.name, *c.val)
			}
		}
	}
	return nil
}

// Reprice feeds the stored volatility back into the tree on one row in every
// `every` and checks it returns the mid it was solved from. Copied rows are
// skipped: their mid was never re-solved.
//
// tol is *relative to the price*: the residual is compared against
// tol * max(1, mid), so tol = 1e-5 means one part in a hundred thousand of
// the mid rather than a hundredth of a cent at every price. An absolute
// tolerance cannot work here, because the volatility fed back in is the
// float32 stored in the row, not the float64 Brent solved. Float32 rounding
// of a volatility is about 1.5e-8 in absolute terms and the price error it
// produces scales with vega, so on a high-priced underlying the residual of
// a perfectly converged solve exceeds any fixed absolute tolerance of this
// size. The max(1, mid) floor keeps the tolerance from collapsing to nothing
// on penny options, where an absolute floor is the meaningful one.
func Reprice(rows []model.V2Row, steps, every int, tol float64) (int, float64, error) {
	if every < 1 {
		every = 1
	}
	var checked int
	var worst float64
	for i := 0; i < len(rows); i += every {
		r := &rows[i]
		if greeks.Status(r.GreeksStatus) != greeks.StatusInterior {
			continue
		}
		if r.IV == nil || r.UnderlyingClose == nil || r.Strike == nil ||
			r.EodBid == nil || r.EodAsk == nil || r.RiskFreeRate == nil ||
			r.DividendYield == nil || r.DTE <= 0 {
			continue
		}
		in := greeks.Input{S: *r.UnderlyingClose, K: *r.Strike,
			T: float64(r.DTE) / 365, R: float64(*r.RiskFreeRate),
			Q: float64(*r.DividendYield), Sigma: float64(*r.IV),
			Call:  r.OptionType != nil && *r.OptionType == "C",
			Style: greeks.American}
		mid := (*r.EodBid + *r.EodAsk) / 2
		d := math.Abs(greeks.Price(in, steps) - mid)
		if d > worst {
			worst = d
		}
		checked++
		if lim := tol * math.Max(1, mid); d > lim {
			return checked, worst, fmt.Errorf("%s %s: iv %g reprices %g away from mid %g (relative tolerance %g allows %g)",
				r.Ticker, dates.ToISO(r.Date), *r.IV, d, mid, tol, lim)
		}
	}
	return checked, worst, nil
}

type Counts struct {
	DeltaOutOfRange   int64
	CallDeltaNegative int64
	PutDeltaPositive  int64
	GammaNegative     int64
	VegaNegative      int64
	ThetaPositive     int64
}

// Diagnostics counts sign and range anomalies. None of them aborts a run.
func Diagnostics(rows []model.V2Row) Counts {
	var c Counts
	for i := range rows {
		r := &rows[i]
		if r.Delta != nil {
			d := *r.Delta
			if d < -1 || d > 1 {
				c.DeltaOutOfRange++
			}
			call := r.OptionType != nil && *r.OptionType == "C"
			if call && d < 0 {
				c.CallDeltaNegative++
			}
			if !call && d > 0 {
				c.PutDeltaPositive++
			}
		}
		if r.Gamma != nil && *r.Gamma < 0 {
			c.GammaNegative++
		}
		if r.Vega != nil && *r.Vega < 0 {
			c.VegaNegative++
		}
		if r.Theta != nil && *r.Theta > 0 {
			c.ThetaPositive++
		}
	}
	return c
}
