// Package pipeline wires phase1 + phase2 together and owns step timing.
package pipeline

import (
	"context"
	"fmt"
	"os"
	"regexp"

	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/calendar"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/phase1"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/phase2"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/progress"
	"github.com/Rick-Sanchez-C/consolidate_and_build_greeks/internal/source"
)

type Options struct {
	Year         int
	AggOpener    source.Opener
	AggKey       string
	QuotesOpener source.Opener
	QuotesPrefix string // e.g. "quotes_bid_ask/" (S3) or "" (local root)
	StockOpener  source.Opener
	OutPath      string
	TmpDir       string
	Shards       int
	Workers      int
	Tracker      *progress.Tracker // never nil
}

type Report struct {
	Phase1 *phase1.Result
	Phase2 *phase2.Summary
}

// Result is what the UIs receive when the pipeline finishes.
type Result struct {
	Rep *Report
	Err error
}

var quoteKeyRe = regexp.MustCompile(`date=(\d{4})-\d{2}-\d{2}/part\.parquet$`)

func Run(ctx context.Context, o Options) (*Report, error) {
	stop := o.Tracker.StartStep("list-quotes")
	all, err := o.QuotesOpener.List(ctx, o.QuotesPrefix)
	stop()
	if err != nil {
		return nil, err
	}
	var quoteKeys []string
	for _, k := range all {
		m := quoteKeyRe.FindStringSubmatch(k)
		if m != nil && m[1] == fmt.Sprint(o.Year) {
			quoteKeys = append(quoteKeys, k)
		}
	}
	if len(quoteKeys) == 0 && o.Year > 2022 {
		return nil, fmt.Errorf("no quotes_bid_ask files found for year %d under %q", o.Year, o.QuotesPrefix)
	}

	o.Tracker.SetPhase("phase1")
	o.Tracker.ResetRows()
	o.Tracker.SetTotalRows(int64(1_500_000) * int64(len(quoteKeys)+1))
	stop = o.Tracker.StartStep("phase1")
	p1, err := phase1.Run(phase1.Config{
		AggOpener: o.AggOpener, AggKey: o.AggKey,
		QuotesOpener: o.QuotesOpener, QuotesKeys: quoteKeys,
		Year: o.Year, NumShards: o.Shards, SampleEvery: 1000, TmpDir: o.TmpDir,
		OnRows: o.Tracker.AddRows,
	})
	stop()
	if err != nil {
		return nil, err
	}

	stop = o.Tracker.StartStep("calendar")
	cal := calendar.New(p1.TradingDays)
	stop()
	if cal.Len() == 0 {
		return nil, fmt.Errorf("no trading days observed for %d — empty sources?", o.Year)
	}

	o.Tracker.SetPhase("phase2")
	o.Tracker.ResetRows()
	o.Tracker.SetTotalRows(p1.AggRows + p1.QuoteRows)
	o.Tracker.SetShards(0, p1.Ranges.N()+1)
	stop = o.Tracker.StartStep("phase2")
	p2, err := phase2.Run(phase2.Config{
		TmpDir: o.TmpDir, NumShards: p1.Ranges.N(), StockOpener: o.StockOpener,
		Cal: cal, OutPath: o.OutPath, Workers: o.Workers,
		OnShardDone: func(i int) { o.Tracker.SetShards(i+1, p1.Ranges.N()+1) },
		OnRows:      o.Tracker.AddRows,
	})
	stop()
	if err != nil {
		return nil, err
	}
	if err := os.RemoveAll(o.TmpDir); err != nil {
		return nil, fmt.Errorf("cleanup %s: %w", o.TmpDir, err)
	}
	return &Report{Phase1: p1, Phase2: p2}, nil
}
