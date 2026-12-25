// Package phase1 streams the year's daily_agg file and every quotes file
// once, routing rows into per-underlying-range spill shards on disk and
// collecting the observed trading-day set (spec §3, phase 1).
package phase1

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/parquet-go/parquet-go"

	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/dates"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/model"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/shard"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/source"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/ticker"
)

const (
	scanBatch     = 8192
	flushEvery    = 100_000
	routeBatch    = 1024
	maxBadSamples = 5
)

type Config struct {
	AggOpener    source.Opener
	AggKey       string // e.g. "daily_agg/2023.parquet" or "2023.parquet"
	QuotesOpener source.Opener
	QuotesKeys   []string // one per trading day, from Opener.List
	Year         int
	NumShards    int // valid shards; bad shard is index NumShards
	SampleEvery  int // sampling stride for shard boundaries
	TmpDir       string
	OnRows       func(n int64) // progress hook, may be nil
}

type Result struct {
	Ranges        shard.Ranges
	TradingDays   map[int32]struct{}
	AggRows       int64
	QuoteRows     int64
	BadTickerRows int64
	OutOfYearRows int64    // defensive: rows whose date falls outside Year, skipped
	BadSamples    []string // up to 5 example unparseable tickers
}

// spill buffers rows per shard and flushes the parquet writer periodically
// so ~2*(N+1) open writers don't hold unbounded memory.
type spill[T any] struct {
	f       *os.File
	w       *parquet.GenericWriter[T]
	buf     []T
	pending int
}

func newSpill[T any](path string) (*spill[T], error) {
	f, err := os.Create(path)
	if err != nil {
		return nil, err
	}
	return &spill[T]{f: f, w: parquet.NewGenericWriter[T](f)}, nil
}

func (s *spill[T]) add(row T) error {
	s.buf = append(s.buf, row)
	if len(s.buf) >= routeBatch {
		return s.drain()
	}
	return nil
}

func (s *spill[T]) drain() error {
	if len(s.buf) == 0 {
		return nil
	}
	if _, err := s.w.Write(s.buf); err != nil {
		return err
	}
	s.pending += len(s.buf)
	s.buf = s.buf[:0]
	if s.pending >= flushEvery {
		s.pending = 0
		return s.w.Flush()
	}
	return nil
}

func (s *spill[T]) close() error {
	if err := s.drain(); err != nil {
		s.f.Close()
		return err
	}
	if err := s.w.Close(); err != nil {
		s.f.Close()
		return err
	}
	return s.f.Close()
}

func Run(cfg Config) (*Result, error) {
	samples, _, err := source.SampleAggUnderlyings(cfg.AggOpener, cfg.AggKey, cfg.SampleEvery)
	if err != nil {
		return nil, err
	}
	res := &Result{
		Ranges:      shard.Compute(samples, cfg.NumShards),
		TradingDays: map[int32]struct{}{},
	}
	n := res.Ranges.N() // may be < cfg.NumShards if few distinct underlyings
	aggSpills := make([]*spill[model.AggRow], n+1)
	quoteSpills := make([]*spill[model.QuoteSpillRow], n+1)
	for i := 0; i <= n; i++ {
		if aggSpills[i], err = newSpill[model.AggRow](
			filepath.Join(cfg.TmpDir, fmt.Sprintf("shard_%04d_agg.parquet", i))); err != nil {
			return nil, err
		}
		if quoteSpills[i], err = newSpill[model.QuoteSpillRow](
			filepath.Join(cfg.TmpDir, fmt.Sprintf("shard_%04d_quotes.parquet", i))); err != nil {
			return nil, err
		}
	}

	// route returns the shard index for a ticker, n for unparseable ones.
	route := func(tk string) int {
		p, ok := ticker.Parse(tk)
		if !ok {
			res.BadTickerRows++
			if len(res.BadSamples) < maxBadSamples {
				res.BadSamples = append(res.BadSamples, tk)
			}
			return n
		}
		return res.Ranges.Index(p.Underlying)
	}

	_, err = source.ScanAgg(cfg.AggOpener, cfg.AggKey, scanBatch, func(rows []model.AggRow) error {
		for _, r := range rows {
			if dates.Year(r.Date) != cfg.Year {
				res.OutOfYearRows++
				continue
			}
			res.AggRows++
			res.TradingDays[r.Date] = struct{}{}
			if err := aggSpills[route(r.Ticker)].add(r); err != nil {
				return err
			}
		}
		if cfg.OnRows != nil {
			cfg.OnRows(int64(len(rows)))
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("daily_agg %s: %w", cfg.AggKey, err)
	}

	dateCache := map[string]int32{}
	for _, key := range cfg.QuotesKeys {
		_, err := source.ScanQuotes(cfg.QuotesOpener, key, scanBatch, func(rows []model.QuoteSrcRow) error {
			for _, r := range rows {
				day, ok := dateCache[r.Date]
				if !ok {
					var err error
					if day, err = dates.ParseISO(r.Date); err != nil {
						return fmt.Errorf("bad date %q in %s: %w", r.Date, key, err)
					}
					dateCache[r.Date] = day
				}
				if dates.Year(day) != cfg.Year {
					res.OutOfYearRows++
					continue
				}
				res.QuoteRows++
				res.TradingDays[day] = struct{}{}
				sp := model.QuoteSpillRow{Ticker: r.Ticker, Date: day,
					SodBid: r.SodBid, SodAsk: r.SodAsk, Sod15Bid: r.Sod15Bid,
					Sod15Ask: r.Sod15Ask, EodBid: r.EodBid, EodAsk: r.EodAsk}
				if err := quoteSpills[route(r.Ticker)].add(sp); err != nil {
					return err
				}
			}
			if cfg.OnRows != nil {
				cfg.OnRows(int64(len(rows)))
			}
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("quotes %s: %w", key, err)
		}
	}

	for i := 0; i <= n; i++ {
		if err := aggSpills[i].close(); err != nil {
			return nil, err
		}
		if err := quoteSpills[i].close(); err != nil {
			return nil, err
		}
	}
	return res, nil
}
