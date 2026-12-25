package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/pipeline"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/progress"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/s3io"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/source"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/ui"
)

const defaultRegion = "eu-central-1"

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "ERROR:", err)
		os.Exit(1)
	}
}

func run() error {
	year := flag.Int("year", 0, "year to process (>= 2022, required)")
	s3Bucket := flag.String("bucket", os.Getenv("S3_BUCKET"), "S3 bucket containing daily_agg/ and quotes_bid_ask/ (required, or set S3_BUCKET)")
	awsProfile := flag.String("aws-profile", "", "named AWS profile for the S3 client; empty uses the default credential chain")
	awsRegion := flag.String("region", defaultRegion, "AWS region of the S3 bucket")
	mode := flag.String("mode", "", "cli|headless (default: cli when stdout is a TTY)")
	download := flag.Bool("download", false, "download S3 sources to --cache-dir instead of streaming")
	outDir := flag.String("out", ".", "output directory")
	cacheDir := flag.String("cache-dir", "./cache", "download cache directory")
	stockDir := flag.String("stock-daily-dir", "../stock_daily", "local stock_daily directory")
	shards := flag.Int("shards", 64, "number of underlying-range shards")
	workers := flag.Int("workers", 2, "parallel shard joins in phase 2")
	debug := flag.Bool("debug", false, "print per-step timings")
	flag.Parse()

	if *year < 2022 {
		return fmt.Errorf("--year is required and must be >= 2022 (scope is post-2022), got %d", *year)
	}
	if *s3Bucket == "" {
		return fmt.Errorf("--bucket (or S3_BUCKET) is required")
	}
	if *mode == "" {
		if st, _ := os.Stdout.Stat(); st != nil && st.Mode()&os.ModeCharDevice != 0 {
			*mode = "cli"
		} else {
			*mode = "headless"
		}
	}
	if *mode != "cli" && *mode != "headless" {
		return fmt.Errorf("--mode must be cli or headless, got %q", *mode)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	client, err := s3io.NewClient(ctx, *awsProfile, *awsRegion)
	if err != nil {
		return err
	}
	cache := ""
	if *download {
		cache = *cacheDir
	}
	s3op := source.NewS3(client, *s3Bucket, cache)

	tmpDir, err := os.MkdirTemp("", fmt.Sprintf("consolidate-%d-*", *year))
	if err != nil {
		return err
	}
	tracker := progress.NewTracker(time.Now)
	opts := pipeline.Options{
		Year:      *year,
		AggOpener: s3op, AggKey: fmt.Sprintf("daily_agg/%d.parquet", *year),
		QuotesOpener: s3op, QuotesPrefix: "quotes_bid_ask/",
		StockOpener: source.NewLocalDir(*stockDir),
		OutPath:     filepath.Join(*outDir, fmt.Sprintf("%d.parquet", *year)),
		TmpDir:      tmpDir, Shards: *shards, Workers: *workers,
		Tracker: tracker,
	}

	done := make(chan pipeline.Result, 1)
	go func() {
		rep, err := pipeline.Run(ctx, opts)
		done <- pipeline.Result{Rep: rep, Err: err}
	}()

	var res pipeline.Result
	if *mode == "headless" {
		uiCtx, uiCancel := context.WithCancel(ctx)
		uiDone := make(chan struct{})
		go func() {
			ui.RunHeadless(uiCtx, os.Stdout, tracker, 5*time.Second)
			close(uiDone)
		}()
		res = <-done
		uiCancel()
		<-uiDone // final snapshot line flushed
	} else {
		res = ui.RunTUI(tracker, done)
	}
	if res.Err != nil {
		return res.Err
	}

	sum := map[string]any{
		"output":              opts.OutPath,
		"agg_rows":            res.Rep.Phase1.AggRows,
		"quote_rows":          res.Rep.Phase1.QuoteRows,
		"bad_ticker_rows":     res.Rep.Phase1.BadTickerRows,
		"bad_ticker_samples":  res.Rep.Phase1.BadSamples,
		"out_of_year_rows":    res.Rep.Phase1.OutOfYearRows,
		"rows_written":        res.Rep.Phase2.RowsWritten,
		"calendar_only_rows":  res.Rep.Phase2.CalendarOnlyRows,
		"missing_underlyings": len(res.Rep.Phase2.MissingUnderlyings),
		"missing_price_days":  res.Rep.Phase2.MissingPriceDays,
	}
	if *mode == "headless" {
		b, _ := json.Marshal(sum)
		fmt.Println(string(b))
	} else {
		fmt.Printf("\nDone: %s\n", opts.OutPath)
		for _, k := range []string{"agg_rows", "quote_rows", "rows_written",
			"calendar_only_rows", "bad_ticker_rows", "out_of_year_rows",
			"missing_underlyings", "missing_price_days"} {
			fmt.Printf("  %-22s %v\n", k, sum[k])
		}
	}
	if *debug {
		fmt.Println("\nStep timings:")
		for _, s := range tracker.Steps() {
			fmt.Printf("  %-14s %10.2fs\n", s.Name, s.Seconds)
		}
	}
	return nil
}
