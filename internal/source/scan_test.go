package source

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/parquet-go/parquet-go"

	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/dates"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/model"
)

// aggSrcRow mirrors the REAL daily_agg schema including window_start, so the
// tests prove read-time projection drops columns our structs omit.
type aggSrcRow struct {
	Date         int32   `parquet:"date,date"`
	Ticker       string  `parquet:"ticker"`
	Volume       int64   `parquet:"volume"`
	Open         float64 `parquet:"open"`
	Close        float64 `parquet:"close"`
	High         float64 `parquet:"high"`
	Low          float64 `parquet:"low"`
	WindowStart  int64   `parquet:"window_start"`
	Transactions int64   `parquet:"transactions"`
}

func writeParquet[T any](t *testing.T, path string, rows []T) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	w := parquet.NewGenericWriter[T](f)
	if _, err := w.Write(rows); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func d(s string) int32 {
	v, err := dates.ParseISO(s)
	if err != nil {
		panic(err)
	}
	return v
}

func TestScanAggProjectsColumns(t *testing.T) {
	dir := t.TempDir()
	writeParquet(t, filepath.Join(dir, "2023.parquet"), []aggSrcRow{
		{Date: d("2023-01-03"), Ticker: "O:SPY230120C00400000", Volume: 5,
			Open: 1, Close: 2, High: 3, Low: 0.5, WindowStart: 42, Transactions: 7},
		{Date: d("2023-01-04"), Ticker: "O:SPY230120C00400000", Volume: 6,
			Open: 2, Close: 3, High: 4, Low: 1.5, WindowStart: 43, Transactions: 8},
	})
	o := NewLocalDir(dir)
	var got []model.AggRow
	n, err := ScanAgg(o, "2023.parquet", 1, func(rows []model.AggRow) error {
		got = append(got, rows...)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 || len(got) != 2 {
		t.Fatalf("n=%d len=%d", n, len(got))
	}
	if got[0].Ticker != "O:SPY230120C00400000" || got[0].Volume != 5 || got[1].Transactions != 8 {
		t.Fatalf("%+v", got)
	}
}

func TestScanQuotes(t *testing.T) {
	dir := t.TempDir()
	bid := 1.25
	writeParquet(t, filepath.Join(dir, "date=2023-01-03/part.parquet"), []model.QuoteSrcRow{
		{Ticker: "O:SPY230120C00400000", Date: "2023-01-03", SodBid: &bid},
	})
	o := NewLocalDir(dir)
	var got []model.QuoteSrcRow
	if _, err := ScanQuotes(o, "date=2023-01-03/part.parquet", 8, func(rows []model.QuoteSrcRow) error {
		got = append(got, rows...)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || *got[0].SodBid != 1.25 || got[0].EodAsk != nil {
		t.Fatalf("%+v", got)
	}
}

func TestSampleAggUnderlyings(t *testing.T) {
	dir := t.TempDir()
	var rows []aggSrcRow
	for i := 0; i < 10; i++ {
		u := "AAA"
		if i >= 5 {
			u = "ZZZ"
		}
		rows = append(rows, aggSrcRow{Date: d("2023-01-03"), Ticker: "O:" + u + "230120C00400000"})
	}
	rows = append(rows, aggSrcRow{Date: d("2023-01-03"), Ticker: "GARBAGE"})
	writeParquet(t, filepath.Join(dir, "2023.parquet"), rows)
	samples, total, err := SampleAggUnderlyings(NewLocalDir(dir), "2023.parquet", 2)
	if err != nil {
		t.Fatal(err)
	}
	if total != 11 {
		t.Fatalf("total = %d", total)
	}
	if len(samples) < 4 { // every 2nd of 11 rows, minus the skipped garbage row
		t.Fatalf("samples = %v", samples)
	}
	for _, s := range samples {
		if s != "AAA" && s != "ZZZ" {
			t.Fatalf("bad sample %q", s)
		}
	}
}

func TestLoadStock(t *testing.T) {
	dir := t.TempDir()
	writeParquet(t, filepath.Join(dir, "SPY_full_daily.parquet"), []model.StockRow{
		{Date: time.Date(2023, 1, 3, 0, 0, 0, 0, time.UTC), Close: 380.5, AdjustedClose: 379.1},
	})
	o := NewLocalDir(dir)
	m, err := LoadStock(o, "SPY_full_daily.parquet")
	if err != nil {
		t.Fatal(err)
	}
	p, ok := m[d("2023-01-03")]
	if !ok || p.Close != 380.5 || p.AdjustedClose != 379.1 {
		t.Fatalf("%+v", m)
	}
	// missing file is (nil, nil): counted by the caller, not an error
	m2, err := LoadStock(o, "NOPE_full_daily.parquet")
	if err != nil || m2 != nil {
		t.Fatalf("m2=%v err=%v", m2, err)
	}
}

func TestLocalDirList(t *testing.T) {
	dir := t.TempDir()
	writeParquet(t, filepath.Join(dir, "q/date=2023-01-04/part.parquet"),
		[]model.QuoteSrcRow{{Ticker: "X", Date: "2023-01-04"}})
	writeParquet(t, filepath.Join(dir, "q/date=2023-01-03/part.parquet"),
		[]model.QuoteSrcRow{{Ticker: "X", Date: "2023-01-03"}})
	keys, err := NewLocalDir(dir).List(context.Background(), "q/")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"q/date=2023-01-03/part.parquet", "q/date=2023-01-04/part.parquet"}
	if len(keys) != 2 || keys[0] != want[0] || keys[1] != want[1] {
		t.Fatalf("keys = %v", keys)
	}
}
