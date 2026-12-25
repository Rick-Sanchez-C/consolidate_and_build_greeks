// Package model: this file adds the stage-2 shapes. GreeksRow mirrors the
// 27 columns of daily_greeks/{Y}_final.parquet;
// V2Row is the 37-column output of spec section 4.
package model

// GreeksRow is one row of the daily_greeks/{Y}_final.parquet input.
type GreeksRow struct {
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
	IV                      *float32 `parquet:"iv,optional,zstd"`
	Delta                   *float32 `parquet:"delta,optional,zstd"`
	Gamma                   *float32 `parquet:"gamma,optional,zstd"`
	Theta                   *float32 `parquet:"theta,optional,zstd"`
	Vega                    *float32 `parquet:"vega,optional,zstd"`
	RiskFreeRate            *float32 `parquet:"risk_free_rate,optional,zstd"`
	DividendYield           *float32 `parquet:"dividend_yield,optional,zstd"`
}

// V2Row is one row of daily_greeks_v2 (spec section 4). Column order here is
// the column order of the output file.
type V2Row struct {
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
	IV                      *float32 `parquet:"iv,optional,zstd"`
	Delta                   *float32 `parquet:"delta,optional,zstd"`
	Gamma                   *float32 `parquet:"gamma,optional,zstd"`
	Theta                   *float32 `parquet:"theta,optional,zstd"`
	Vega                    *float32 `parquet:"vega,optional,zstd"`
	RiskFreeRate            *float32 `parquet:"risk_free_rate,optional,zstd"`
	DividendYield           *float32 `parquet:"dividend_yield,optional,zstd"`
	SodBidFill              uint8    `parquet:"sod_bid_fill,zstd"`
	SodAskFill              uint8    `parquet:"sod_ask_fill,zstd"`
	Sod15BidFill            uint8    `parquet:"sod15_bid_fill,zstd"`
	Sod15AskFill            uint8    `parquet:"sod15_ask_fill,zstd"`
	EodBidFill              uint8    `parquet:"eod_bid_fill,zstd"`
	EodAskFill              uint8    `parquet:"eod_ask_fill,zstd"`
	GreeksStatus            uint8    `parquet:"greeks_status,zstd"`
	DTE                     int16    `parquet:"dte,zstd"`
	MoneynessBP             *int32   `parquet:"moneyness_bp,optional,zstd"`
	MoneyClass              *string  `parquet:"money_class,optional,zstd"`
}
