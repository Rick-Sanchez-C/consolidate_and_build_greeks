package carry

import (
	"path/filepath"
	"testing"

	"github.com/parquet-go/parquet-go"
	"os"

	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/model"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/source"
)

func f(v float64) *float64 { return &v }
func i32(v int32) *int32   { return &v }

func writeInput(t *testing.T, path string, rows []model.GreeksRow) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	w := parquet.NewGenericWriter[model.GreeksRow](f)
	if _, err := w.Write(rows); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()
}

func TestBuildKeepsLastValidAndDropsExpired(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "2024_final.parquet")
	// alive expires after the year end, dead expires inside it.
	writeInput(t, in, []model.GreeksRow{
		{Ticker: "O:AAA250117C00100000", Date: 20000, EodBid: f(1.0), EodAsk: f(1.1), ExpiryDate: i32(20500)},
		{Ticker: "O:AAA250117C00100000", Date: 20001, EodBid: f(0), EodAsk: f(1.3), ExpiryDate: i32(20500)},
		{Ticker: "O:BBB241220P00050000", Date: 20001, EodBid: f(2.0), EodAsk: f(2.2), ExpiryDate: i32(20050)},
	})
	got, rows, err := Build(source.NewLocalDir(dir), "2024_final.parquet", 20100)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("carry has %d contracts, want 1 (the expired one must be dropped)", len(got))
	}
	c, ok := got["O:AAA250117C00100000"]
	if !ok {
		t.Fatal("alive contract missing from carry")
	}
	// The last day's bid was a zero sentinel, so the last valid bid is day 1's.
	if c.Bid == nil || *c.Bid != 1.0 {
		t.Errorf("carry bid %v want 1.0", c.Bid)
	}
	if c.Ask == nil || *c.Ask != 1.3 {
		t.Errorf("carry ask %v want 1.3", c.Ask)
	}
	if len(rows) != 1 {
		t.Errorf("rows to write: %d want 1", len(rows))
	}
}

func TestWriteThenLoadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	rows := []Row{{Ticker: "O:AAA250117C00100000", EodBid: f(1.0), EodAsk: f(1.3), Date: 20001}}
	path := filepath.Join(dir, "2024.parquet")
	if err := Write(path, rows); err != nil {
		t.Fatal(err)
	}
	got, err := Load(source.NewLocalDir(dir), "2024.parquet")
	if err != nil {
		t.Fatal(err)
	}
	c, ok := got["O:AAA250117C00100000"]
	if !ok {
		t.Fatal("contract missing after round trip")
	}
	if c.Bid == nil || *c.Bid != 1.0 || c.Ask == nil || *c.Ask != 1.3 {
		t.Errorf("got %v %v want 1.0 1.3", c.Bid, c.Ask)
	}
}

func TestLoadMissingFileIsEmptyNotAnError(t *testing.T) {
	got, err := Load(source.NewLocalDir(t.TempDir()), "2021.parquet")
	if err != nil {
		t.Fatalf("2022 has no previous year and must not fail: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("got %d entries want 0", len(got))
	}
}

// Spec section 2.5 says the carry equals the fill's state at the end of the
// previous year. The cascade of section 2.3 is one sequence per contract,
// sod -> sod15 -> eod -> next day's sod, so that end-of-year state is the
// last valid value anywhere in the sequence, not only in the EOD pair. A
// contract whose final EOD is absent but whose final SOD15 is not must carry
// the SOD15 value; reading the EOD columns alone would hand the new year a
// staler number than the fill inside the year would have.
func TestBuildCarriesLastValidAcrossAllSixSlots(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "2024_final.parquet")
	writeInput(t, in, []model.GreeksRow{
		{Ticker: "O:AAA250117C00100000", Date: 20000,
			SodBid: f(1.0), SodAsk: f(1.1),
			Sod15Bid: f(1.2), Sod15Ask: f(1.3),
			EodBid: f(1.4), EodAsk: f(1.5), ExpiryDate: i32(20500)},
		// The last day of the year prints through SOD15 and then stops: the
		// EOD pair is a zero sentinel and a null respectively.
		{Ticker: "O:AAA250117C00100000", Date: 20001,
			SodBid: f(2.0), SodAsk: f(2.1),
			Sod15Bid: f(2.2), Sod15Ask: f(2.3),
			EodBid: f(0), EodAsk: nil, ExpiryDate: i32(20500)},
	})
	got, rows, err := Build(source.NewLocalDir(dir), "2024_final.parquet", 20100)
	if err != nil {
		t.Fatal(err)
	}
	c, ok := got["O:AAA250117C00100000"]
	if !ok {
		t.Fatal("alive contract missing from carry")
	}
	if c.Bid == nil || *c.Bid != 2.2 {
		t.Errorf("carry bid %v want 2.2 (the last valid value, which is SOD15)", c.Bid)
	}
	if c.Ask == nil || *c.Ask != 2.3 {
		t.Errorf("carry ask %v want 2.3 (the last valid value, which is SOD15)", c.Ask)
	}
	if len(rows) != 1 || rows[0].Date != 20001 {
		t.Errorf("persisted rows %+v want one dated 20001", rows)
	}
}
