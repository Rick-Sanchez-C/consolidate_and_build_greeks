// Package model defines every parquet row shape the pipeline reads or
// writes. Source structs mirror the verified schemas in docs/consolidation-design.md; extra
// source columns (e.g. daily_agg's window_start) are omitted and skipped by
// parquet-go's read-time schema conversion.
package model

import "time"

// AggRow is a daily_agg source row and also the phase-1 spill shape.
type AggRow struct {
	Ticker       string  `parquet:"ticker,zstd"`
	Date         int32   `parquet:"date,date,zstd"`
	Volume       int64   `parquet:"volume,zstd"`
	Open         float64 `parquet:"open,zstd"`
	Close        float64 `parquet:"close,zstd"`
	High         float64 `parquet:"high,zstd"`
	Low          float64 `parquet:"low,zstd"`
	Transactions int64   `parquet:"transactions,zstd"`
}

// QuoteSrcRow is a quotes_bid_ask source row (date is a YYYY-MM-DD string).
type QuoteSrcRow struct {
	Ticker   string   `parquet:"ticker"`
	Date     string   `parquet:"date"`
	SodBid   *float64 `parquet:"sod_bid,optional"`
	SodAsk   *float64 `parquet:"sod_ask,optional"`
	Sod15Bid *float64 `parquet:"sod15_bid,optional"`
	Sod15Ask *float64 `parquet:"sod15_ask,optional"`
	EodBid   *float64 `parquet:"eod_bid,optional"`
	EodAsk   *float64 `parquet:"eod_ask,optional"`
}

// QuoteSpillRow is the phase-1 spill shape for quotes: date already int32.
type QuoteSpillRow struct {
	Ticker   string   `parquet:"ticker,zstd"`
	Date     int32    `parquet:"date,date,zstd"`
	SodBid   *float64 `parquet:"sod_bid,optional,zstd"`
	SodAsk   *float64 `parquet:"sod_ask,optional,zstd"`
	Sod15Bid *float64 `parquet:"sod15_bid,optional,zstd"`
	Sod15Ask *float64 `parquet:"sod15_ask,optional,zstd"`
	EodBid   *float64 `parquet:"eod_bid,optional,zstd"`
	EodAsk   *float64 `parquet:"eod_ask,optional,zstd"`
}

// StockRow is a stock_daily source row (date is timestamp[ns]).
type StockRow struct {
	Date          time.Time `parquet:"date,timestamp"`
	Close         float64   `parquet:"close"`
	AdjustedClose float64   `parquet:"adjusted_close"`
}

// StockPrice is the in-memory value of the underlying-price lookup.
type StockPrice struct {
	Close         float64
	AdjustedClose float64
}

// OutputRow is one row of the yearly output parquet — spec §2, 20 columns.
type OutputRow struct {
	Ticker                  string   `parquet:"ticker,zstd"`
	Underlying              *string  `parquet:"underlying,optional,zstd"`
	OptionType              *string  `parquet:"option_type,optional,zstd"`
	Date                    int32    `parquet:"date,date,zstd"`
	Volume                  *int64   `parquet:"volume,optional,zstd"`
	Open                    *float64 `parquet:"open,optional,zstd"`
	High                    *float64 `parquet:"high,optional,zstd"`
	Low                     *float64 `parquet:"low,optional,zstd"`
	Close                   *float64 `parquet:"close,optional,zstd"`
	Transactions            *int64   `parquet:"transactions,optional,zstd"`
	SodBid                  *float64 `parquet:"sod_bid,optional,zstd"`
	SodAsk                  *float64 `parquet:"sod_ask,optional,zstd"`
	Sod15Bid                *float64 `parquet:"sod15_bid,optional,zstd"`
	Sod15Ask                *float64 `parquet:"sod15_ask,optional,zstd"`
	EodBid                  *float64 `parquet:"eod_bid,optional,zstd"`
	EodAsk                  *float64 `parquet:"eod_ask,optional,zstd"`
	UnderlyingClose         *float64 `parquet:"underlying_close,optional,zstd"`
	UnderlyingAdjustedClose *float64 `parquet:"underlying_adjusted_close,optional,zstd"`
	Strike                  *float64 `parquet:"strike,optional,zstd"`
	ExpiryDate              *int32   `parquet:"expiry_date,optional,date,zstd"`
}
