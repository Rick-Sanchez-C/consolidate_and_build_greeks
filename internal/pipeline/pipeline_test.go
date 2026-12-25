package pipeline

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/parquet-go/parquet-go"

	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/dates"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/model"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/progress"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/source"
)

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
	if len(rows) > 0 {
		if _, err := w.Write(rows); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()
}

func d(t *testing.T, s string) int32 {
	v, err := dates.ParseISO(s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestPipelineEndToEnd(t *testing.T) {
	src, stock, outDir, tmp := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	day3, day4, day5 := d(t, "2023-01-03"), d(t, "2023-01-04"), d(t, "2023-01-05")
	aapl := "O:AAPL230106C00150000"
	spy := "O:SPY230120P00380000"
	bid := 1.5

	writeParquet(t, filepath.Join(src, "daily_agg/2023.parquet"), []aggSrcRow{
		{Date: day3, Ticker: aapl, Volume: 10, Open: 1, Close: 2, High: 2, Low: 1, Transactions: 3},
		{Date: day5, Ticker: spy, Volume: 20, Open: 4, Close: 5, High: 5, Low: 4, Transactions: 6},
		{Date: day3, Ticker: "GARBAGE", Volume: 1},
	})
	writeParquet(t, filepath.Join(src, "quotes_bid_ask/date=2023-01-04/part.parquet"),
		[]model.QuoteSrcRow{{Ticker: aapl, Date: "2023-01-04", SodBid: &bid}})
	writeParquet(t, filepath.Join(src, "quotes_bid_ask/date=2023-01-05/part.parquet"),
		[]model.QuoteSrcRow{{Ticker: spy, Date: "2023-01-05", EodAsk: &bid}})
	writeParquet(t, filepath.Join(stock, "AAPL_full_daily.parquet"), []model.StockRow{
		{Date: time.Date(2023, 1, 3, 0, 0, 0, 0, time.UTC), Close: 130, AdjustedClose: 129},
		{Date: time.Date(2023, 1, 4, 0, 0, 0, 0, time.UTC), Close: 131, AdjustedClose: 130},
		{Date: time.Date(2023, 1, 5, 0, 0, 0, 0, time.UTC), Close: 132, AdjustedClose: 131},
	}) // SPY stock file intentionally missing

	o := source.NewLocalDir(src)
	outPath := filepath.Join(outDir, "2023.parquet")
	rep, err := Run(context.Background(), Options{
		Year:      2023,
		AggOpener: o, AggKey: "daily_agg/2023.parquet",
		QuotesOpener: o, QuotesPrefix: "quotes_bid_ask/",
		StockOpener: source.NewLocalDir(stock),
		OutPath:     outPath, TmpDir: tmp, Shards: 4, Workers: 2,
		Tracker: progress.NewTracker(time.Now),
	})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Phase1.AggRows != 3 || rep.Phase1.QuoteRows != 2 || rep.Phase1.BadTickerRows != 1 {
		t.Fatalf("phase1: %+v", rep.Phase1)
	}
	if len(rep.Phase2.MissingUnderlyings) != 1 || rep.Phase2.MissingUnderlyings[0] != "SPY" {
		t.Fatalf("missing underlyings: %v", rep.Phase2.MissingUnderlyings)
	}

	// Read back the output and check the full expectation:
	// AAPL: day3 (agg), day4 (quotes), day5 (calendar-only; expiry 01-06 > day5)
	// SPY:  day5 (agg+quotes; first seen day5)
	// GARBAGE: day3 (observed only)
	f, err := os.Open(outPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	st, _ := f.Stat()
	pf, err := parquet.OpenFile(f, st.Size())
	if err != nil {
		t.Fatal(err)
	}
	if pf.NumRows() != 5 {
		t.Fatalf("NumRows = %d", pf.NumRows())
	}
	r := parquet.NewGenericReader[model.OutputRow](pf)
	defer r.Close()
	rows := make([]model.OutputRow, 8)
	n, err := r.Read(rows)
	if err != nil && err != io.EOF {
		t.Fatal(err)
	}
	rows = rows[:n]

	wantOrder := []struct {
		ticker string
		date   int32
	}{
		{aapl, day3}, {aapl, day4}, {aapl, day5}, {spy, day5}, {"GARBAGE", day3},
	}
	for i, w := range wantOrder {
		if rows[i].Ticker != w.ticker || rows[i].Date != w.date {
			t.Fatalf("row %d = (%s,%s), want (%s,%s)", i,
				rows[i].Ticker, dates.ToISO(rows[i].Date), w.ticker, dates.ToISO(w.date))
		}
	}
	// spot checks across the join matrix
	if *rows[0].Volume != 10 || *rows[0].UnderlyingClose != 130 || rows[0].SodBid != nil {
		t.Fatalf("row0: %+v", rows[0])
	}
	if rows[1].Volume != nil || *rows[1].SodBid != 1.5 || *rows[1].UnderlyingClose != 131 {
		t.Fatalf("row1: %+v", rows[1])
	}
	if rows[2].Volume != nil || rows[2].SodBid != nil || *rows[2].UnderlyingClose != 132 {
		t.Fatalf("row2 (calendar-only): %+v", rows[2])
	}
	if *rows[3].Volume != 20 || *rows[3].EodAsk != 1.5 || rows[3].UnderlyingClose != nil {
		t.Fatalf("row3 (SPY, missing stock): %+v", rows[3])
	}
	if rows[4].Underlying != nil || rows[4].Strike != nil || *rows[4].Volume != 1 {
		t.Fatalf("row4 (garbage): %+v", rows[4])
	}
	// tmp dir cleaned up on success
	if _, err := os.Stat(tmp); !os.IsNotExist(err) {
		t.Fatalf("tmp dir %s should be removed", tmp)
	}
	// zstd actually applied to the output
	meta := pf.Metadata()
	if got := meta.RowGroups[0].Columns[0].MetaData.Codec.String(); got != "ZSTD" {
		t.Fatalf("codec = %s, want ZSTD", got)
	}
}
