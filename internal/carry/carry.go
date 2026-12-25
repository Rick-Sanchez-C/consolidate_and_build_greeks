// Package carry derives the fill state that enters a year from the year
// before it. Reading the previous year's input directly, rather than chaining
// the runs, is what lets every year be processed independently and retried on
// its own after a Spot interruption (spec section 2.5).
//
// A contract with no valid EOD anywhere in the previous year starts the new
// year unfilled: resolving it would need the year before that, which this
// pre-pass deliberately does not read.
package carry

import (
	"errors"
	"io/fs"
	"os"

	"github.com/parquet-go/parquet-go"

	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/fill"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/source"
)

// Row is the persisted carry shape. The two value columns keep their
// eod_ names because that is where the carried value is consumed — it enters
// the next year as the state before its first SOD — but the value itself is
// the last valid quote across all six slots of the previous year, not only
// its EOD ones (see Build).
type Row struct {
	Ticker string   `parquet:"ticker,zstd"`
	EodBid *float64 `parquet:"eod_bid,optional,zstd"`
	EodAsk *float64 `parquet:"eod_ask,optional,zstd"`
	Date   int32    `parquet:"date,date,zstd"`
}

// srcRow is the narrow projection of the previous year's input that the
// pre-pass actually needs: nine of the file's twenty-seven columns.
// Scanning with the full model.GreeksRow would decode every column of an
// 8-11 GB file to read these, which is the whole cost of the pre-pass.
// parquet-go's schema conversion reads only the columns a type declares.
type srcRow struct {
	Ticker     string   `parquet:"ticker"`
	Date       int32    `parquet:"date,date"`
	ExpiryDate *int32   `parquet:"expiry_date,optional,date"`
	SodBid     *float64 `parquet:"sod_bid,optional"`
	SodAsk     *float64 `parquet:"sod_ask,optional"`
	Sod15Bid   *float64 `parquet:"sod15_bid,optional"`
	Sod15Ask   *float64 `parquet:"sod15_ask,optional"`
	EodBid     *float64 `parquet:"eod_bid,optional"`
	EodAsk     *float64 `parquet:"eod_ask,optional"`
}

// Build scans one year's input and returns the state each contract still
// alive after lastTradingDay carries into the next year, plus the rows to
// persist.
//
// The carried value is the last valid value of each side across **all six
// quote slots**, walked in the cascade's own temporal order
// (sod, sod15, eod) within each day, not just the EOD pair. The cascade of
// spec section 2.3 is one sequence per contract, so its state at the end of
// the year is whatever was printed last anywhere in that sequence: a
// contract whose final EOD is absent but whose final SOD15 is not would
// otherwise start the new year one observation staler than the fill inside
// the year would have left it, and the carry would not be the filled
// end-of-year state the spec says it is.
//
// Rows are consumed in file order, which is by ticker then ascending date;
// internal/rebuild enforces that ordering on the same files.
func Build(o source.Opener, key string, lastTradingDay int32) (map[string]fill.Carry, []Row, error) {
	type state struct {
		bid, ask *float64
		day      int32
		expiry   int32
		hasExp   bool
	}
	acc := map[string]*state{}
	_, err := source.ScanCarry[srcRow](o, key, 8192, func(rows []srcRow) error {
		for i := range rows {
			r := rows[i]
			s := acc[r.Ticker]
			if s == nil {
				s = &state{}
				acc[r.Ticker] = s
			}
			if r.ExpiryDate != nil {
				s.expiry, s.hasExp = *r.ExpiryDate, true
			}
			for _, side := range [3][2]*float64{
				{r.SodBid, r.SodAsk}, {r.Sod15Bid, r.Sod15Ask}, {r.EodBid, r.EodAsk},
			} {
				if v := side[0]; v != nil && *v > 0 {
					s.bid = v
					if r.Date > s.day {
						s.day = r.Date
					}
				}
				if v := side[1]; v != nil && *v > 0 {
					s.ask = v
					if r.Date > s.day {
						s.day = r.Date
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	out := map[string]fill.Carry{}
	var persist []Row
	for tk, s := range acc {
		if !s.hasExp || s.expiry <= lastTradingDay {
			continue // expired inside the year: nothing to carry
		}
		if s.bid == nil && s.ask == nil {
			continue
		}
		out[tk] = fill.Carry{Bid: s.bid, Ask: s.ask}
		persist = append(persist, Row{Ticker: tk, EodBid: s.bid, EodAsk: s.ask, Date: s.day})
	}
	return out, persist, nil
}

// Write persists the carry rows.
func Write(path string, rows []Row) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	w := parquet.NewGenericWriter[Row](f)
	if len(rows) > 0 {
		if _, err := w.Write(rows); err != nil {
			f.Close()
			return err
		}
	}
	if err := w.Close(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// Load reads a persisted carry. A missing file is an empty carry, not an
// error: 2022 is the first processable year and has no predecessor.
func Load(o source.Opener, key string) (map[string]fill.Carry, error) {
	out := map[string]fill.Carry{}
	_, err := scanRows(o, key, func(rows []Row) error {
		for i := range rows {
			out[rows[i].Ticker] = fill.Carry{Bid: rows[i].EodBid, Ask: rows[i].EodAsk}
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, os.ErrNotExist) {
			return map[string]fill.Carry{}, nil
		}
		return nil, err
	}
	return out, nil
}

// scanRows is a thin alias so the generic parquet-reading machinery stays in
// package source.
func scanRows(o source.Opener, key string, fn func([]Row) error) (int64, error) {
	return source.ScanCarry[Row](o, key, 4096, fn)
}
