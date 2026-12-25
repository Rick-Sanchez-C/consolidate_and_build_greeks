package phase1

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/parquet-go/parquet-go"

	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/dates"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/model"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/source"
)

// test uses the same full-schema source row as internal/source tests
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
	f.Close()
}

func readAll[T any](t *testing.T, path string) []T {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	st, _ := f.Stat()
	pf, err := parquet.OpenFile(f, st.Size())
	if err != nil {
		t.Fatal(err)
	}
	if pf.NumRows() == 0 {
		return nil
	}
	r := parquet.NewGenericReader[T](pf)
	defer r.Close()
	out := make([]T, pf.NumRows())
	if _, err := r.Read(out); err != nil && err != io.EOF {
		t.Fatal(err)
	}
	return out
}

func d(t *testing.T, s string) int32 {
	v, err := dates.ParseISO(s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestRunShardsAndCalendar(t *testing.T) {
	srcDir, tmpDir := t.TempDir(), t.TempDir()
	writeParquet(t, filepath.Join(srcDir, "2023.parquet"), []aggSrcRow{
		{Date: d(t, "2023-01-03"), Ticker: "O:AAPL230120C00150000", Volume: 1},
		{Date: d(t, "2023-01-04"), Ticker: "O:ZM230120P00070000", Volume: 2},
		{Date: d(t, "2023-01-03"), Ticker: "GARBAGE", Volume: 3},
		{Date: d(t, "2022-12-30"), Ticker: "O:AAPL230120C00150000", Volume: 4}, // out of year
	})
	bid := 2.5
	writeParquet(t, filepath.Join(srcDir, "q/date=2023-01-05/part.parquet"), []model.QuoteSrcRow{
		{Ticker: "O:AAPL230120C00150000", Date: "2023-01-05", SodBid: &bid},
	})
	o := source.NewLocalDir(srcDir)
	res, err := Run(Config{
		AggOpener: o, AggKey: "2023.parquet",
		QuotesOpener: o, QuotesKeys: []string{"q/date=2023-01-05/part.parquet"},
		Year: 2023, NumShards: 2, SampleEvery: 1, TmpDir: tmpDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.AggRows != 3 || res.QuoteRows != 1 || res.BadTickerRows != 1 || res.OutOfYearRows != 1 {
		t.Fatalf("%+v", res)
	}
	// trading days = union of observed in-year dates
	for _, day := range []string{"2023-01-03", "2023-01-04", "2023-01-05"} {
		if _, ok := res.TradingDays[d(t, day)]; !ok {
			t.Fatalf("missing trading day %s", day)
		}
	}
	if len(res.TradingDays) != 3 {
		t.Fatalf("trading days = %v", res.TradingDays)
	}
	// AAPL and ZM must land in different shards (2 shards, alphabetical)
	agg0 := readAll[model.AggRow](t, filepath.Join(tmpDir, "shard_0000_agg.parquet"))
	agg1 := readAll[model.AggRow](t, filepath.Join(tmpDir, "shard_0001_agg.parquet"))
	if len(agg0) != 1 || agg0[0].Ticker != "O:AAPL230120C00150000" {
		t.Fatalf("shard0 = %+v", agg0)
	}
	if len(agg1) != 1 || agg1[0].Ticker != "O:ZM230120P00070000" {
		t.Fatalf("shard1 = %+v", agg1)
	}
	// bad shard = index NumShards
	bad := readAll[model.AggRow](t, filepath.Join(tmpDir, "shard_0002_agg.parquet"))
	if len(bad) != 1 || bad[0].Ticker != "GARBAGE" {
		t.Fatalf("bad shard = %+v", bad)
	}
	// quotes spill got the converted int32 date
	q0 := readAll[model.QuoteSpillRow](t, filepath.Join(tmpDir, "shard_0000_quotes.parquet"))
	if len(q0) != 1 || q0[0].Date != d(t, "2023-01-05") || *q0[0].SodBid != 2.5 {
		t.Fatalf("quotes shard0 = %+v", q0)
	}
	if len(res.BadSamples) != 1 || res.BadSamples[0] != "GARBAGE" {
		t.Fatalf("bad samples = %v", res.BadSamples)
	}
}
