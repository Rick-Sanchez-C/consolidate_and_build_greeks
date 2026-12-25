package phase2

import (
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/parquet-go/parquet-go"

	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/calendar"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/dates"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/model"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/source"
)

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

func f64(v float64) *float64 { return &v }

func TestRunJoins(t *testing.T) {
	tmp, stockDir := t.TempDir(), t.TempDir()
	day3, day4, day5 := d(t, "2023-01-03"), d(t, "2023-01-04"), d(t, "2023-01-05")
	tk := "O:AAPL230106C00150000" // expiry 2023-01-06, after last trading day

	// shard 0: AAPL seen on day3 (agg) and day5 (quotes); day4 = calendar-only
	writeParquet(t, filepath.Join(tmp, "shard_0000_agg.parquet"), []model.AggRow{
		{Ticker: tk, Date: day3, Volume: 7, Open: 1, Close: 2, High: 3, Low: 0.5, Transactions: 4},
	})
	writeParquet(t, filepath.Join(tmp, "shard_0000_quotes.parquet"), []model.QuoteSpillRow{
		{Ticker: tk, Date: day5, SodBid: f64(1.5), EodAsk: f64(1.9)},
	})
	// bad shard (index 1): one garbage ticker, quotes only
	writeParquet(t, filepath.Join(tmp, "shard_0001_agg.parquet"), []model.AggRow{})
	writeParquet(t, filepath.Join(tmp, "shard_0001_quotes.parquet"), []model.QuoteSpillRow{
		{Ticker: "GARBAGE", Date: day4, SodBid: f64(9)},
	})
	// stock_daily has AAPL for day3+day4 only (day5 missing -> MissingPriceDays)
	writeParquet(t, filepath.Join(stockDir, "AAPL_full_daily.parquet"), []model.StockRow{
		{Date: time.Date(2023, 1, 3, 0, 0, 0, 0, time.UTC), Close: 130, AdjustedClose: 129},
		{Date: time.Date(2023, 1, 4, 0, 0, 0, 0, time.UTC), Close: 131, AdjustedClose: 130},
	})

	cal := calendar.New(map[int32]struct{}{day3: {}, day4: {}, day5: {}})
	out := filepath.Join(t.TempDir(), "2023.parquet")
	sum, err := Run(Config{
		TmpDir: tmp, NumShards: 1, StockOpener: source.NewLocalDir(stockDir),
		Cal: cal, OutPath: out, Workers: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	// AAPL: day3, day4 (calendar-only), day5. GARBAGE: day4. Total 4.
	if sum.RowsWritten != 4 || sum.CalendarOnlyRows != 1 {
		t.Fatalf("%+v", sum)
	}
	if sum.MissingPriceDays != 1 || len(sum.MissingUnderlyings) != 0 {
		t.Fatalf("%+v", sum)
	}

	f, err := os.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	st, _ := f.Stat()
	pf, err := parquet.OpenFile(f, st.Size())
	if err != nil {
		t.Fatal(err)
	}
	r := parquet.NewGenericReader[model.OutputRow](pf)
	defer r.Close()
	rows := make([]model.OutputRow, 8)
	n, err := r.Read(rows)
	if err != nil && err != io.EOF {
		t.Fatal(err)
	}
	rows = rows[:n]
	if n != 4 {
		t.Fatalf("n = %d", n)
	}
	// order: valid shard sorted by (ticker,date), then bad shard
	if rows[0].Ticker != tk || rows[0].Date != day3 ||
		rows[1].Date != day4 || rows[2].Date != day5 || rows[3].Ticker != "GARBAGE" {
		t.Fatalf("order: %+v", rows)
	}
	// row0: agg + underlying joined, quotes null
	r0 := rows[0]
	if *r0.Volume != 7 || *r0.UnderlyingClose != 130 || *r0.UnderlyingAdjustedClose != 129 ||
		r0.SodBid != nil || *r0.Strike != 150 || *r0.Underlying != "AAPL" || *r0.OptionType != "C" ||
		*r0.ExpiryDate != d(t, "2023-01-06") {
		t.Fatalf("row0: %+v", r0)
	}
	// row1: calendar-only — no agg, no quotes, but underlying price present
	r1 := rows[1]
	if r1.Volume != nil || r1.SodBid != nil || *r1.UnderlyingClose != 131 {
		t.Fatalf("row1: %+v", r1)
	}
	// row2: quotes only; day5 price missing
	r2 := rows[2]
	if *r2.SodBid != 1.5 || *r2.EodAsk != 1.9 || r2.Volume != nil || r2.UnderlyingClose != nil {
		t.Fatalf("row2: %+v", r2)
	}
	// row3: bad ticker — everything parse-derived is null, quotes kept
	r3 := rows[3]
	if r3.Underlying != nil || r3.Strike != nil || r3.ExpiryDate != nil || *r3.SodBid != 9 {
		t.Fatalf("row3: %+v", r3)
	}
}
