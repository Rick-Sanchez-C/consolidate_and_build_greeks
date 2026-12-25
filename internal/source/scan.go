package source

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"

	"github.com/parquet-go/parquet-go"

	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/dates"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/model"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/ticker"
)

// scanParquet streams a parquet file as batches of T. T may declare a subset
// of the file's columns; parquet-go's schema conversion skips the rest.
func scanParquet[T any](o Opener, key string, batch int, fn func([]T) error) (int64, error) {
	r, size, closer, err := o.Open(context.Background(), key)
	if err != nil {
		return 0, fmt.Errorf("open %s: %w", key, err)
	}
	defer closer()
	pf, err := parquet.OpenFile(r, size)
	if err != nil {
		return 0, fmt.Errorf("parquet-go cannot open %s: %w (STOP: report this file)", key, err)
	}
	pr := parquet.NewGenericReader[T](pf)
	defer pr.Close()
	var total int64
	for {
		// Fresh slice per call: callers may buffer rows across batches, and
		// reusing the slice would let the reader recycle pointer fields
		// (*float64) of rows a caller still holds.
		rows := make([]T, batch)
		n, err := pr.Read(rows)
		if n > 0 {
			total += int64(n)
			if cbErr := fn(rows[:n]); cbErr != nil {
				return total, cbErr
			}
		}
		if err == io.EOF {
			return total, nil
		}
		if err != nil {
			return total, fmt.Errorf("parquet-go cannot read %s: %w (STOP: report this file)", key, err)
		}
	}
}

func ScanAgg(o Opener, key string, batch int, fn func([]model.AggRow) error) (int64, error) {
	return scanParquet[model.AggRow](o, key, batch, fn)
}

func ScanQuotes(o Opener, key string, batch int, fn func([]model.QuoteSrcRow) error) (int64, error) {
	return scanParquet[model.QuoteSrcRow](o, key, batch, fn)
}

func ScanQuoteSpill(o Opener, key string, batch int, fn func([]model.QuoteSpillRow) error) (int64, error) {
	return scanParquet[model.QuoteSpillRow](o, key, batch, fn)
}

func ScanGreeks(o Opener, key string, batch int, fn func([]model.GreeksRow) error) (int64, error) {
	return scanParquet[model.GreeksRow](o, key, batch, fn)
}

type tickerOnly struct {
	Ticker string `parquet:"ticker"`
}

// SampleAggUnderlyings reads only the ticker column of a daily_agg file and
// returns every `every`-th row's parsed underlying, plus the total row count.
func SampleAggUnderlyings(o Opener, key string, every int) ([]string, int64, error) {
	if every < 1 {
		every = 1
	}
	var samples []string
	var i int64
	total, err := scanParquet[tickerOnly](o, key, 4096, func(rows []tickerOnly) error {
		for _, row := range rows {
			if i%int64(every) == 0 {
				if p, ok := ticker.Parse(row.Ticker); ok {
					samples = append(samples, p.Underlying)
				}
			}
			i++
		}
		return nil
	})
	return samples, total, err
}

// LoadStock loads one stock_daily file into a date->price map.
// A missing file returns (nil, nil): the caller counts it as a missing
// underlying (spec §1) — it is data absence, not a failure.
func LoadStock(o Opener, key string) (map[int32]model.StockPrice, error) {
	m := map[int32]model.StockPrice{}
	_, err := scanParquet[model.StockRow](o, key, 1024, func(rows []model.StockRow) error {
		for _, r := range rows {
			m[dates.FromTime(r.Date)] = model.StockPrice{Close: r.Close, AdjustedClose: r.AdjustedClose}
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	return m, nil
}

// ScanCarry streams a persisted carry file as batches of T. It is generic
// over T, rather than tied to one concrete row type, so callers such as
// internal/carry can define their own row shape without duplicating the
// parquet-reading machinery in this file.
func ScanCarry[T any](o Opener, key string, batch int, fn func([]T) error) (int64, error) {
	return scanParquet[T](o, key, batch, fn)
}
