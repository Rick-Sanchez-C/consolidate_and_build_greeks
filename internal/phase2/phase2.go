// Package phase2 joins each spill shard in memory — daily_agg + quotes +
// synthetic calendar + underlying prices — and appends the sorted rows to
// the yearly output parquet, shard by shard in alphabetical order (spec §3).
package phase2

import (
	"fmt"
	"os"
	"slices"

	"github.com/parquet-go/parquet-go"

	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/calendar"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/model"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/source"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/ticker"
)

type Config struct {
	TmpDir      string
	NumShards   int           // valid shards; bad shard = index NumShards
	StockOpener source.Opener // keys: "{UNDERLYING}_full_daily.parquet"
	Cal         *calendar.Calendar
	OutPath     string
	Workers     int           // >=1; shard joins run in parallel, writes stay in order
	OnShardDone func(i int)   // progress hook, may be nil
	OnRows      func(n int64) // rows written hook, may be nil
}

type Summary struct {
	RowsWritten        int64
	CalendarOnlyRows   int64    // synthetic rows present in neither source
	MissingUnderlyings []string // sorted, deduped: no stock_daily file
	MissingPriceDays   int64    // (underlying,date) pairs absent from an existing stock file
}

type contract struct {
	agg    map[int32]model.AggRow
	quotes map[int32]model.QuoteSpillRow
	first  int32
}

type shardResult struct {
	rows []model.OutputRow
	sum  Summary
	err  error
}

func Run(cfg Config) (*Summary, error) {
	out, err := os.Create(cfg.OutPath)
	if err != nil {
		return nil, err
	}
	w := parquet.NewGenericWriter[model.OutputRow](out)

	nShards := cfg.NumShards + 1 // + bad shard
	results := make([]chan shardResult, nShards)
	sem := make(chan struct{}, max(cfg.Workers, 1))
	for i := 0; i < nShards; i++ {
		results[i] = make(chan shardResult, 1)
		go func(i int) {
			sem <- struct{}{}
			defer func() { <-sem }()
			rows, sum, err := joinShard(cfg, i, i == cfg.NumShards)
			results[i] <- shardResult{rows: rows, sum: sum, err: err}
		}(i)
	}

	total := Summary{}
	missing := map[string]struct{}{}
	for i := 0; i < nShards; i++ {
		r := <-results[i]
		if r.err != nil {
			out.Close()
			return nil, fmt.Errorf("shard %d: %w", i, r.err)
		}
		if len(r.rows) > 0 {
			if _, err := w.Write(r.rows); err != nil {
				out.Close()
				return nil, err
			}
			if err := w.Flush(); err != nil { // one row group per shard
				out.Close()
				return nil, err
			}
		}
		total.RowsWritten += r.sum.RowsWritten
		total.CalendarOnlyRows += r.sum.CalendarOnlyRows
		total.MissingPriceDays += r.sum.MissingPriceDays
		for _, u := range r.sum.MissingUnderlyings {
			missing[u] = struct{}{}
		}
		if cfg.OnShardDone != nil {
			cfg.OnShardDone(i)
		}
		if cfg.OnRows != nil {
			cfg.OnRows(r.sum.RowsWritten)
		}
	}
	if err := w.Close(); err != nil {
		out.Close()
		return nil, err
	}
	if err := out.Close(); err != nil {
		return nil, err
	}
	for u := range missing {
		total.MissingUnderlyings = append(total.MissingUnderlyings, u)
	}
	slices.Sort(total.MissingUnderlyings)
	return &total, nil
}

func joinShard(cfg Config, idx int, bad bool) ([]model.OutputRow, Summary, error) {
	var sum Summary
	o := source.NewLocalDir(cfg.TmpDir)
	contracts := map[string]*contract{}
	get := func(tk string, day int32) *contract {
		c := contracts[tk]
		if c == nil {
			c = &contract{agg: map[int32]model.AggRow{}, quotes: map[int32]model.QuoteSpillRow{}, first: day}
			contracts[tk] = c
		}
		if day < c.first {
			c.first = day
		}
		return c
	}
	aggKey := fmt.Sprintf("shard_%04d_agg.parquet", idx)
	if _, err := source.ScanAgg(o, aggKey, 8192, func(rows []model.AggRow) error {
		for _, r := range rows {
			get(r.Ticker, r.Date).agg[r.Date] = r
		}
		return nil
	}); err != nil {
		return nil, sum, err
	}
	quotesKey := fmt.Sprintf("shard_%04d_quotes.parquet", idx)
	if _, err := source.ScanQuoteSpill(o, quotesKey, 8192, func(rows []model.QuoteSpillRow) error {
		for _, r := range rows {
			get(r.Ticker, r.Date).quotes[r.Date] = r
		}
		return nil
	}); err != nil {
		return nil, sum, err
	}

	// load every stock file this shard needs, once
	prices := map[string]map[int32]model.StockPrice{}
	parsed := map[string]ticker.Parsed{}
	if !bad {
		for tk := range contracts {
			p, ok := ticker.Parse(tk)
			if !ok { // cannot happen: phase 1 routed unparseables to the bad shard
				return nil, sum, fmt.Errorf("unparseable ticker %q in valid shard %d", tk, idx)
			}
			parsed[tk] = p
			if _, seen := prices[p.Underlying]; !seen {
				m, err := source.LoadStock(cfg.StockOpener, p.Underlying+"_full_daily.parquet")
				if err != nil {
					return nil, sum, err
				}
				if m == nil {
					sum.MissingUnderlyings = append(sum.MissingUnderlyings, p.Underlying)
				}
				prices[p.Underlying] = m // nil map = missing file
			}
		}
	}

	tickers := make([]string, 0, len(contracts))
	for tk := range contracts {
		tickers = append(tickers, tk)
	}
	slices.Sort(tickers)

	var rows []model.OutputRow
	for _, tk := range tickers {
		c := contracts[tk]
		var days []int32
		var p ticker.Parsed
		var hasParse bool
		if !bad {
			p, hasParse = parsed[tk], true
			last := min(p.Expiry, cfg.Cal.Last())
			days = mergeDays(cfg.Cal.Between(c.first, last), c.agg, c.quotes)
		} else {
			days = mergeDays(nil, c.agg, c.quotes)
		}
		for _, day := range days {
			row := model.OutputRow{Ticker: tk, Date: day}
			inAgg, inQuotes := false, false
			if a, ok := c.agg[day]; ok {
				inAgg = true
				row.Volume, row.Open, row.High, row.Low, row.Close, row.Transactions =
					&a.Volume, &a.Open, &a.High, &a.Low, &a.Close, &a.Transactions
			}
			if q, ok := c.quotes[day]; ok {
				inQuotes = true
				row.SodBid, row.SodAsk, row.Sod15Bid, row.Sod15Ask, row.EodBid, row.EodAsk =
					q.SodBid, q.SodAsk, q.Sod15Bid, q.Sod15Ask, q.EodBid, q.EodAsk
			}
			if !inAgg && !inQuotes {
				sum.CalendarOnlyRows++
			}
			if hasParse {
				und, ot, strike, exp := p.Underlying, p.OptionType, p.Strike, p.Expiry
				row.Underlying, row.OptionType, row.Strike, row.ExpiryDate = &und, &ot, &strike, &exp
				if m := prices[p.Underlying]; m != nil {
					if sp, ok := m[day]; ok {
						cl, adj := sp.Close, sp.AdjustedClose
						row.UnderlyingClose, row.UnderlyingAdjustedClose = &cl, &adj
					} else {
						sum.MissingPriceDays++
					}
				}
			}
			rows = append(rows, row)
			sum.RowsWritten++
		}
	}
	return rows, sum, nil
}

// mergeDays unions the calendar window with the days observed in either
// source (a row exists if it is in the synthetic calendar OR a source).
func mergeDays(cal []int32, agg map[int32]model.AggRow, quotes map[int32]model.QuoteSpillRow) []int32 {
	set := map[int32]struct{}{}
	for _, d := range cal {
		set[d] = struct{}{}
	}
	for d := range agg {
		set[d] = struct{}{}
	}
	for d := range quotes {
		set[d] = struct{}{}
	}
	days := make([]int32, 0, len(set))
	for d := range set {
		days = append(days, d)
	}
	slices.Sort(days)
	return days
}
