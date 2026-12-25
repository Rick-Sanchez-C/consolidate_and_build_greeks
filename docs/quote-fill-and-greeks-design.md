# Stage 2 — Quote fill and greeks rebuild: design

Date: 2026-09-11. Stage 1 (quote snapshot extraction) reduced the vendor's OPRA flat files to six
quote numbers per contract per day. The yearly consolidation in this repo
joined those quotes with daily aggregates, underlying prices and the ticker
parse, and wrote one parquet per year. A third step then added implied
volatility and five greeks and produced
`s3://<data-bucket>/daily_greeks/{Y}_final.parquet`.

**That third step's source code no longer exists** in any repository or on
disk. This spec replaces it, and fixes the two defects measured in its output:
quote gaps were never filled, and greeks derived from a contaminated price.

Scope is the **daily** options dataset.

---

## 0. Measured facts

Every number below was measured against the live data on 2026-09-10 and
2026-09-11. Reproduce with the scripts referenced in §9. Row-group figures come
from row group 0 of `2025_final.parquet` (6,117,552 rows, underlyings A..ADBE);
whole-dataset figures come from a full scan of all five files. **Do not
re-derive these from first principles; several contradict plausible
intuitions.**

### 0.1 The existing greeks are exactly the vendor's method

The vendor documents its methodology at
`https://massive.com/blog/greeks-and-implied-volatility`: a Cox-Ross-Rubinstein
binomial tree, Brent's method for the implied-volatility solve, the bid-ask
midpoint as the price input, SOFR as the risk-free rate, a continuous dividend
yield from trailing payouts, and vega by finite differences. The blog states
**neither** the number of tree steps, the exercise style, the day-count
convention, the solver bounds, the vega bump, nor which underlying price is
spot.

Those free parameters were recovered by fitting against the stored column
values. One combination reproduces them:

| Parameter | Recovered value |
|---|---|
| Model | CRR binomial tree, **American** exercise |
| Tree steps | **100** |
| Time to expiry | calendar days / 365 |
| Spot | `underlying_close` (unadjusted) |
| Price input | EOD mid, `(eod_bid + eod_ask) / 2` |
| IV bounds | 1e-4 to 5.0 |
| Delta, gamma, theta | from tree nodes at steps 1 and 2; theta per day |
| Vega | central finite difference, small bump (see §8.2) |

Reproduction quality on a 4,000-row sample with all inputs valid and IV
strictly inside the bounds:

| Quantity | Median absolute error |
|---|---|
| delta | 0.00000 |
| gamma | 2.0e-10 |
| tree price vs EOD mid | 0.000000, p90 0.000002 |

100% of sampled rows reprice to the EOD mid within 5e-4. Step counts of 25, 50,
200 and 400 all produce materially larger errors, so 100 steps is established
by the data, not assumed.

Competing hypotheses were tested and rejected: `underlying_adjusted_close` as
spot (delta error 0.00212), European exercise (0.00022), a 252-day count
(0.03026), and every other price candidate (bid, ask, SOD mid, SOD15 mid, last
trade all give median price residuals above 0.4).

**Consequence:** the greeks in `_final` are trustworthy *given their input*, and
a faithful reimplementation produces identical values. This is what makes the
selective recompute in §3.2 safe, and it turns the existing files into a
regression oracle (§7.2).

### 0.2 `0.0` is a sentinel and it was never handled

Stage 1's spec is explicit: nulls mean "no quote in the window", `0.0` means "a
quote existed with nothing on that side", neither must be filled, and **stage 2
must treat `0.0` as absent** because "feeding a `0.0` bid into an IV solve
produces garbage". Stage 2 did neither.

Whole-dataset counts over 1,811,722,254 rows and 30,796,188 contracts:

| Column | Rows at 0.0 | Contracts with ≥1 zero | Contracts always zero |
|---|---|---|---|
| sod_bid | 621,089,034 (34.3%) | 68.3% | 13.2% |
| sod_ask | 173,324,901 (9.6%) | 29.0% | 0.1% |
| eod_bid | 412,088,605 (22.7%) | 51.2% | 11.2% |

The two sides behave differently and must not be conflated in interpretation,
though the fill treats both as absent:

- **Ask zeros are missing data.** They never coincide with a bid zero on the
  same row. 94.5% have a valid earlier value for the same contract, and the
  zero runs last 1 day at the median and 5 at the p90. They are also
  **year-dependent**: 0.0% in 2022 and 2023, 6.5% in 2024, 20.1% in 2025, 21.5%
  in 2026. Stage 1's spec revision of 2026-08-09 redefined SOD as "last quote
  strictly before 09:30", and a pre-open snapshot frequently has a bid with no
  ask. The 2022–2023 files predate that definition.
- **Bid zeros are largely a real market state.** Only 9–20% have a valid value
  on the previous day, 11–13% of contracts carry a zero bid for their whole
  life, and the rate is stable across years. This is the no-bid tail of
  illiquid and far-out-of-the-money contracts.

### 0.3 The real damage is in the greeks that exist, not the ones missing

22.2% of the **non-null** greeks in the measured row group were computed with
`eod_bid = 0`, i.e. from a mid equal to half the ask. Across the dataset that is
of the order of 400 million rows carrying a value derived from a price that is
roughly half of any sensible one.

Missing greeks are a smaller and mostly irreducible problem. Decomposition of
the 811,611 rows without IV in the measured row group, in precedence order:

| Cause | Rows | Share of gaps |
|---|---|---|
| mid below intrinsic, violates no-arbitrage | 455,649 | 56.1% |
| no EOD quote on either side | 176,098 | 21.7% |
| spot missing | 107,741 | 13.3% |
| expires the same day | 47,162 | 5.8% |
| mid above the price at IV = 5.0 | 24,154 | 3.0% |
| mid exactly at intrinsic | 807 | 0.1% |

The 56.1% majority have valid quotes on both sides and are genuine
no-arbitrage violations, exactly what the vendor warns about for in-the-money
options. **The fill cannot repair them**, because the fill only touches rows
where a side is null or zero. Expected coverage gain therefore comes from the
21.7% with no quote at all, plus the much larger set of rows whose *existing*
greeks get corrected.

### 0.4 IV pinned at the lower bound is correct, not saturation

22,005 rows in the measured row group have IV ≤ 1.01e-4. Their mid equals the
intrinsic value exactly, and the tree priced at IV = 1e-4 reproduces that mid
with zero residual. The true implied volatility is zero and the lower bound is
the right answer. An earlier draft of this design proposed nulling these rows;
that would have destroyed valid data and is rejected.

### 0.5 Greeks do not exist at zero days to expiry

Not one of the 95,218 rows with `dte = 0` has greeks, against 61.2% coverage at
`dte = 1`. It is not inactivity: 32% of them traded.

Two independent reasons:

1. **The tree is undefined.** With T = 0 the up factor, the down factor and
   their difference are all degenerate, and the node probability evaluates to
   0/0.
2. **Implied volatility is unidentifiable.** Priced at T = half a day, five real
   deep-ITM contracts return an identical tree price for volatilities from 0.1
   to 4.0 — for example 92.3616 at every volatility against a mid of 92.8500.
   The price stops depending on volatility, so the inverse problem has no
   unique solution, and the observed mid exceeds every achievable price so Brent
   has no root to bracket. 58.8% of these rows retain some time value in the
   mid, a median of 0.035 dollars, which is bid-ask noise no volatility can
   explain.

A half-day time floor was measured and rejected: it yields gamma with a median
of 3e-14 and a p99 of 0.68, and delta pinned at 0 or ±1 in 88% of rows. That is
a step function with a spike at the strike, not a feature.

### 0.6 Layout of the input is hostile to ML

| Property | Value |
|---|---|
| Files | 5, one per year, 7.7–11.4 GB each, 48 GB total |
| Rows | 1,811,722,254 in 27 columns, zstd throughout |
| Row groups | 64 per file, 3M–13M rows, up to 850 MB uncompressed |
| Physical order | by ticker then date; every row group spans the whole year |

One row group per shard (`internal/phase2/phase2.go:82`) is the direct cause of
the row-group size. Because every row group covers January to December, no
date-range filter can prune anything: a walk-forward split reads all 48 GB.

### 0.7 Spot prices, eu-central-1, seven-day median

Contrary to an assumption made earlier in design discussion, Spot price per
vCPU is **not** flat across instance sizes; it falls by roughly 45%.

| Type | vCPU | $/h | $ per vCPU-hour |
|---|---|---|---|
| c7g.large | 2 | 0.0509 | 0.02545 |
| c7g.4xlarge | 16 | 0.2743 | 0.01714 |
| c7g.16xlarge | 64 | 0.9066 | 0.01417 |
| c8g.16xlarge | 64 | 0.8273 | **0.01293** |
| r7g.16xlarge | 64 | 1.6388 | 0.02561 |

100 core-hours of compute cost $1.29 on one `c8g.16xlarge` and $2.54 spread over
`c7g.large` instances, on Spot, at the time of this measurement. The `r7g`
family costs double per core for memory this design does not need. These
figures are what shaped the instance-family choice, and — since §5's revised
durability and resume mechanisms make an interruption safe again — they are
once more what the job pays under §6's default purchase model.

The purchase model moved from Spot to on-demand for a period and has since
moved back to Spot (§6), once the run became resumable rather than a total
loss on interruption. On-demand is kept available as a labelled alternative
(the `market` Terraform variable). For reference, the on-demand rates
measured via the AWS Pricing API, eu-central-1, Linux, shared tenancy, on
2026-09-12:

| Type | $/h | $ per vCPU-hour |
|---|---|---|
| c7g.16xlarge | 2.6384 | 0.04122 |
| c8g.16xlarge | 2.9024 | 0.04535 |
| c8g.8xlarge | 1.4512 | — |
| c8g.12xlarge | 2.1768 | — |
| c8g.24xlarge | 4.3536 | — |

Both tables are measurements, taken under different purchase models at
different times; this section draws no conclusion from the difference
about which instance type or family §6 should use.

---

## 1. Scope and interfaces

**Input:** `s3://<data-bucket>/daily_greeks/{Y}_final.parquet` for Y in
2022..2026, read-only and never modified.

**Output:** `s3://<data-bucket>/daily_greeks_v2/year={Y}/month={MM}/part-{NNN}.parquet`.

**Carry:** `s3://<data-bucket>/daily_greeks_v2/_carry/{Y}.parquet`.

**Manifest:** `s3://<data-bucket>/daily_greeks_v2/_manifest/{Y}.json`.

A new prefix rather than in-place replacement keeps the regression oracle of
§7.2 available and makes rollback a prefix change.

Reference-data inputs are **not** recomputed. `risk_free_rate` and
`dividend_yield` already in each row are the vendor's own SOFR and
trailing-365-day dividend figures, confirmed by the vendor on 2026-09-11:
"Take every cash dividend with a pay date on or after one year ago (trailing
365 days) and sum the per-share cash amounts... Dividend yield = that sum ÷ the
underlying's spot price." Recomputing them would require the vendor's dividend
endpoint and the NY Fed SOFR history, and would change values the existing
greeks were fitted against.

---

## 2. The fill

### 2.1 Unit and ordering

A contract-year. All rows of one ticker within one year live in the same input
row group, because the input is sharded by underlying range and ordered by
ticker then date, so the fill never crosses a row-group boundary. Rows are
processed in date order.

### 2.2 Absence

A side is **absent** when it is null **or** exactly `0.0`. Bid and ask are
filled independently. Rationale in §0.2; the interpretation difference between
the two sides is preserved by the provenance byte (§2.4), not by different fill
rules.

### 2.3 Cascade

One temporal sequence per contract:

```
eod(d-1) → sod(d) → sod15(d) → eod(d) → sod(d+1) → ...
```

An absent side takes the most recent valid value earlier in that sequence.
Missing quotes mean an absent *change*, not absent data, so the value persists
until the market next prints one. The state entering the first trading day of
the year is the carry (§2.5). With nothing valid before it, the side stays null.

### 2.4 Provenance

Six `uint8` columns, `sod_bid_fill`, `sod_ask_fill`, `sod15_bid_fill`,
`sod15_ask_fill`, `eod_bid_fill`, `eod_ask_fill`:

| Code | Meaning |
|---|---|
| 0 | observed in the source, value > 0 |
| 1 | observed earlier the same day |
| 2 | observed on an earlier day of the same year |
| 3 | from the previous year's carry (§2.5) |
| 4 | nothing available, value stays null |

**The code records where the value was originally observed, not which slot it
was copied from.** If today's SOD was itself filled from yesterday's EOD and
today's EOD then takes today's SOD, the EOD's code is 2, not 1, because the
number was last printed by the market on an earlier day. Without this rule the
codes would be ambiguous for any chain longer than one hop.

`sod_bid` and `sod_ask` can never carry code 1, since SOD is the first snapshot
of the day.

**Add 8 when the original was the `0.0` sentinel rather than null.** Code 10
therefore reads "the value was last observed on an earlier day, and what stood
here was a zero". This preserves stage 1's distinction between "a quote existed
with nothing on that side" and "no quote existed" without doubling the column
count. The flag combines with every code, including 4.

A fully synthetic day carries 2 or 3 in all six.

### 2.5 Carry across years

After year Y, `_carry/{Y}.parquet` holds `(ticker, eod_bid, eod_ask, date)` for
every contract whose expiry is later than the last trading day of Y, taking the
last valid value of each side.

To keep years independently runnable on interruptible capacity, the carry for
year Y is **not** produced by running year Y-1. A pre-pass reads nine of the
twenty-seven columns of `{Y-1}_final.parquet` — `ticker`, `date`,
`expiry_date` and all six quote columns — and derives the same values
directly.

It must read all six quote columns, not just the EOD pair. The cascade of
§2.3 is a single sequence per contract, so the state it holds at the end of
the year is the last valid value anywhere in that sequence: a contract whose
final EOD is absent but whose final SOD15 is not carries the SOD15 value. The
pre-pass therefore takes the last valid value of each side across all six
slots, walked in the cascade's own order within each day. With that, the
carry **is** the filled state at the end of Y-1, except for contracts with no
valid quote anywhere in Y-1, which would need Y-2; those start Y unfilled.
2022 starts with no carry.

The persisted file keeps the column names `eod_bid` and `eod_ask` because
that is where the value is consumed — it is the state standing before the new
year's first SOD — even though its origin may be any of the six slots.

### 2.6 What is not filled

`volume`, `open`, `high`, `low`, `close` and `transactions` stay null when no
trade occurred: that is genuine absence of an event, not an unchanged value.
`underlying_close`, `underlying_adjusted_close`, `risk_free_rate` and
`dividend_yield` are not filled either.

---

## 3. Greeks

### 3.1 Model

Exactly the vendor's method with the parameters recovered in §0.1: CRR binomial
tree, American exercise, 100 steps, T = calendar days / 365, spot =
`underlying_close`, price = filled EOD mid, Brent over 1e-4 to 5.0, delta and
gamma and theta from tree nodes, vega by central finite difference, theta per
day and vega per volatility point.

**Every price comes from the tree.** No closed-form model appears anywhere in
production code, and none is used as a solver seed.

### 3.2 Which rows are recomputed

| Set | Condition | Action |
|---|---|---|
| Recompute | any EOD side has fill code ≠ 0, **or** source `iv` is null | solve and compute |
| Copy | source `iv` non-null and both EOD sides observed | copy the five values, status 2 |

Roughly a third of rows fall in the recompute set: about 23% whose mid changes
plus 13.3% with no IV, less the overlap. The copy set is provably identical
under this implementation (§0.1), so recomputing it would spend three times the
compute to reproduce the same numbers. Every null in the source is re-attempted
so that its status code comes from a real solve rather than an inference.

**This reverses the earlier decision to recompute all 1.81 billion rows**, which
was taken before §0.1 and §0.4 were known. The reversal was put to the user with
that evidence and confirmed on 2026-09-11: recompute only where the mid changes,
plus every row that had no IV.

### 3.3 Pre-filter and status

No-arbitrage bounds are checked before calling the solver. Status is a `uint8`
resolved in this precedence order; codes 0 to 2 carry greeks, 3 and above are
null:

| Code | Meaning |
|---|---|
| 0 | computed, root strictly inside the bounds |
| 1 | computed, root at a bound; valid (§0.4) |
| 2 | copied unchanged from the source |
| 3 | spot missing |
| 4 | an EOD side still absent after the fill |
| 5 | expires the same day, `dte = 0` (§0.5) |
| 6 | mid below intrinsic, no-arbitrage violation |
| 7 | mid above the price at IV = 5.0, no root |
| 8 | the risk-free rate or the dividend yield is null |

Code 8 is out of precedence order on purpose. Codes 0 to 7 are written into a
parquet column that other packages read back, so a status added later takes
the next free number rather than displacing them. In the precedence chain it
sits where it belongs: after spot, alongside the quote check, before expiry
day. It is a distinct status rather than a counter because a missing rate or
dividend is not a missing quote — reporting it as code 4 would send anyone
debugging a run to the fill instead of to the reference-data columns, which
this stage copies from the input and never recomputes (§1).

At `dte = 0` greeks are null with code 5, matching the vendor.

---

## 4. Output schema

37 columns: the 27 of the input, 6 provenance bytes, `greeks_status`, and three
derived columns. Sorted by ticker then date within each file.

| # | Column | Type | Source |
|---|---|---|---|
| 1 | ticker | string, not null | input |
| 2 | underlying | string | input |
| 3 | option_type | string | input |
| 4 | date | date32, not null | input |
| 5 | volume | int64 | input, not filled |
| 6 | open | double | input, not filled |
| 7 | high | double | input, not filled |
| 8 | low | double | input, not filled |
| 9 | close | double | input, not filled |
| 10 | transactions | int64 | input, not filled |
| 11 | sod_bid | double | filled |
| 12 | sod_ask | double | filled |
| 13 | sod15_bid | double | filled |
| 14 | sod15_ask | double | filled |
| 15 | eod_bid | double | filled |
| 16 | eod_ask | double | filled |
| 17 | underlying_close | double | input |
| 18 | underlying_adjusted_close | double | input |
| 19 | strike | double | input |
| 20 | expiry_date | date32 | input |
| 21 | iv | float32 | computed or copied |
| 22 | delta | float32 | computed or copied |
| 23 | gamma | float32 | computed or copied |
| 24 | theta | float32 | computed or copied |
| 25 | vega | float32 | computed or copied |
| 26 | risk_free_rate | float32 | input |
| 27 | dividend_yield | float32 | input |
| 28 | sod_bid_fill | uint8 | §2.4 |
| 29 | sod_ask_fill | uint8 | §2.4 |
| 30 | sod15_bid_fill | uint8 | §2.4 |
| 31 | sod15_ask_fill | uint8 | §2.4 |
| 32 | eod_bid_fill | uint8 | §2.4 |
| 33 | eod_ask_fill | uint8 | §2.4 |
| 34 | greeks_status | uint8 | §3.3 |
| 35 | dte | int16 | calendar days, date to expiry |
| 36 | moneyness_bp | int32 | ln(spot / strike) × 10000, rounded |
| 37 | money_class | string | ITM, ATM, OTM |

`dte` is never null. `moneyness_bp` and `money_class` are null when
`underlying_close` is null, which is 1.8% of rows. Rounding is to the nearest
integer, away from zero on ties. `money_class` is ATM when the absolute value of
`moneyness_bp` is at most 100, otherwise ITM or OTM by option type.

The greeks stay `float32`. Fixed-point was measured and rejected for gamma,
which spans from 6.4e-10 at the 1st percentile to 11.49 at the maximum: a
10,000 scale zeroes 2.46% of its non-null values, and vega at a 1e8 scale
overflows `int32`. Relative precision is the right choice for quantities
spanning ten orders of magnitude.

Nothing else is derived. Mid, spread and normalised moneyness are one line each
for downstream consumers.

### 4.1 Layout

Files of about 256 MB compressed, row groups of about 1M rows, zstd, page
indexes on.
Partition month comes from the row's `date`, not its expiry. This fixes both
layout defects of §0.6: a date filter prunes by partition, and an ML loader
parallelises over files.

---

## 5. Architecture

One pass, streaming, no temporary disk and no second phase. The input is
already sharded by underlying and ordered by ticker, so the re-sharding that
`internal/phase1` performs for the consolidation stage would be pure overhead
here.

**Per row group:** read it, group rows by ticker, distribute contracts across a
worker pool, and have each worker run the fill and the greeks for its
contracts. The tree dominates the cost, so that is where the parallelism
belongs. Results are merged in ticker order and handed to twelve monthly
writers that rotate output files at the size target.

**Memory is the binding constraint, not cores.** The largest row group is
850 MB uncompressed, so one worker per row group with 64 row groups in flight
would need over 50 GB. Instead one or two row groups are in flight and the pool
parallelises over contracts inside them. Five concurrent years need roughly
8 GB.

**Years run concurrently** on one machine, made independent by the carry
pre-pass of §2.5.

**Durability and resume.** Revised 2026-09-12 by owner decision, replacing the
earlier design in which output was uploaded only after a whole run succeeded.
That earlier design made the resume machinery unreachable in production; this
one makes an interrupted run genuinely resumable, which is what lets the job go
back onto interruptible capacity.

Three mechanisms, each chosen by the owner:

1. **Parts upload as they close.** The writer closes a part and the driver
   uploads it immediately, from inside the program rather than from a shell
   loop beside it. Part keys are deterministic in month and index, so a
   re-run rewrites the same key rather than accumulating duplicates.
2. **Parts go straight to the live prefix; the manifest is the gate.** There is
   no staging prefix. A reader takes the manifest as the contract and sees
   nothing until the year finishes, because the manifest is published only on
   success. A reader that lists the prefix directly will see partial data
   mid-run, and the README says so.
3. **A Spot interruption notice triggers a final checkpoint.** A watcher polls
   the instance metadata for the two-minute notice and, on receiving it, forces
   an immediate checkpoint and a clean exit, which bounds loss to the batch in
   flight rather than to the checkpoint window.

**The checkpoint is the resumable unit, and it skips compute, not just
writing.** Every `--checkpoint-rows` input rows, default 40,000,000, the driver
closes every open month part, uploads them, and writes a checkpoint record
carrying the number of input rows consumed and the next free part index per
month. On resume the driver **discards that many input rows before any fill or
pricing happens**, so the compute already paid for is not paid again. The
earlier design skipped only the write, which saved nothing that mattered.

Skipping whole input rows is safe because batches are cut at contract
boundaries (§5 above), so a checkpoint always falls between complete contracts
and never mid-cascade.

**The trade-off this interval controls, stated so it can be tuned rather than
rediscovered.** A checkpoint is only durable once every open part is closed, so
a shorter interval means smaller parts. At the default, a year of roughly 360
million rows takes about nine checkpoints and each month's part lands near
100 MB against the 256 MB target of §4.1, and an interruption costs at most
about three quarters of an hour of compute. Shortening the interval trades part
size for a smaller loss window; lengthening it does the reverse.

**What this still does not cover.** A failure between a part's upload and the
checkpoint record that names it leaves an orphan object in the live prefix. It
is harmless, because the manifest never references it and the next run
overwrites the same key, but the prefix is not self-cleaning.

New packages: `internal/fill`, `internal/greeks`, `internal/writer`, and the
`cmd/buildgreeks` entry point. `internal/source`, `internal/s3io`,
`internal/progress` and `internal/ui` are reused unchanged. parquet-go stays the
only parquet library; if it cannot read or write something, the program stops
and reports it.

---

## 6. Infrastructure

Revised 2026-09-12 alongside §5, once the durability and resume mechanisms
there made an interrupted run genuinely resumable rather than a total loss:
the job goes back onto **Spot**, which is what those mechanisms exist to
make safe.

One `c8g.16xlarge` **Spot** instance in eu-central-1 by default, 64 vCPU and
128 GB, the cheapest core measured in §0.7 and co-located with the data so
there is no egress: $0.8273/h on the seven-day median measured 2026-09-11.
On-demand remains available as a labelled alternative purchase model (the
Terraform variable `market`, overridable per launch; see the cost line in
the launch workflow's job summary for both figures). No large second EBS
volume is needed because nothing needs scratch space, because streaming execution needs no external sort disk; the root volume does hold each in-flight
part until it uploads, and is sized for that window rather than for the
whole output — see the `root_block_device` comment in `terraform/run/main.tf`.

`terraform/core` provisions the EC2 instance role (supporting optional IAM path and permissions boundary), an instance profile, and an egress-only security group; `terraform/run` provisions the
instance and its user-data. The instance role's policy grants `s3:GetObject`
on `daily_greeks_v2/*` (folded into the same statement that already grants
`s3:PutObject` there, adding no reach beyond what the role owns) because a
resumed run reads its own checkpoint at `daily_greeks_v2/_checkpoint/{year}.json`
before doing anything else — added 2026-09-12 once this surfaced as an
access-denied failure reachable only on the instance, never in a test. Two
GitHub Actions workflows, both manually triggered, replace the single
workflow this design started with — a split that is unrelated to the
purchase model and unchanged by this revision:

- **`build greeks: launch`** assumes the configured deploy role (`vars.AWS_DEPLOY_ROLE_ARN`) via GitHub OIDC,
  cross-compiles the binary for arm64, uploads it to S3, applies
  `terraform/run`, and **exits without waiting for the run** — it finishes in
  minutes. Its last step prints the instance id, the purchase model and its
  hourly rate alongside the other model's rate as the labelled alternative,
  where the log is being written, and the exact command to fire when the run
  is done into the job summary, so launching it and walking away still means
  being told the cost and how to stop it. Inputs include `market` (`spot`
  default, or `ondemand`) alongside `years`, `instance_type` and
  `watchdog_hours`.
- **`build greeks: destroy`** applies no changes to `terraform/core` and only
  destroys the `terraform/run` stack. It is fired by hand once a run is
  done — whether it finished, was interrupted, or is being abandoned early.
  It must succeed cleanly when the instance has already self-terminated or
  been reclaimed, which is the normal case: Terraform notices the instance
  is gone during refresh and removes it from state along with the rest of
  the ephemeral stack.

The instance uploads its log every two minutes and self-terminates on
completion. The watchdog is a Terraform variable defaulting to 12 hours,
because the tree cost is not yet measured; it must be set from a throughput
measurement on the pipeline fixture before the first real run. It is
required, not optional, and stays that way regardless of instance market.

The watchdog, the instance's self-termination on a clean exit, and — now
that the instance is Spot again — the checkpoint forced by §5's watcher on
the two-minute interruption notice are what bound runaway cost and lost
work. A Spot reclamation is ordinary here, not an incident: the instance has
already published every part it closed and taken a final checkpoint, so
**the response is to fire `build greeks: launch` again with the same
`years`** — each year resumes from its own checkpoint rather than
recomputing what was already paid for. `buildgreeks` signals this case with
exit code 2, distinct from 0 (success) and 1 (a real failure); the
user-data treats 2 as a normal outcome, uploads the log the same way it
always does, and leaves the checkpoint in place. With the launch workflow no
longer waiting, there is no job-level timeout standing above the watchdog
either — that mechanism, and the passage in an earlier revision of this
section about sizing the GitHub Actions job timeout above it, is obsolete
along with the single job it protected. Nothing may make the watchdog
optional or weaken the self-termination path.

Debugging is by the S3 log. Debugging uses the periodic S3 log upload without requiring interactive SSH/SSM access.

---

## 7. Validation

### 7.1 Hard invariants, which abort the run

- Output row count equals input row count exactly, per year. The fill neither
  creates nor removes rows.
- `(ticker, date)` is unique.
- After the fill each of the six quote columns is either null or strictly
  positive. No `0.0` survives.
- A side with fill code 4 is null; a side with any other code is non-null.
- `greeks_status` ≤ 2 if and only if all five greeks are non-null.
- `expiry_date` is non-null in the output. A null would leave `dte` at zero,
  which is not a null but a claim that the contract expires today, and would
  make `greeks_status` report code 5 about a contract whose expiry is
  unknown.
- Within one contract, dates are strictly ascending, and each batch's first
  ticker is strictly greater than the previous batch's last. The whole
  design rests on the input being physically sorted by ticker then date
  (§0.6, §2.1); if that were ever false the fill would carry values
  backward and the uniqueness check would miss duplicates. Both are checked
  at run time rather than assumed.

### 7.2 Regression against the existing files

**Not implemented.** This section described a run-time comparison of copy-set
rows against their existing `_final` values, on a sample per row group,
aborting on divergence. Nothing of the sort was built: copy-set rows are
copied verbatim and never compared, so the run has no oracle in it.

The only oracle that exists is the parity test on the committed fixture,
`TestVendorParity` in `internal/greeks/parity_test.go`, which reproduces the
vendor's stored values on `testdata/vendor_sample.parquet` (about 5,000
comparable rows from one row group of one year: median absolute error 1.14e-08
on delta and 7.64e-10 on gamma, measured 2026-09-11). It runs in CI, not in
the production job, and it covers that one slice of the data rather than the
whole dataset.

The recompute/copy split the design depends on is separately pinned by
`TestPipelineFixtureRecomputeShare` in `internal/rebuild`, which drives the
unfiltered fixture `testdata/vendor_sample_pipeline.parquet` through the
row-group rebuild and asserts the recompute share stays near the measured
33.1%.

Building the run-time regression would mean carrying the vendor's five
columns through the copy path purely to compare against them, which is a
design decision, not an oversight to patch in silently.

### 7.3 Reprice

The solved IV is fed back into the tree and the resulting price compared with
the mid it was solved from. This is the only check that proves Brent converged
to the right root. It costs as much as the original solve, so it runs on a
sample of the order of 100,000 rows per year.

### 7.4 Counted and reported, not aborted

- Delta within [-1, 1], non-negative for calls, non-positive for puts.
- Gamma and vega non-negative. **Negative gamma is expected at a low rate**: the
  vendor's own method produces it in 0.97% of rows, and this implementation
  agrees with the stored sign in 98.98% of cases. The check watches for a
  change in that rate, not for its absence.
- Theta is counted but not constrained: American options deep in the money can
  legitimately show positive theta near the exercise boundary.
- `greeks_status` histogram per year. Success is measured against the 86.7%
  coverage of the measured row group, with the gain expected from the 21.7% of
  gaps that had no quote at all, not from the 56.1% that violate no-arbitrage.
  The per-year baseline is computed from the input footers at run start rather
  than assumed from that one row group.

### 7.5 Cross-generation report

On a sample, new greeks against old where both exist, with the distribution of
differences split by whether the mid changed. The rows whose mid changed are
where the correction of §0.3 should show up; the rows whose mid did not change
should show nothing.

---

## 8. Testing

### 8.1 No closed-form oracle

Black-Scholes does not appear in the tests either, by design. The tree is
validated against model-free identities, all four of which the prototype already
passes:

| Check | Result |
|---|---|
| European put-call parity | error 1e-12 |
| American call equals European call with no dividend | error 0 |
| American put ≥ European put and ≥ intrinsic | holds |
| Convergence in the number of steps | stable |

Plus the round trip: price at a known volatility, solve, recover the same
volatility.

### 8.2 The one unresolved parameter

The vega bump is not yet pinned. A central difference of 0.01 gives a median
error of 1.7e-5 against the stored column and a central difference of 0.001
scaled by ten gives 2e-6, but the correlations of 0.50 and 0.87 mean outliers
remain unexplained. The first implementation task fits the bump on a larger
sample, because §7.2 requires matching the source on unchanged rows.

### 8.3 Unit and integration

Table-driven tests for the cascade: intraday carry, cross-day carry, year
carry, zero sentinel versus null, nothing available, and each provenance code
including the +8 flag. Tiny synthetic parquets driven through the whole binary
and compared against a golden output, following the existing test in
`internal/pipeline/pipeline_test.go`.

---

## 9. Reproducing the measurements

The prototype that produced §0 lives in the session scratchpad and is not part
of this repo. It is a vectorised CRR tree in Python with numpy, plus five
scripts: the footer and layout survey, the whole-dataset zero scan, the
parameter fit against delta, the price-candidate fit, and the gap
decomposition. §0.1 is worth re-establishing inside this repo as a Go test
against a small committed sample, so the vendor-parameter claim stays checkable
after the Python is gone.

---

## 10. Decisions and open questions

Key architectural choices locked in during design review (2026-09-10 / 2026-09-11):
the cascade rule and its direction; treating `0.0` as absent on both sides; a
provenance column and its bit encoding; the vendor's CRR tree method as the sole pricing
model (no closed-form approximations); American exercise for every contract;
Go and `parquet-go` rather than Python; reusing the rate and dividend columns;
`year=`/`month=` partitioning; integer `moneyness_bp` in units of 1e-4; `dte`,
moneyness, and ITM/ATM/OTM class as derived columns; `float32` for the greeks;
one-pass streaming execution with a decoupled cross-year carry pre-pass;
**selective recompute** (§3.2) restricted to rows whose mid changed or whose
source IV was null; `c8g.16xlarge` Spot capacity with IMDSv2 checkpointing; and
null greeks with an explicit status code at zero days to expiry.

**Open, none blocking the plan:**

1. The vega bump (§8.2), to be fitted in the first implementation task.
2. Whether the 2022–2023 files should be reprocessed at all for ask zeros,
   given that those years predate the SOD redefinition and contain none
   (§0.2).
3. **RESOLVED 2026-09-12 by the owner.** Output is now uploaded incrementally
   and the job returns to interruptible capacity. See the revised §5. The
   decision reversed the earlier answer to this question and reversed the
   move to on-demand instances that had been made in the meantime.

5. **Run-time regression against the existing files (§7.2).** Specified,
   never implemented; the only oracle is the parity test on the committed
   fixture. Whether to build it is open.
