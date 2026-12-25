package model

import (
	"bytes"
	"io"
	"testing"

	"github.com/parquet-go/parquet-go"
)

func f32(v float32) *float32 { return &v }

// Proves the 37-column output schema round-trips through parquet-go, including
// the uint8 provenance bytes and the nullable derived columns.
func TestV2RowRoundTrip(t *testing.T) {
	rows := []V2Row{
		{
			Ticker: "O:A250117C00055000", Underlying: str("A"), OptionType: str("C"),
			Date: 20090, Volume: i64(10), Open: f64(1), High: f64(2), Low: f64(0.5),
			Close: f64(1.5), Transactions: i64(3),
			SodBid: f64(1.0), SodAsk: f64(1.1), Sod15Bid: f64(1.05), Sod15Ask: f64(1.15),
			EodBid: f64(0.9), EodAsk: f64(1.0),
			UnderlyingClose: f64(133.43), UnderlyingAdjustedClose: f64(133.0),
			Strike: f64(55), ExpiryDate: i32(20105),
			IV: f32(1.5695), Delta: f32(0.9982), Gamma: f32(0.000113),
			Theta: f32(-0.0101), Vega: f32(0.00169),
			RiskFreeRate: f32(0.044), DividendYield: f32(0.00893),
			SodBidFill: 0, SodAskFill: 10, Sod15BidFill: 1, Sod15AskFill: 2,
			EodBidFill: 3, EodAskFill: 4,
			GreeksStatus: 0, DTE: 16, MoneynessBP: i32(8861), MoneyClass: str("ITM"),
		},
		{Ticker: "O:ZZZ260220P00033000", Date: 20090, GreeksStatus: 5, DTE: 0,
			SodBidFill: 4, SodAskFill: 4, Sod15BidFill: 4, Sod15AskFill: 4,
			EodBidFill: 4, EodAskFill: 4},
	}
	var buf bytes.Buffer
	w := parquet.NewGenericWriter[V2Row](&buf)
	if _, err := w.Write(rows); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	r := parquet.NewGenericReader[V2Row](bytes.NewReader(buf.Bytes()))
	defer r.Close()
	got := make([]V2Row, 4)
	n, err := r.Read(got)
	if err != nil && err != io.EOF {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("read %d rows, want 2", n)
	}
	if got[0].SodAskFill != 10 || got[0].EodAskFill != 4 {
		t.Errorf("provenance bytes not preserved: %+v", got[0])
	}
	if got[0].MoneynessBP == nil || *got[0].MoneynessBP != 8861 {
		t.Errorf("moneyness_bp not preserved: %+v", got[0].MoneynessBP)
	}
	if got[1].MoneynessBP != nil {
		t.Errorf("null moneyness_bp came back non-nil")
	}
	if got[1].GreeksStatus != 5 || got[1].DTE != 0 {
		t.Errorf("second row: status %d dte %d", got[1].GreeksStatus, got[1].DTE)
	}
}

// GreeksRow must read the real 27-column file shape; extra columns in the file
// are skipped by parquet-go's schema conversion, missing ones are an error we
// want to see in CI, so the test writes exactly GreeksRow and reads it back.
func TestGreeksRowRoundTrip(t *testing.T) {
	rows := []GreeksRow{{
		Ticker: "O:A250117C00055000", Date: 20090, Strike: f64(55),
		ExpiryDate: i32(20105), OptionType: str("C"), Underlying: str("A"),
		EodBid: f64(76.4), EodAsk: f64(80.6), UnderlyingClose: f64(133.43),
		IV: f32(1.5695), RiskFreeRate: f32(0.044), DividendYield: f32(0.00893),
	}}
	var buf bytes.Buffer
	w := parquet.NewGenericWriter[GreeksRow](&buf)
	if _, err := w.Write(rows); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	r := parquet.NewGenericReader[GreeksRow](bytes.NewReader(buf.Bytes()))
	defer r.Close()
	got := make([]GreeksRow, 2)
	if _, err := r.Read(got); err != nil && err != io.EOF {
		t.Fatal(err)
	}
	if got[0].EodBid == nil || *got[0].EodBid != 76.4 {
		t.Fatalf("eod_bid not preserved: %+v", got[0].EodBid)
	}
	if got[0].IV == nil || *got[0].IV != 1.5695 {
		t.Fatalf("iv not preserved: %+v", got[0].IV)
	}
}
