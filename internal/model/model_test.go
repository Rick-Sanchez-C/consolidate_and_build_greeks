package model

import (
	"bytes"
	"io"
	"testing"

	"github.com/parquet-go/parquet-go"
)

func f64(v float64) *float64 { return &v }
func i64(v int64) *int64     { return &v }
func str(v string) *string   { return &v }
func i32(v int32) *int32     { return &v }

// Writes OutputRows and reads them back, proving tags (optional, date, zstd)
// produce a schema parquet-go can round-trip.
func TestOutputRowRoundTrip(t *testing.T) {
	rows := []OutputRow{
		{
			Ticker: "O:A220318C00125000", Underlying: str("A"), OptionType: str("C"),
			Date: 19000, Volume: i64(10), Open: f64(1), High: f64(2), Low: f64(0.5),
			Close: f64(1.5), Transactions: i64(3), SodBid: f64(1.0), SodAsk: f64(1.1),
			Sod15Bid: f64(1.05), Sod15Ask: f64(1.15), EodBid: f64(0.9), EodAsk: f64(1.0),
			UnderlyingClose: f64(130.5), UnderlyingAdjustedClose: f64(129.9),
			Strike: f64(125), ExpiryDate: i32(19069),
		},
		{Ticker: "BADTICKER", Date: 19000}, // everything else null
	}
	var buf bytes.Buffer
	w := parquet.NewGenericWriter[OutputRow](&buf)
	if _, err := w.Write(rows); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	r := parquet.NewGenericReader[OutputRow](bytes.NewReader(buf.Bytes()))
	defer r.Close()
	got := make([]OutputRow, 4)
	n, err := r.Read(got)
	if err != nil && err != io.EOF {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("n = %d", n)
	}
	if got[0].Ticker != rows[0].Ticker || *got[0].Strike != 125 || *got[0].ExpiryDate != 19069 {
		t.Fatalf("row0 mismatch: %+v", got[0])
	}
	if got[1].Volume != nil || got[1].Underlying != nil {
		t.Fatalf("row1 should be null: %+v", got[1])
	}
}

// Proves the DATE logical type is emitted for date columns.
func TestOutputSchemaDateLogicalType(t *testing.T) {
	s := parquet.SchemaOf(OutputRow{})
	col, ok := s.Lookup("date")
	if !ok {
		t.Fatal("no date column")
	}
	lt := col.Node.Type().LogicalType()
	if lt == nil || lt.Date == nil {
		t.Fatalf("date column logical type = %v, want DATE", lt)
	}
}
