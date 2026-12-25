// Package rebuild turns one input row group into output rows: group by
// contract, run the fill, recompute the greeks only where the EOD mid changed
// or was absent, and derive the extra columns (spec sections 2, 3 and 4).
//
// Parallelism is per contract inside a row group rather than per row group,
// because the largest row group is 850 MB uncompressed and memory, not cores,
// is the binding constraint (spec section 5).
package rebuild

import (
	"fmt"
	"sync"

	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/derive"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/fill"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/greeks"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/model"
)

// Stats tallies what RowGroup did to one row group. ByStatus is indexed by
// the greeks.Status values, which range 0-8.
type Stats struct {
	Rows       int64
	Recomputed int64
	Copied     int64
	ByStatus   [9]int64
}

// add folds another Stats into s.
func (s *Stats) add(o Stats) {
	s.Rows += o.Rows
	s.Recomputed += o.Recomputed
	s.Copied += o.Copied
	for i := range s.ByStatus {
		s.ByStatus[i] += o.ByStatus[i]
	}
}

// Group splits a ticker-ordered slice into per-contract runs without copying
// any row: each element of the result is a subslice of rows.
func Group(rows []model.GreeksRow) [][]model.GreeksRow {
	var out [][]model.GreeksRow
	start := 0
	for i := 1; i <= len(rows); i++ {
		if i == len(rows) || rows[i].Ticker != rows[start].Ticker {
			out = append(out, rows[start:i])
			start = i
		}
	}
	return out
}

func fp32(v float64) *float32 {
	f := float32(v)
	return &f
}

// Contract fills and recomputes one contract's rows, which must be sorted by
// date and share a ticker. c is the quote state carried in from the previous
// year, if any.
//
// The date order is checked rather than assumed. The whole cascade of spec
// section 2.3 is a forward walk: out-of-order or repeated dates would carry
// values backward in time and produce fills that look valid and are wrong,
// with nothing downstream able to notice. The check is one comparison per
// row against a tree solve, so it costs nothing measurable.
func Contract(in []model.GreeksRow, c fill.Carry, steps int, vegaBump float64) ([]model.V2Row, error) {
	for i := 1; i < len(in); i++ {
		if in[i].Date <= in[i-1].Date {
			return nil, fmt.Errorf("%s: input is not sorted by date: row %d is %d after %d",
				in[i].Ticker, i, in[i].Date, in[i-1].Date)
		}
	}
	days := make([]fill.Day, len(in))
	for i, r := range in {
		days[i] = fill.Day{Date: r.Date,
			Sod:   fill.Snap{Bid: r.SodBid, Ask: r.SodAsk},
			Sod15: fill.Snap{Bid: r.Sod15Bid, Ask: r.Sod15Ask},
			Eod:   fill.Snap{Bid: r.EodBid, Ask: r.EodAsk}}
	}
	codes := fill.Contract(days, c)

	out := make([]model.V2Row, len(in))
	for i, r := range in {
		o := model.V2Row{
			Ticker: r.Ticker, Underlying: r.Underlying, OptionType: r.OptionType,
			Date: r.Date, Volume: r.Volume, Open: r.Open, High: r.High, Low: r.Low,
			Close: r.Close, Transactions: r.Transactions,
			SodBid: days[i].Sod.Bid, SodAsk: days[i].Sod.Ask,
			Sod15Bid: days[i].Sod15.Bid, Sod15Ask: days[i].Sod15.Ask,
			EodBid: days[i].Eod.Bid, EodAsk: days[i].Eod.Ask,
			UnderlyingClose:         r.UnderlyingClose,
			UnderlyingAdjustedClose: r.UnderlyingAdjustedClose,
			Strike:                  r.Strike, ExpiryDate: r.ExpiryDate,
			RiskFreeRate: r.RiskFreeRate, DividendYield: r.DividendYield,
			SodBidFill: codes[i].SodBid, SodAskFill: codes[i].SodAsk,
			Sod15BidFill: codes[i].Sod15Bid, Sod15AskFill: codes[i].Sod15Ask,
			EodBidFill: codes[i].EodBid, EodAskFill: codes[i].EodAsk,
		}
		if r.ExpiryDate != nil {
			o.DTE = derive.DTE(r.Date, *r.ExpiryDate)
		}
		o.MoneynessBP = derive.MoneynessBP(r.UnderlyingClose, r.Strike)
		call := r.OptionType != nil && *r.OptionType == "C"
		o.MoneyClass = derive.MoneyClass(o.MoneynessBP, call)

		// The recompute condition (spec section 3.2): recompute when either
		// EOD side carries a fill code other than observed, or when the
		// vendor's own IV is null. Everything else is copied unchanged. A
		// row whose mid changed but is copied would ship a greek that
		// contradicts the quote next to it, which is the defect this
		// project exists to remove, so this check runs before anything
		// touches the solver.
		midChanged := codes[i].EodBid != fill.CodeObserved ||
			codes[i].EodAsk != fill.CodeObserved
		if !midChanged && r.IV != nil {
			o.IV, o.Delta, o.Gamma = r.IV, r.Delta, r.Gamma
			o.Theta, o.Vega = r.Theta, r.Vega
			o.GreeksStatus = uint8(greeks.StatusCopied)
			out[i] = o
			continue
		}

		var rate, div *float64
		if r.RiskFreeRate != nil {
			v := float64(*r.RiskFreeRate)
			rate = &v
		}
		if r.DividendYield != nil {
			v := float64(*r.DividendYield)
			div = &v
		}
		res := greeks.Compute(greeks.Quote{
			Spot: r.UnderlyingClose, Strike: r.Strike,
			EodBid: days[i].Eod.Bid, EodAsk: days[i].Eod.Ask,
			Rate: rate, Dividend: div, DTE: o.DTE, Call: call,
		}, steps, vegaBump)
		o.GreeksStatus = uint8(res.Status)
		if res.Status == greeks.StatusInterior || res.Status == greeks.StatusAtBound {
			o.IV, o.Delta = fp32(res.IV), fp32(res.Delta)
			o.Gamma, o.Theta, o.Vega = fp32(res.Gamma), fp32(res.Theta), fp32(res.Vega)
		}
		out[i] = o
	}
	return out, nil
}

// RowGroup processes every contract of one row group, preserving input
// order in the returned rows regardless of the worker count. carry supplies
// the quote state entering each contract from the previous year, keyed by
// ticker; a nil map or a missing key means no carry.
func RowGroup(rows []model.GreeksRow, carry map[string]fill.Carry, steps int,
	vegaBump float64, workers int) ([]model.V2Row, Stats, error) {
	groups := Group(rows)
	results := make([][]model.V2Row, len(groups))
	errs := make([]error, len(groups))
	if workers < 1 {
		workers = 1
	}
	sem := make(chan struct{}, workers)
	var wg sync.WaitGroup
	for gi := range groups {
		wg.Add(1)
		sem <- struct{}{}
		go func(gi int) {
			defer wg.Done()
			defer func() { <-sem }()
			results[gi], errs[gi] = Contract(groups[gi], carry[groups[gi][0].Ticker], steps, vegaBump)
		}(gi)
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return nil, Stats{}, err
		}
	}

	out := make([]model.V2Row, 0, len(rows))
	var st Stats
	for _, rs := range results {
		var gs Stats
		for _, r := range rs {
			out = append(out, r)
			gs.Rows++
			if r.GreeksStatus == uint8(greeks.StatusCopied) {
				gs.Copied++
			} else {
				gs.Recomputed++
			}
			if int(r.GreeksStatus) < len(gs.ByStatus) {
				gs.ByStatus[r.GreeksStatus]++
			}
		}
		st.add(gs)
	}
	return out, st, nil
}
