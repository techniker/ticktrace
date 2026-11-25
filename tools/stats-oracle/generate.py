"""Generate the pinned golden files for internal/stats.

Run only through `make golden` (pinned Docker image). Every check below is an
assertion: any failure aborts the run before or while files are written, and
the process exits non-zero. The schema of every file is documented in
tools/stats-oracle/README.md.

References:
  SP 1065  NIST SP 1065 (Riley 2008): eq. 11, 14, 15, 35; Tables 29-31; eq. 73.
  GR 2003  Greenhall & Riley, PTTI 2003, "Uncertainty of stability variances
           based on finite differences", eq. 7-13 and the section 4 example.
"""

import contextlib
import decimal
import io
import json
import math
import os
import platform
import sys
import warnings
from fractions import Fraction

import numpy as np
import scipy
import scipy.special
import scipy.stats
import allantools
import allantools.ci
import allantools.noise

import oracle

REPO = os.path.abspath(os.path.join(os.path.dirname(__file__), "..", ".."))
OUT = os.path.join(REPO, "internal", "stats", "testdata", "golden")
SCHEMA = "ticktrace-stats-golden/1"

# The tau list: octave m = 2^k up to these stop ratios.
STOP_RATIO_DEV = 4    # OADEV, MDEV, TDEV: m <= N/4
STOP_RATIO_MTIE = 2   # MTIE: m <= N/2
MIN_TERMS = 10        # a tau point with fewer valid terms is suppressed

REL_ORACLE_VS_ALLANTOOLS = 1e-12
REL_TABLE = 5e-7      # published 7 significant figures

LOG = []


def log(msg):
    LOG.append(msg)
    print(msg, flush=True)


def check(cond, msg):
    if not cond:
        print("ASSERTION FAILED: " + msg, file=sys.stderr, flush=True)
        sys.exit(1)


def rel(a, b):
    if a == b:
        return 0.0
    return abs(a - b) / abs(b)


def octave_ms(N, ratio):
    """The tau list: m = 2^k, m <= N/ratio."""
    ms = []
    m = 1
    while m * ratio <= N:
        ms.append(m)
        m *= 2
    return ms


def jnum(v):
    """Python float for JSON; NaN becomes null."""
    if v is None:
        return None
    v = float(v)
    if math.isnan(v):
        return None
    return v


def write_json(name, obj):
    path = os.path.join(OUT, name)
    text = json.dumps(obj, indent=1, allow_nan=False, ensure_ascii=True)
    with open(path, "w", encoding="ascii", newline="\n") as f:
        f.write(text + "\n")
    log("wrote %s (%d bytes)" % (os.path.relpath(path, REPO), len(text) + 1))


def integrate(freq, tau0):
    """Fractional frequency -> phase (s): x0 = 0, x[i+1] = x[i] + y[i] tau0."""
    x = [0.0]
    for y in freq:
        x.append(x[-1] + float(y) * tau0)
    return x


# --------------------------------------------------------------------------
# allantools wrappers (gap-free comparison and gradev)

def at_call(fn, x, tau0, ms):
    taus = np.array([m * tau0 for m in ms], dtype=float)
    t, dev, _err, ns = fn(np.array(x, dtype=float), rate=1.0 / tau0,
                          data_type="phase", taus=taus)
    out = {}
    for ti, di, ni in zip(t, dev, ns):
        out[int(round(ti / tau0))] = (float(di), int(ni))
    return out


def at_gradev(x, tau0, ms):
    """gradev dev and ns per m. Its confidence bounds are unusable in 2024.6
    (arguments swapped in the confidence_interval call) and are discarded.
    allantools drops points with ns <= 1 and raises when none remain."""
    taus = np.array([m * tau0 for m in ms], dtype=float)
    with warnings.catch_warnings(), contextlib.redirect_stdout(io.StringIO()):
        warnings.simplefilter("ignore")
        try:
            t, dev, _err, ns = allantools.gradev(
                np.array(x, dtype=float), rate=1.0 / tau0,
                data_type="phase", taus=taus)
        except UserWarning:
            return {}
    return {int(round(ti / tau0)): (float(di), int(ni))
            for ti, di, ni in zip(t, dev, ns)}


# --------------------------------------------------------------------------
# Result blocks

ESTIMATORS = {
    "oadev": (oracle.oadev, allantools.oadev, STOP_RATIO_DEV),
    "mdev": (oracle.mdev, allantools.mdev, STOP_RATIO_DEV),
    "tdev": (oracle.tdev, allantools.tdev, STOP_RATIO_DEV),
    "mtie": (oracle.mtie, allantools.mtie, STOP_RATIO_MTIE),
}


def oracle_value(name, x, m, tau0):
    return ESTIMATORS[name][0](x, m, tau0)


# Points where allantools 2024.6 misses the exact value by more than
# REL_ORACLE_VS_ALLANTOOLS. allantools.mdev evaluates the inner sums of
# eq. 14 with a running recursion (v += x[j+3m] - 3x[j+2m] + 3x[j+m] - x[j],
# after leapsecond.com adev_lib.c), which accumulates rounding error along j.
# On the random-walk FM series the phase values are about 1e5 times larger
# than the second differences, and that error reaches about 2.5e-12. The
# oracle is exact; for each listed point the generator also requires that a
# direct float64 evaluation of eq. 14 without the recursion agrees with the
# oracle to 1e-14, which places the error in the recursion. allantools must
# then lie within REL_ALLANTOOLS_RECURSION of the oracle. tdev is
# taus*mdev/sqrt(3) in allantools and inherits the same error. Any point not
# listed still has to meet the strict bound.
# Proof per listed point: the estimator is recomputed in exact rational
# arithmetic (fractions.Fraction of each float64, square root last at 40
# digits, independent of oracle.py). The oracle must be within 1e-15 of that
# value and allantools must be more than 1e-12 away from it, so the list
# fails if an entry stops being needed.
ALLANTOOLS_RECURSION_POINTS = {
    ("noise_rwfm", "mdev", 1), ("noise_rwfm", "mdev", 2),
    ("noise_rwfm", "tdev", 1), ("noise_rwfm", "tdev", 2),
}
REL_ALLANTOOLS_RECURSION = 1e-11


def fraction_reference(name, x, m, tau0):
    """Eq. 14 (mdev) or eq. 15 (tdev) in exact rational arithmetic, written
    separately from oracle.py: Fraction(v) of each float64 phase value (exact),
    exact sums and division, square root taken last with 40 significant
    decimal digits. Returns a Decimal."""
    X = [Fraction(float(v)) for v in x]
    N = len(X)
    tau = Fraction(m) * Fraction(tau0)
    outer = Fraction(0)
    n = 0
    for j in range(N - 3 * m + 1):
        inner = Fraction(0)
        for i in range(j, j + m):
            inner += X[i + 2 * m] - 2 * X[i + m] + X[i]
        outer += inner * inner
        n += 1
    var = outer / (2 * m * m * tau * tau * n)
    if name == "tdev":
        var = tau * tau / 3 * var
    ctx = decimal.Context(prec=40)
    return ctx.sqrt(ctx.divide(decimal.Decimal(var.numerator),
                               decimal.Decimal(var.denominator)))


def rel_exact(v, ref):
    """|v - ref| / ref with v a float64 (converted exactly) and ref a Decimal."""
    ctx = decimal.Context(prec=40)
    return float(ctx.divide(abs(ctx.subtract(decimal.Decimal(v), ref)), ref))


def direct_float_mdev(x, m, tau0):
    """Eq. 14 in float64 without the running recursion: each inner sum is
    summed afresh (math.fsum) from float64 second differences."""
    N = len(x)
    tau = m * tau0
    outer = []
    for j in range(N - 3 * m + 1):
        inner = math.fsum(x[i + 2 * m] - 2.0 * x[i + m] + x[i] for i in range(j, j + m))
        outer.append(inner * inner)
    return math.sqrt(math.fsum(outer) / (2.0 * m * m * tau * tau * len(outer)))


def gapfree_results(label, x, tau0):
    """Oracle and allantools at the tau list; asserts agreement (check c)."""
    N = len(x)
    results = {}
    worst = 0.0
    for name, (_ofn, atfn, ratio) in ESTIMATORS.items():
        ms = octave_ms(N, ratio)
        at = at_call(atfn, x, tau0, ms)
        pts = []
        for m in ms:
            v, n = oracle_value(name, x, m, tau0)
            check(m in at, "%s %s m=%d missing from allantools" % (label, name, m))
            av, an = at[m]
            check(an == n, "%s %s m=%d term count oracle %d allantools %d"
                  % (label, name, m, n, an))
            r = rel(v, av)
            if (label, name, m) in ALLANTOOLS_RECURSION_POINTS:
                ref = fraction_reference(name, x, m, tau0)
                ro, ra = rel_exact(v, ref), rel_exact(av, ref)
                check(ro <= 1e-15, "%s %s m=%d oracle vs exact Fraction reference rel %.3e"
                      % (label, name, m, ro))
                check(ra > REL_ORACLE_VS_ALLANTOOLS,
                      "%s %s m=%d listed as an allantools exception but allantools is "
                      "within %.0e of the exact value (rel %.3e); remove it from the list"
                      % (label, name, m, REL_ORACLE_VS_ALLANTOOLS, ra))
                log("  (c) %s %s m=%d: exact Fraction reference %s; oracle rel %.3e, "
                    "allantools rel %.3e"
                    % (label, name, m, format(ref, ".20e"), ro, ra))
                md, _ = oracle.mdev(x, m, tau0)
                rd = rel(direct_float_mdev(x, m, tau0), md)
                check(rd <= 1e-14, "%s %s m=%d direct float64 eq. 14 vs oracle rel %.3e"
                      % (label, name, m, rd))
                check(r <= REL_ALLANTOOLS_RECURSION,
                      "%s %s m=%d oracle %r allantools %r rel %.3e"
                      % (label, name, m, v, av, r))
                log("  (c) %s %s m=%d: allantools recursion error rel %.3e "
                    "(direct float64 eq. 14 vs exact oracle rel %.1e) KNOWN"
                    % (label, name, m, r, rd))
            else:
                worst = max(worst, r)
                check(r <= REL_ORACLE_VS_ALLANTOOLS,
                      "%s %s m=%d oracle %r allantools %r rel %.3e"
                      % (label, name, m, v, av, r))
            pts.append({"m": m, "tau": m * tau0, "n": n,
                        "suppressed": n < MIN_TERMS,
                        "oracle": jnum(v), "allantools": jnum(av)})
        results[name] = pts
    log("  (c) %s: oracle == allantools on %s, worst rel %.3e (excluding KNOWN), counts equal"
        % (label, ", ".join(results), worst))
    return results, worst


def gapped_results(label, x, tau0):
    """Oracle with term counts; OADEV also gradev (check d)."""
    N = len(x)
    results = {}
    ms_dev = octave_ms(N, STOP_RATIO_DEV)
    gr = at_gradev(x, tau0, ms_dev)
    worst = 0.0
    for name, (_ofn, _atfn, ratio) in ESTIMATORS.items():
        pts = []
        for m in octave_ms(N, ratio):
            v, n = oracle_value(name, x, m, tau0)
            p = {"m": m, "tau": m * tau0, "n": n, "suppressed": n < MIN_TERMS,
                 "oracle": jnum(v)}
            if name == "oadev":
                if m in gr:
                    gv, gn = gr[m]
                    check(gn == n, "%s gradev m=%d ns %d oracle n %d"
                          % (label, m, gn, n))
                    r = rel(v, gv)
                    worst = max(worst, r)
                    check(r <= REL_ORACLE_VS_ALLANTOOLS,
                          "%s gradev m=%d oracle %r gradev %r rel %.3e"
                          % (label, m, v, gv, r))
                    p["gradev"] = jnum(gv)
                    p["gradev_n"] = gn
                else:
                    # gradev drops points with ns <= 1
                    check(n <= 1, "%s gradev dropped m=%d but oracle n=%d"
                          % (label, m, n))
                    p["gradev"] = None
                    p["gradev_n"] = None
            pts.append(p)
        results[name] = pts
    log("  (d) %s: oracle OADEV == gradev dev (worst rel %.3e) and ns at all %d points"
        % (label, worst, len(ms_dev)))
    return results


# --------------------------------------------------------------------------
# (a) + (b): SP 1065 1000-point and 9-point sets

LCG_A = 16807
LCG_M = 2147483647
LCG_SEED = 1234567890

TABLE31 = {  # SP 1065 Table 31, p. 108 (TDEV AF 100 printed "1.253382e-00")
    "oadev": {1: "2.922319e-01", 10: "9.159953e-02", 100: "3.241343e-02"},
    "mdev": {1: "2.922319e-01", 10: "6.172376e-02", 100: "2.170921e-02"},
    "tdev": {1: "1.687202e-01", 10: "3.563623e-01", 100: "1.253382e+00"},
}

NINE_POINT_FREQ = [892, 809, 823, 798, 671, 644, 883, 903, 677]
TABLE30 = {  # SP 1065 Tables 29/30, p. 107
    "oadev": {1: "91.22945", 2: "85.95287"},
    "mdev": {1: "91.22945", 2: "74.78849"},
    "tdev": {1: "52.67135", 2: "86.35831"},
}


def lcg_1000():
    n = LCG_SEED
    vals = [n]
    for _ in range(999):
        n = (LCG_A * n) % LCG_M
        vals.append(n)
    return vals


def published_block(label, x, tau0, table, fmt):
    out = {}
    for name, cols in table.items():
        ofn, atfn, _ = ESTIMATORS[name]
        at = at_call(atfn, x, tau0, sorted(cols))
        rows = []
        for m, pub in sorted(cols.items()):
            v, n = ofn(x, m, tau0)
            av, an = at[m]
            ov_s, av_s = format(v, fmt), format(av, fmt)
            r_o, r_a = rel(v, float(pub)), rel(av, float(pub))
            check(ov_s == pub, "%s %s AF %d oracle %s != published %s"
                  % (label, name, m, ov_s, pub))
            check(av_s == pub, "%s %s AF %d allantools %s != published %s"
                  % (label, name, m, av_s, pub))
            check(r_o <= REL_TABLE and r_a <= REL_TABLE,
                  "%s %s AF %d rel to published oracle %.2e allantools %.2e"
                  % (label, name, m, r_o, r_a))
            check(an == n, "%s %s AF %d counts %d/%d" % (label, name, m, n, an))
            r_oa = rel(v, av)
            check(r_oa <= REL_ORACLE_VS_ALLANTOOLS,
                  "%s %s AF %d oracle vs allantools rel %.3e" % (label, name, m, r_oa))
            log("  (b) %s %-5s AF %3d published %s oracle %.10e allantools %.10e"
                " rel(pub) %.2e oracle/allantools rel %.1e n %d"
                % (label, name, m, pub, v, av, r_o, r_oa, n))
            rows.append({"m": m, "tau": m * tau0, "n": n, "published": pub,
                         "oracle": jnum(v), "allantools": jnum(av)})
        out[name] = rows
    return out


def sp1065_sets():
    log("(a) SP 1065 eq. 73 generator, seed %d" % LCG_SEED)
    ints = lcg_1000()
    for k, want in ((1, 395529916), (2, 1209410747), (3, 633705974)):
        check(ints[k] == want, "LCG n%d = %d, expected %d" % (k, ints[k], want))
        log("  (a) n%d = %d (expected %d) ok" % (k, ints[k], want))
    y0 = ints[0] / LCG_M
    check(format(y0, ".10f") == "0.5748904732", "normalised n0 = %r" % y0)
    log("  (a) normalised n0 = %.10f (SP 1065: 0.5748904732) ok" % y0)
    freq = [v / LCG_M for v in ints]

    files = {}
    base = None
    for tau0 in (1.0, 64.0):
        x = integrate(freq, tau0)
        label = "1000pt/tau0=%g" % tau0
        check(len(x) == 1001, "1000-point phase length %d" % len(x))
        doc = {
            "schema": SCHEMA,
            "kind": "sp1065_1000pt",
            "description": ("NIST SP 1065 section 12.4 1000-point set: LCG eq. 73, "
                            "seed 1234567890, n0..n999 / 2147483647 as fractional "
                            "frequency, integrated to 1001 phase points (x0 = 0) "
                            "with the file's tau0."),
            "tau0": tau0,
            "N": len(x),
            "nan_count": 0,
            "frequency": [float(v) for v in freq],
            "phase": x,
        }
        if tau0 == 1.0:
            doc["published"] = published_block(label, x, tau0, TABLE31, ".6e")
            with contextlib.redirect_stdout(io.StringIO()):
                a_int, a, d, rho = allantools.ci.autocorr_noise_id(
                    np.array(x, dtype=float), 10, data_type="phase", dmin=0, dmax=2)
            check(int(a_int) == 0, "1000-point noise id at m=10: alpha_int %r, expected 0"
                  % a_int)
            log("  1000-point noise id m=10: alpha_int %d (expected 0, white FM), alpha %r"
                % (a_int, float(a)))
            doc["noise_id_m10"] = {"m": 10, "tau": 10 * tau0,
                                   "points": len(x[0:len(x):10]),
                                   "alpha_int": int(a_int), "alpha": float(a),
                                   "d": int(d), "delta": float(rho)}
        res, _ = gapfree_results(label, x, tau0)
        doc["results"] = res
        if tau0 == 1.0:
            base = res
        else:
            # tau0 scaling: OADEV and MDEV unchanged, TDEV and MTIE times 64.
            for name in res:
                f = 1.0 if name in ("oadev", "mdev") else 64.0
                for p64, p1 in zip(res[name], base[name]):
                    check(p64["m"] == p1["m"] and p64["n"] == p1["n"], "tau0 scaling m/n")
                    r = rel(p64["oracle"], f * p1["oracle"])
                    check(r <= 1e-12, "tau0 scaling %s m=%d rel %.3e" % (name, p1["m"], r))
            log("  tau0 = 64 s: OADEV, MDEV equal to tau0 = 1 s; TDEV, MTIE x64 (rel <= 1e-12)")
        files["sp1065_1000pt_tau0_%d.json" % int(tau0)] = doc

    x9 = integrate(NINE_POINT_FREQ, 1.0)
    check(len(x9) == 10, "9-point phase length")
    doc9 = {
        "schema": SCHEMA,
        "kind": "sp1065_9pt",
        "description": ("NIST SP 1065 Tables 29/30 (NBS Monograph 140) 9-point "
                        "frequency set integrated to 10 phase points (x0 = 0), tau0 = 1 s."),
        "tau0": 1.0,
        "N": len(x9),
        "nan_count": 0,
        "frequency": [float(v) for v in NINE_POINT_FREQ],
        "phase": x9,
        "published": published_block("9pt", x9, 1.0, TABLE30, ".7g"),
    }
    res9, _ = gapfree_results("9pt", x9, 1.0)
    doc9["results"] = res9
    files["sp1065_9pt.json"] = doc9
    return files


# --------------------------------------------------------------------------
# Noise series, gapped variants, noise identification

N_NOISE = 4097
TAU0_NOISE = 64.0

# (name, description, seed, scale in s, generator)
NOISE = [
    ("wpm", "white PM: 1e-6 s * allantools.noise.white(4097)", 1001, 1e-6,
     lambda: allantools.noise.white(N_NOISE)),
    ("fpm", "flicker PM: 1e-6 s * allantools.noise.pink(4097) (Voss-McCartney, depth 80)",
     1002, 1e-6, lambda: allantools.noise.pink(N_NOISE)),
    ("wfm", "white FM: 1e-7 s * allantools.noise.brown(4097) (random-walk phase)",
     1003, 1e-7, lambda: allantools.noise.brown(N_NOISE)),
    ("rwfm", "random-walk FM: 1e-9 s * numpy.cumsum(allantools.noise.brown(4097)) "
     "(random-walk frequency integrated to phase)", 1004, 1e-9,
     lambda: np.cumsum(allantools.noise.brown(N_NOISE))),
]

GAP_SINGLE = [0, 777, 2048, 3333, 4096]
GAP_BLOCK = (1500, 256)        # start, length
GAP_RANDOM_SEED = 20261124
GAP_RANDOM_COUNT = round(0.05 * N_NOISE)   # 205


def gap_patterns():
    rng = np.random.default_rng(GAP_RANDOM_SEED)
    rnd = sorted(int(i) for i in rng.choice(N_NOISE, size=GAP_RANDOM_COUNT, replace=False))
    return [
        ("single", "isolated NaNs at indices %s (both ends included)" % GAP_SINGLE,
         list(GAP_SINGLE)),
        ("block", "one contiguous NaN block, indices %d..%d"
         % (GAP_BLOCK[0], GAP_BLOCK[0] + GAP_BLOCK[1] - 1),
         list(range(GAP_BLOCK[0], GAP_BLOCK[0] + GAP_BLOCK[1]))),
        ("random5", "%d NaNs (5 %%) at indices drawn by numpy.random.default_rng(%d)"
         ".choice(%d, %d, replace=False)" % (GAP_RANDOM_COUNT, GAP_RANDOM_SEED,
                                             N_NOISE, GAP_RANDOM_COUNT), rnd),
    ]


def noise_id(x, tau0):
    out = []
    for m in octave_ms(len(x), STOP_RATIO_DEV):
        npts = len(x[0:len(x):m])
        entry = {"m": m, "tau": m * tau0, "points": npts}
        with contextlib.redirect_stdout(io.StringIO()):
            try:
                a_int, a, d, rho = allantools.ci.autocorr_noise_id(
                    np.array(x, dtype=float), m, data_type="phase", dmin=0, dmax=2)
            except NotImplementedError:
                entry["skipped"] = "allantools requires >= 30 decimated points"
                out.append(entry)
                continue
        entry.update({"alpha_int": int(a_int), "alpha": float(a), "d": int(d),
                      "delta": float(rho)})
        out.append(entry)
    return out


def noise_sets():
    files = {}
    for name, desc, seed, scale, gen in NOISE:
        np.random.seed(seed)
        x = [scale * float(v) for v in gen()]
        check(len(x) == N_NOISE, "%s length" % name)
        label = "noise_%s" % name
        res, _ = gapfree_results(label, x, TAU0_NOISE)
        nid = noise_id(x, TAU0_NOISE)
        log("  noise id %s: %s" % (name, ", ".join(
            "m=%d:%s" % (e["m"], e.get("alpha_int", "skip")) for e in nid)))
        files["noise_%s.json" % name] = {
            "schema": SCHEMA,
            "kind": "noise",
            "noise": name,
            "description": desc,
            "generator": {"numpy_random_seed": seed, "scale_s": scale},
            "tau0": TAU0_NOISE,
            "N": N_NOISE,
            "nan_count": 0,
            "phase": x,
            "results": res,
            "allantools_recursion_points": [
                {"estimator": e, "m": m} for (lab, e, m) in sorted(ALLANTOOLS_RECURSION_POINTS)
                if lab == label],
            "noise_id": nid,
        }
        for gname, gdesc, idx in gap_patterns():
            xg = list(x)
            for i in idx:
                xg[i] = math.nan
            glabel = "gapped_%s_%s" % (name, gname)
            gres = gapped_results(glabel, xg, TAU0_NOISE)
            files["gapped_%s_%s.json" % (name, gname)] = {
                "schema": SCHEMA,
                "kind": "gapped",
                "noise": name,
                "gaps": gname,
                "description": "noise_%s.json phase with %s" % (name, gdesc),
                "tau0": TAU0_NOISE,
                "N": N_NOISE,
                "nan_count": len(idx),
                "nan_indices": idx,
                "phase": [jnum(v) for v in xg],
                "results": gres,
            }
    return files


# --------------------------------------------------------------------------
# (e) Greenhall EDF, chi-square quantiles

# GR 2003 section 4 (p. 274): overlapped Allan variance, white FM, N = 1025.
GREENHALL_EXAMPLE = [(1, "801"), (2, "554"), (4, "314"), (8, "170.0"),
                     (16, "88.5"), (32, "44.4"), (64, "21.8"), (128, "9.83"),
                     (256, "4.00"), (512, "1")]

# Published values that the paper's own pseudocode (GR 2003 eq. 7-13, case
# 2.1) does not reproduce at the printed digits. m = 4: the pseudocode gives
# 313.47 (allantools and the independent transcription below agree to 1e-12),
# printed 314. For these points the check is relaxed to one unit in the last
# printed digit and the exact value is pinned by the independent
# transcription instead. Removing an entry restores the strict check.
GREENHALL_KNOWN_DISCREPANCIES = {4}

# GR 2003 section 4 "old edf" row, tau/tau0 = 1, 2, 4, 8.
GREENHALL_OLD_EDF = [(1, "682"), (2, "584"), (4, "354"), (8, "186.3")]


def gr_sw(t, alpha):
    """GR 2003 eq. 7, alpha in {2, 0} only (enough for the example)."""
    if alpha == 2:
        return -abs(t)
    if alpha == 0:
        return abs(t) ** 3
    raise ValueError(alpha)


def gr_sx(t, F, alpha):
    """GR 2003 eq. 8; F = inf uses s_w(t, alpha + 2)."""
    if F == math.inf:
        return gr_sw(t, alpha + 2)
    return F * F * (2 * gr_sw(t, alpha) - gr_sw(t - 1.0 / F, alpha)
                    - gr_sw(t + 1.0 / F, alpha))


def gr_sz_d2(t, F, alpha):
    """GR 2003 eq. 9, d = 2: 6s_x(t) - 4s_x(t+-1) + s_x(t+-2)."""
    return (6 * gr_sx(t, F, alpha) - 4 * (gr_sx(t - 1, F, alpha) + gr_sx(t + 1, F, alpha))
            + gr_sx(t - 2, F, alpha) + gr_sx(t + 2, F, alpha))


def gr_basic_sum_d2(J, M, S, F, alpha):
    """GR 2003 eq. 10."""
    s = gr_sz_d2(0, F, alpha) ** 2 + (1 - J / M) * gr_sz_d2(J / S, F, alpha) ** 2
    s += 2 * math.fsum((1 - j / M) * gr_sz_d2(j / S, F, alpha) ** 2 for j in range(1, J))
    return s


def gr_case21_oadev(alpha, m, N, d=2, jmax=100):
    """GR 2003 sections 3.4 and 3.6 case 2 with J <= Jmax, overlapped (S = m)
    unmodified (F = m) variance. Returns None outside that branch."""
    F, S = m, m
    L = m / F + m * d
    M = 1 + math.floor(S * (N - L) / m)
    J = min(M, (d + 1) * S)
    if J > jmax:
        return None
    mp = m if m * (d + 1) <= jmax else math.inf
    inv = gr_basic_sum_d2(J, M, S, mp, alpha) / (gr_sz_d2(0, mp, alpha) ** 2 * M)
    return 1.0 / inv


def edf_set():
    log("(e) Greenhall PTTI 2003 section 4 example (OADEV, alpha=0, N=1025)")
    example = []
    for m, pub in GREENHALL_EXAMPLE:
        with contextlib.redirect_stdout(io.StringIO()):
            v = float(allantools.ci.edf_greenhall(0, 2, m, 1025, overlapping=True,
                                                  modified=False))
        dec = len(pub.split(".")[1]) if "." in pub else 0
        shown = "%.*f" % (dec, v)
        ind = gr_case21_oadev(0, m, 1025)
        if ind is not None:
            r = rel(v, ind)
            check(r <= 1e-12, "edf m=%d allantools %r independent %r rel %.3e"
                  % (m, v, ind, r))
        if m in GREENHALL_KNOWN_DISCREPANCIES:
            unit = 10.0 ** (-dec)
            check(shown != pub, "edf m=%d now matches the published %s; remove m from "
                  "GREENHALL_KNOWN_DISCREPANCIES" % (m, pub))
            check(abs(v - float(pub)) <= unit,
                  "edf m=%d %r not within one unit of published %s" % (m, v, pub))
            status = "KNOWN DISCREPANCY: rounds to %s, within one last-digit unit" % shown
        else:
            check(shown == pub, "edf m=%d allantools %r -> %s, published %s"
                  % (m, v, shown, pub))
            status = "matches"
        log("  (e) m=%3d published %-6s allantools %.6f independent %s %s"
            % (m, pub, v, "%.6f" % ind if ind is not None else "(not case 2.1)", status))
        Mx = 1 + math.floor(m * (1025 - (1 + 2 * m)) / m)
        check(Fraction(Mx, m) != 3, "example m=%d lies on r == d+1" % m)
        example.append({"m": m, "N": 1025, "alpha": 0, "published": pub,
                        "allantools": v,
                        "independent_case21": jnum(ind),
                        "known_discrepancy": m in GREENHALL_KNOWN_DISCREPANCIES})

    # GR 2003 section 4 "old edf" row: the same case 2 formula with m' = inf
    # (phase modelled with a pure f^(alpha-2) spectrum) must reproduce it.
    old_rows = []
    for m, pub in GREENHALL_OLD_EDF:
        F, S, d, N = math.inf, m, 2, 1025
        M = 1 + math.floor(S * (N - (1 + m * d)) / m)
        J = min(M, (d + 1) * S)
        v = 1.0 / (gr_basic_sum_d2(J, M, S, F, 0) / (gr_sz_d2(0, F, 0) ** 2 * M))
        dec = len(pub.split(".")[1]) if "." in pub else 0
        shown = "%.*f" % (dec, v)
        check(shown == pub, "old edf m=%d m'=inf gives %r -> %s, published %s"
              % (m, v, shown, pub))
        log("  (e) old edf m=%d published %s, m'=inf transcription %.4f matches"
            % (m, pub, v))
        old_rows.append({"m": m, "N": 1025, "alpha": 0, "published": pub,
                         "independent_case21_mprime_inf": v})

    # SP 1065 1000-point set at m = 10 (N = 1001, white FM, alpha = 0):
    # Greenhall edf values used by the CI tests.
    sp_rows = []
    for est, overlapping, modified, pub in (("oadev", True, False, "135.07"),
                                            ("mdev", True, True, "94.634")):
        with contextlib.redirect_stdout(io.StringIO()):
            v = float(allantools.ci.edf_greenhall(0, 2, 10, 1001, overlapping=overlapping,
                                                  modified=modified))
        dec = len(pub.split(".")[1])
        check("%.*f" % (dec, v) == pub, "1000-point %s edf %r, expected %s" % (est, v, pub))
        log("  1000-point m=10 %s Greenhall edf %r (expected %s) ok" % (est, v, pub))
        sp_rows.append({"estimator": est, "alpha": 0, "d": 2, "m": 10, "N": 1001,
                        "overlapping": overlapping, "modified": modified,
                        "expected_digits": pub, "edf": v,
                        "source": "allantools reference"})

    entries, skipped = [], []
    for N in (65, 1025, 4097):
        for est, overlapping, modified in (("oadev", True, False), ("mdev", True, True)):
            for alpha in (2, 1, 0, -1, -2):
                m = 1
                while True:
                    F = 1 if modified else m
                    L = m / F + 2 * m
                    if N < L:
                        break
                    base = {"estimator": est, "alpha": alpha, "d": 2, "m": m, "N": N,
                            "overlapping": overlapping, "modified": modified,
                            "source": "allantools reference"}
                    # allantools branches on r > d+1 where the paper has
                    # r >= d+1; no golden entry may sit on r == d+1.
                    S = m
                    M = 1 + math.floor(S * (N - L) / m)
                    check(Fraction(M, S) != 3, "edf entry %s alpha=%d m=%d N=%d lies on "
                          "r == d+1, where allantools and the paper differ"
                          % (est, alpha, m, N))
                    with contextlib.redirect_stdout(io.StringIO()):
                        try:
                            v = allantools.ci.edf_greenhall(alpha, 2, m, N,
                                                            overlapping=overlapping,
                                                            modified=modified)
                        except NotImplementedError:
                            skipped.append(dict(base, reason="allantools raises "
                                                "NotImplementedError"))
                            m *= 2
                            continue
                    entries.append(dict(base, edf=float(v)))
                    m *= 2
    log("  edf_greenhall: %d values, %d skipped (allantools raises)"
        % (len(entries), len(skipped)))
    return {
        "schema": SCHEMA,
        "kind": "edf_greenhall",
        "description": ("allantools.ci.edf_greenhall(alpha, d=2, m, N, overlapping, "
                        "modified). oadev: overlapping=True, modified=False "
                        "(F=m, S=m). mdev/tdev: overlapping=True, modified=True "
                        "(F=1, S=m). m = 2^k while N >= L = m/F + 2m."),
        "greenhall_2003_example": example,
        "greenhall_2003_old_edf": old_rows,
        "sp1065_1000pt_m10": sp_rows,
        "entries": entries,
        "skipped": skipped,
    }


CHI2_NU = [1, 1.5, 2, 3.7, 10, 94.634, 135.07, 801]


def chi2_set():
    ci = float(scipy.special.erf(1.0 / math.sqrt(2.0)))
    q_lo = (1.0 - ci) / 2.0
    q_hi = 1.0 - q_lo
    check(format(q_lo, ".6f") == "0.158655", "q_lo %r" % q_lo)
    entries = []
    for q in (q_lo, q_hi):
        for nu in CHI2_NU:
            entries.append({"q": q, "nu": float(nu),
                            "ppf": float(scipy.stats.chi2.ppf(q, nu))})
    log("chi2.ppf: %d values, q = %r and %r" % (len(entries), q_lo, q_hi))
    return {
        "schema": SCHEMA,
        "kind": "chi2_ppf",
        "description": ("scipy.stats.chi2.ppf(q, nu). q_lo = (1 - erf(1/sqrt(2)))/2, "
                        "q_hi = 1 - q_lo (allantools ONE_SIGMA_CI tails; SP 1065 eq. 45)."),
        "confidence_level": ci,
        "q": [q_lo, q_hi],
        "entries": entries,
    }


# --------------------------------------------------------------------------

def main():
    log("environment: python %s, numpy %s, scipy %s, allantools %s, %s"
        % (platform.python_version(), np.__version__, scipy.__version__,
           allantools.__version__, platform.machine()))
    files = {}
    files.update(sp1065_sets())
    files.update(noise_sets())
    files["edf_greenhall.json"] = edf_set()
    files["chi2_ppf.json"] = chi2_set()

    # All assertions passed: replace the golden set atomically enough for a
    # generator (remove stale files, then write).
    os.makedirs(OUT, exist_ok=True)
    for f in sorted(os.listdir(OUT)):
        if f.endswith(".json"):
            os.remove(os.path.join(OUT, f))
    env = {"python": platform.python_version(), "numpy": np.__version__,
           "scipy": scipy.__version__, "allantools": allantools.__version__,
           "platform": "%s/%s" % (platform.system().lower(), platform.machine()),
           "base_image": os.environ.get("STATS_ORACLE_BASE_IMAGE")}
    check(env["base_image"], "STATS_ORACLE_BASE_IMAGE not set; run through make golden")
    for name in sorted(files):
        doc = files[name]
        doc["environment"] = env
        write_json(name, doc)
    log("all assertions passed")


if __name__ == "__main__":
    main()
