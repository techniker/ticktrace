# stats-oracle

Reference tooling for `internal/stats`. It produces the committed golden files in
`internal/stats/testdata/golden/`. The Go build and the Go tests never run Python.

- `oracle.py` is an independent, unoptimised transcription of the phase-data
  formulas in NIST SP 1065: eq. 11 (OADEV), eq. 14 (MDEV, denominator
  2m²τ²(N−3m+1)), eq. 15 (TDEV) and eq. 35 (MTIE, inclusive windows of n+1
  samples). It applies the gap rule (see `oracle.py`) and returns valid-term counts. It
  does not import allantools.
  - Its arithmetic is exact. All float64 phase samples are scaled to integers by one
    common power of two, and the sums are computed as exact integers. The only
    roundings are the final conversion to float64 and the square root, so every
    oracle value is the correctly rounded result (within about 1 ulp).
- `generate.py` builds the reference data sets. It checks the oracle against
  allantools and against the published tables, then writes the JSON files. Any
  failed check aborts the run with a non-zero exit before any file is written.

## Running

```
make golden
```

This builds the image from `Dockerfile` and runs
`python tools/stats-oracle/generate.py` with the repository mounted at `/w`.

- **Base image:** `python:3.12.15-slim`, pinned by its manifest-list digest
  `sha256:a0f57064cbdcd6285fa45f51237ab0b35ea8ebaed06a1f5973e89e19dfb86704`.
  - The image was created on 2026-10-21, more than two weeks before 2026-11-24.
  - The tag has not been rebuilt since 3.12.16 replaced it.
  - The `Dockerfile` passes the full reference into the image as
    `STATS_ORACLE_BASE_IMAGE`. Every golden file records it.
- **Platform:** pinned to `linux/amd64`.
  - On arm64 the noise series and every estimator value come out identical.
  - Values that depend on libm or LAPACK do not: `chi2.ppf` and the
    noise-identification `delta` (a numpy polyfit). They differ in the last ulp.
  - Pinning the platform keeps the files byte-identical on every host.
- **Determinism:** running `make golden` twice produces byte-identical files. Check it
  with `git diff --exit-code internal/stats/testdata/golden`.

### Pinned versions (`requirements.txt`)

| Package | Version | Released |
|---|---|---|
| allantools | 2024.6 | 2024-07-04 |
| numpy | 2.4.6 | 2026-05-18 |
| scipy | 1.17.1 | 2026-02-23 |

- allantools declares matplotlib, pytest, sphinx and more as install requirements. It
  needs only numpy and scipy at run time.
- All three packages are therefore installed with `--no-deps` from wheels only, and
  nothing unpinned enters the image.
- The install uses `--require-hashes`. `requirements.txt` carries the PyPI sha256
  of each wheel:
  - the cp312 manylinux wheels for x86_64, which `make golden` uses;
  - the cp312 manylinux wheels for aarch64, for native runs;
  - the pure-Python allantools wheel.

## Checks performed by `generate.py`

The run aborts on the first failure.

**(a) LCG (SP 1065 eq. 73, p. 108).**
- n_{i+1} = 16807·n_i mod 2147483647, seed 1234567890.
- The generator must give n1 = 395529916, n2 = 1209410747 and n3 = 633705974.
- Normalised n0 must equal 0.5748904732.

**(b) Published tables.** At each published point the oracle and allantools must both
equal the printed value.
- The comparison formats each value to the printed significant figures: `%.6e` for
  Table 31 and `%.7g` for Table 30.
- Each value must also lie within 5e-7 relative of the printed value.
- Oracle and allantools must agree with each other to 1e-12.

| Set | Statistics | Points |
|---|---|---|
| Table 31, 1000-point set (τ0 = 1 s) | OADEV, MDEV, TDEV | AF 1, 10, 100 |
| Table 30, 9-point set | OADEV, MDEV, TDEV | AF 1, 2 |

**(c) Oracle vs allantools on gap-free series.**
- Applies to the 1000-point set (τ0 = 1 s and 64 s), the 9-point set and the four
  noise series.
- Every τ point of the τ list below, for OADEV, MDEV, TDEV and MTIE, must agree to 1e-12 relative,
  with equal term counts.
- Exception: `ALLANTOOLS_RECURSION_POINTS` in `generate.py`, which is
  `noise_rwfm` MDEV and TDEV at m = 1 and 2.
  - At these points allantools' running-sum recursion for the eq. 14 inner sums
    accumulates rounding error of about 2.5e-12.
  - The random-walk FM phase is about 1e5 times larger than its second differences,
    which is what lets the error build up.
  - **Proof, asserted on every run:** each listed point is recomputed in exact
    rational arithmetic, written separately from `oracle.py`:
    - `fractions.Fraction` of each float64 phase value (exact);
    - exact sums and division;
    - square root taken last, with 40-digit `decimal`.
  - The oracle must be within 1e-15 of that exact value. Measured: 4.9e-17,
    1.9e-17, 4.2e-17 and 7.3e-19.
  - allantools must be more than 1e-12 away from it, so an entry fails once it is
    no longer needed. Measured: 2.460e-12 at m = 1 and 1.424e-12 at m = 2.
  - A direct float64 evaluation of eq. 14 without the recursion must also match
    the oracle to 1e-14. This places the error in allantools' recursion.
  - allantools must then be within 1e-11 at these points.
- The τ0 = 64 s copy of the 1000-point set must give OADEV and MDEV equal to the
  τ0 = 1 s values, and TDEV and MTIE equal to 64 times them (1e-12).

**(d) Gapped series.**
- On every gapped case, oracle OADEV must equal allantools `gradev` `dev` to 1e-12
  relative, and the term count must equal gradev's `ns` exactly.
- gradev drops points with ns ≤ 1. Where it drops one, the oracle count must also
  be ≤ 1.

**(e) Greenhall & Riley PTTI 2003 §4 example.**
- The example is OADEV, white FM (α = 0), N = 1025.
- `allantools.ci.edf_greenhall` must reproduce the printed edf at the printed
  decimal places.
- Where the paper's case 2 (J ≤ J_max) applies, a separate pure-Python transcription
  of eq. 7–10 and 13 in `generate.py` must agree with allantools to 1e-12.
- Exception: `GREENHALL_KNOWN_DISCREPANCIES`, which is m = 4 (one unit in the
  last printed digit).
  - Greenhall & Riley, PTTI 2003, §4, printed p. 274 (NASA NTRS 20050061319,
    PDF p. 9): printed 314. The paper's own algorithm, allantools and an
    independent transcription give 313.47 (313.474867).
  - For this point the check is one unit in the last printed digit.
  - The check also requires that the value does **not** round to the printed one.
    If it ever does, the run fails and asks for the entry to be removed.
  - The Go tests against this table carry the same exception.
- **"Old edf" row (asserted).** The paper's "old edf" row for τ/τ0 = 1, 2, 4, 8 is
  682, 584, 354, 186.3.
  - The independent transcription with m′ = ∞ gives 682.2223, 583.9188, 354.4058
  and 186.2933, and must match the row at its printed digits.
  - m′ = ∞ means the phase is modelled with a pure f^(α−2) spectrum. M, J and L
    still come from the actual F = m.
  - This confirms how the case 2 formula has been read.
- **r = d+1 boundary (asserted).** No EDF golden entry and no example point may
  sit exactly on r = M/S = d+1.
  - At that boundary allantools (`r > d+1`) and the paper (`r ≥ d+1`) pick different
    branches.
  - The assertion means a future change of N or m cannot plant a disagreement
    silently.
- **SP 1065 1000-point set at m = 10, N = 1001 (white FM).**
  - `autocorr_noise_id` must return α = 0.
  - Greenhall edf must equal 135.07 (OADEV) and 94.634 (MDEV) at those digits.
  - The full-precision values are stored.

Both exception lists (`ALLANTOOLS_RECURSION_POINTS` and
`GREENHALL_KNOWN_DISCREPANCIES`) are self-invalidating: a listed point that would
pass the strict check fails the run. Removing an entry restores the strict check.

## Golden files

Location: `internal/stats/testdata/golden/`.

### Common conventions

- **Units:** phase is in seconds. τ and τ0 are in seconds. OADEV and MDEV are
  dimensionless. TDEV and MTIE are in seconds.
- **τ0:** each series file carries its own `tau0`, and τ = m·τ0.
- **Missing samples:** a missing phase sample (NaN) is written as JSON `null`.
- **Float precision:** floats are written with Python `repr`, the shortest decimal
  that round-trips to the same float64 (at most 17 significant digits). Parsing them
  gives back the exact float64 values.
- **Field order:** fields appear in a fixed order.
- **`environment`:** every file carries an `environment` object with these fields:
  - `python`, `numpy`, `scipy` and `allantools`: the versions used;
  - `platform`, for example `linux/x86_64`;
  - `base_image`: the full base image reference including its digest.
- **`schema`:** every file has `"schema": "ticktrace-stats-golden/1"` and a `kind`.

### τ list

- `results` holds octave m = 2^k:
  - for OADEV, MDEV and TDEV, m ≤ N/4;
  - for MTIE, m ≤ N/2.
- N is the series length, NaNs included. It is the number of grid points.
- Every τ point in that range is present.
- `suppressed` is true when the valid-term count `n` is below 10. In that case the
  service must not report the point.
- `oracle` is still given whenever n ≥ 1. It is `null` when n = 0.

### Point object (inside `results.<estimator>[]`)

| Field | Meaning |
|---|---|
| `m` | averaging factor (int) |
| `tau` | m·τ0, seconds |
| `n` | valid-term count. Gap-free: OADEV N−2m, MDEV/TDEV N−3m+1, MTIE N−m windows. Gapped: terms that touch no NaN. |
| `suppressed` | `n < 10` |
| `oracle` | exact oracle value (correctly rounded float64), or `null` if n = 0. **This is the value Go is checked against.** |
| `allantools` | (gap-free files) allantools 2024.6 `oadev`/`mdev`/`tdev`/`mtie` value |
| `gradev`, `gradev_n` | (gapped files, `oadev` only) allantools `gradev` dev and ns. Both are `null` where gradev dropped the point (ns ≤ 1). gradev's confidence bounds are broken in 2024.6 and are not stored. |

`results` has the keys `oadev`, `mdev`, `tdev` and `mtie`.

### Files

| File | `kind` | Content |
|---|---|---|
| `sp1065_1000pt_tau0_1.json` | `sp1065_1000pt` | Holds `frequency` (the 1000 values n_i/2147483647) and `phase` (1001 points: x0 = 0, x_{i+1} = x_i + y_i·τ0), with τ0 = 1 s. `published` gives Table 31 per estimator: rows `{m, tau, n, published (string as printed), oracle, allantools}` at AF 1, 10 and 100. `noise_id_m10` holds the noise ID at m = 10 (α = 0). `results` covers the τ list. |
| `sp1065_1000pt_tau0_64.json` | `sp1065_1000pt` | The same frequency data integrated with τ0 = 64 s, for τ-scaling tests. Has no `published` block. |
| `sp1065_9pt.json` | `sp1065_9pt` | The Table 29/30 frequency data, as 10 phase points with τ0 = 1 s. `published` gives Table 30 at AF 1 and 2. `results` covers the τ list (all points `suppressed`, since n < 10). |
| `noise_{wpm,fpm,wfm,rwfm}.json` | `noise` | N = 4097, τ0 = 64 s. Fields: `generator` `{numpy_random_seed, scale_s}`, `phase`, `results`, `allantools_recursion_points` (the points excluded from the strict check (c)) and `noise_id`. |
| `gapped_{wpm,fpm,wfm,rwfm}_{single,block,random5}.json` | `gapped` | The matching noise series with NaNs inserted. Fields: `nan_indices`, `nan_count`, `phase` (nulls at the gaps) and `results` (oracle with counts, plus gradev for OADEV). |
| `edf_greenhall.json` | `edf_greenhall` | See below. |
| `chi2_ppf.json` | `chi2_ppf` | See below. |

#### Noise generators

Each generator is seeded with `numpy.random.seed(seed)` immediately before it runs.

| Series | Generator | Seed | Scale |
|---|---|---|---|
| `wpm` | `allantools.noise.white(4097)` | 1001 | 1e-6 s |
| `fpm` | `allantools.noise.pink(4097)` (Voss-McCartney approximation, depth 80) | 1002 | 1e-6 s |
| `wfm` | `allantools.noise.brown(4097)`, a random-walk phase | 1003 | 1e-7 s |
| `rwfm` | `numpy.cumsum(allantools.noise.brown(4097))`, a random-walk frequency integrated to phase | 1004 | 1e-9 s |

Golden tests read the stored `phase` and never regenerate the series.

#### Gap patterns

| Pattern | NaN positions |
|---|---|
| `single` | indices 0, 777, 2048, 3333, 4096 (both ends included) |
| `block` | indices 1500..1755 (256 samples) |
| `random5` | 205 indices (5 %) from `numpy.random.default_rng(20261124).choice(4097, 205, replace=False)` |

#### `noise_id` entries (noise files)

- These are the output of `allantools.ci.autocorr_noise_id(phase, m, "phase", dmin=0, dmax=2)` for the m list of the τ list (m ≤ N/4).
- That function decimates the phase by m and removes a quadratic before running the lag-1 algorithm.
- Each entry is `{m, tau, points, alpha_int, alpha, d, delta}`:
  - `points` is the decimated length.
  - `delta` is δ = r1/(1+r1). allantools names it `rho`.
- When fewer than 30 decimated points remain, allantools raises. The entry is then `{m, tau, points, skipped}`.
- **`alpha_int` is raw and unclamped.** It is allantools' −round(2δ) − 2d + 2. For
  example, `rwfm` gives −3 at m = 32 and 64.
- **Note:** Go's `TestNoiseIDGolden` compares the raw, pre-clamp α with these
  values. The clamp to [−2, 2] (required by Greenhall with d = 2) is applied
  afterwards, and only when the CI is computed.
- `sp1065_1000pt_tau0_1.json` also carries `noise_id_m10`, with the same fields, for
  the 1000-point set at m = 10. Its expected α is 0 (white FM), and that is asserted.

#### `edf_greenhall.json`

- **`greenhall_2003_example`:** rows `{m, N, alpha, published, allantools, independent_case21, known_discrepancy}`, from check (e). `independent_case21` is `null` where case 2 with J ≤ J_max does not apply.
- **`greenhall_2003_old_edf`:** rows `{m, N, alpha, published, independent_case21_mprime_inf}` for the paper's "old edf" row (asserted, see check (e)).
- **`sp1065_1000pt_m10`:** OADEV and MDEV Greenhall edf for N = 1001, m = 10, α = 0. Rows `{estimator, alpha, d, m, N, overlapping, modified, expected_digits, edf, source}`.
  - `expected_digits` is 135.07 or 94.634. They are asserted at those digits.
  - `edf` is the full-precision allantools value.
- **`entries`:** `{estimator, alpha, d, m, N, overlapping, modified, source, edf}`.
  - `source` is `"allantools reference"`. Only the α = 0, N = 1025 §4 example and its "old edf" row are published values.
  - Everything else is allantools 2024.6 output. It agrees with the paper's algorithm except where the paper and allantools differ (the case 4 K ≤ d gap and the `r > d+1` branch condition).
  - No entry lies on r = d+1, and that is asserted.
  - `estimator` `oadev` uses overlapping=True, modified=False (F = m, S = m).
  - `estimator` `mdev` uses overlapping=True, modified=True (F = 1, S = m). TDEV uses the MDEV edf.
  - α ∈ {2, 1, 0, −1, −2}, d = 2, N ∈ {65, 1025, 4097}.
  - m = 2^k for every k with N ≥ L = m/F + 2m. This is a superset of the τ-list range.
- **`skipped`:** the same keys plus `reason`, for combinations where allantools raises `NotImplementedError`.
  - These are OADEV with α = 2 at the largest m for each N: Greenhall case 4 with K ≤ d, which allantools does not implement.
  - The Go implementation must cover these from the paper.

#### `chi2_ppf.json`

- `q` = [q_lo, q_hi], with q_lo = (1 − erf(1/√2))/2 and q_hi = 1 − q_lo. These are allantools' `ONE_SIGMA_CI` tails, used in SP 1065 eq. 45.
- `confidence_level` = erf(1/√2).
- `entries` are `{q, nu, ppf}` from `scipy.stats.chi2.ppf(q, nu)`, for ν ∈ {1, 1.5, 2, 3.7, 10, 94.634, 135.07, 801}.

### Tolerances for Go tests

| Comparison | Tolerance |
|---|---|
| Table 31 / Table 30 `published` | 5e-7 relative (the published 7 significant figures) |
| Greenhall §4 example | its printed digits; m = 4: printed 314, but the paper's own algorithm, allantools and an independent transcription give 313.47, so one unit in the last digit (PTTI 2003 p. 274) |
| Every other golden value (`oracle`, `gradev`, `edf`, `ppf`, `alpha`) | 1e-9 relative |
| Term counts, `alpha_int`, `d`, `suppressed` | exact |
