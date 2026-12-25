# Yearly options consolidation — design

Date: 2026-08-11. Consolidates, for one given year Y (2022+), option daily aggregates, bid/ask
snapshots and underlying prices into a single `{Y}.parquet`. This document specifies the join semantics, output schema, and sharded two-phase architecture.

## 1. Semantics

**Universe (synthetic contract calendar).** The output is NOT just the join of
the two option sources. Design rules:

- Trading days of year Y = the union of dates observed in `daily_agg` and
  `quotes_bid_ask` within Y (no external market calendar).
- Contracts of year Y = tickers appearing in either source within Y (contracts
  seen only in earlier years get no rows, even if unexpired).
- Each contract gets one row per trading day `d` with
  `first_seen_in_Y ≤ d ≤ min(expiry_date, last trading day of Y)`, where
  `first_seen_in_Y` is the earliest date the ticker appears in either source
  within Y. Rows observed in a source outside that window (should not happen,
  e.g. a trade after expiry) are still emitted — a row exists if it is in the
  synthetic calendar OR in either source.
- A row missing from a source keeps that source's columns null. An illiquid
  contract day present in neither source is a calendar row with everything
  null except `ticker, underlying, option_type, date, strike, expiry_date`.

**Joins.**
- `daily_agg` and `quotes_bid_ask` join on (ticker, date).
- Underlying price joins on (underlying parsed from ticker, date) against
  `stock_daily/{UNDERLYING}_full_daily.parquet`. Missing file or missing date
  → both underlying columns null; missing underlyings are counted and
  reported at the end.

**Ticker parsing.** OCC format `O:{UNDERLYING}{YYMMDD}{C|P}{strike*1000, 8
digits}`; `strike = int/1000` (double), `expiry_date = 20YY-MM-DD`. Tickers
that do not match the format are kept with `underlying, option_type, strike,
expiry_date` null, are excluded from the synthetic calendar (no expiry known),
and their count plus samples are reported at the end. Nothing is silently
dropped or invented.

## 2. Output

`{out_dir}/{year}.parquet`, zstd compression, sorted by (ticker, date).
2022 is a partial year for bid/ask (starts 2022-03-07); its daily-agg data
covers the full year.

| # | column                    | parquet type        | nullable | source                     |
|---|---------------------------|---------------------|----------|----------------------------|
| 1 | ticker                    | string              | no       | sources                    |
| 2 | underlying                | string              | yes      | parsed from ticker         |
| 3 | option_type               | string ("C"/"P")    | yes      | parsed from ticker         |
| 4 | date                      | date32              | no       | sources / calendar         |
| 5 | volume                    | int64               | yes      | daily_agg                  |
| 6 | open                      | double              | yes      | daily_agg                  |
| 7 | high                      | double              | yes      | daily_agg                  |
| 8 | low                       | double              | yes      | daily_agg                  |
| 9 | close                     | double              | yes      | daily_agg                  |
|10 | transactions              | int64               | yes      | daily_agg                  |
|11 | sod_bid                   | double              | yes      | quotes_bid_ask             |
|12 | sod_ask                   | double              | yes      | quotes_bid_ask             |
|13 | sod15_bid                 | double              | yes      | quotes_bid_ask             |
|14 | sod15_ask                 | double              | yes      | quotes_bid_ask             |
|15 | eod_bid                   | double              | yes      | quotes_bid_ask             |
|16 | eod_ask                   | double              | yes      | quotes_bid_ask             |
|17 | underlying_close          | double              | yes      | stock_daily close          |
|18 | underlying_adjusted_close | double              | yes      | stock_daily adjusted_close |
|19 | strike                    | double              | yes      | parsed from ticker         |
|20 | expiry_date               | date32              | yes      | parsed from ticker         |

Dropped from daily_agg: `window_start` (redundant with `date`).

## 3. Architecture — two-phase sharding by underlying

Chosen over (B) fully in-memory (needs 64+ GB RAM; a quotes year is ~350 M
rows / ~25 GB zstd) and (C) external sort-merge (more code, no advantage).

**Phase 1 — scan & shard.** Stream the year's `daily_agg` parquet and every
`quotes_bid_ask/date=*/part.parquet` once with parquet-go, routing each row to
one of N shards (default 64, flag-tunable) by alphabetical range of the
underlying. Shards are temporary parquet files on local disk. Because OCC
tickers sort lexicographically by underlying first, alphabetical range shards
processed in order yield globally (ticker, date)-sorted output with no global
sort. Shard range boundaries are computed from the observed underlying
distribution of the daily_agg file so shards are roughly even. The observed
trading-day set is collected during this pass. Unparseable tickers go to a
dedicated extra shard routed by raw ticker.

**Phase 2 — join & write.** For each shard, in alphabetical order: load its
rows into memory (~1/N of the year), build the per-ticker calendar, join
daily_agg + quotes + the shard's `stock_daily` files, and append the sorted
rows to the output parquet as row groups. Shards can be joined in parallel
(bounded workers) as long as writing stays in shard order. parquet-go's
`PageBufferPool` is used to reuse buffers across shards.

If parquet-go cannot read a source file (encoding, corruption), the program
STOPS and reports the file and error — no fallback dependency (house rule).

## 4. Input access

- `--download`: fetch S3 objects to `--cache-dir` (default `./cache`) first,
  then read locally; already-cached files with matching size are not
  re-downloaded. Without it, read directly from S3.
- Direct-from-S3 reads use AWS SDK for Go v2 (configurable `--aws-profile` and `--region`, defaulting to `eu-central-1`) with an `io.ReaderAt` adapter over ranged GETs so
  parquet-go can read footers/pages without downloading whole objects.
- `stock_daily` is always a local directory (`--stock-daily-dir`).

## 5. CLI contract

```
consolidate --bucket <source-bucket> --year 2023 [--mode cli|headless] [--download] [--out DIR]
            [--cache-dir DIR] [--stock-daily-dir DIR] [--shards N]
            [--workers N] [--debug]
```

- `--year` required; must be ≥ 2022 (pre-2022 is out of scope).
- `--mode cli` (default when stdout is a TTY): bubbletea + lipgloss dashboard
  — phase, % done, rows/s and MB/s sparklines, ETA, per-shard progress.
- `--mode headless` (default when not a TTY): one JSON line to stdout every
  5 s: `{"ts","phase","pct","rows_done","rows_total_est","rows_per_sec",
  "bytes_per_sec","eta_sec","shard"}` plus a final summary line with row
  counts, null counts per source, unparseable tickers, missing underlyings.
- `--debug` (either mode): per-step wall/CPU timings (list S3, per-file scan,
  shard write, shard join, output write) printed at the end to locate
  bottlenecks.

Both UIs consume the same internal `progress` event stream; the modes differ
only in rendering.

## 6. Dependencies

- `github.com/parquet-go/parquet-go` — ALL parquet I/O (DuckDB banned).
- `github.com/aws/aws-sdk-go-v2` (config, s3) — S3 access.
- `github.com/charmbracelet/bubbletea`, `.../lipgloss` — CLI mode only.
- Go: latest stable, pinned in `go.mod` (local toolchain go1.26.5).

## 7. Testing

- Unit tests: OCC ticker parser (valid, edge, malformed), calendar window
  computation, shard-range routing.
- Integration test: build tiny synthetic source parquets with parquet-go in
  `testdata/`, run the full pipeline for a fake year, compare against a
  golden output parquet (schema + rows).
- No test touches S3; the S3 reader is behind an interface with a local-file
  fake.
