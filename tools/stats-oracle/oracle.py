"""Definitional reference implementation of the TickTrace stability estimators.

Direct, deliberately unoptimised transcription of the phase-data sum formulas in
NIST SP 1065 (W.J. Riley, Handbook of Frequency Stability Analysis, 2008):

    OADEV  eq. (11), p. 16
    MDEV   eq. (14), p. 17   (denominator 2 m^2 tau^2 (N-3m+1))
    TDEV   eq. (15), p. 18   (sigma_x^2 = tau^2/3 * Mod sigma_y^2; identical to
                              ITU-T G.810 section 4.5.17)
    MTIE   eq. (35), p. 33   (inclusive windows k..k+n of n+1 samples; identical
                              to ITU-T G.810 section 4.5.15)

Input is phase x in seconds on a regular grid of spacing tau0 seconds, with NaN
for missing samples. tau = m * tau0.

Gap rule (a TickTrace choice, not taken from SP 1065): a term is
skipped when any phase sample it touches is NaN, and each estimator divides by
its count of valid terms instead of the gap-free count. A term is

    OADEV  one second difference x[i+2m] - 2x[i+m] + x[i]  (touches i, i+m, i+2m)
    MDEV   one inner sum over i = j..j+m-1 of second differences
           (touches every sample j..j+3m-1)
    TDEV   same terms as MDEV
    MTIE   one window x[k..k+n] (touches every sample in it)

On gap-free data the valid-term counts are N-2m, N-3m+1 and N-n, and the
formulas reduce exactly to SP 1065. Every function returns (value, count);
value is None when count is 0.

Arithmetic is exact. Every float64 phase sample is a dyadic rational, so all
samples are scaled by one common power of two to Python integers; differences,
inner sums, squares and outer sums are then exact integers, and the variance is
an exact fraction. The only roundings are the final conversion of that fraction
to the nearest float64 and the square root (together at most about one ulp).
The oracle therefore has no summation or cancellation error of its own: on
long, smooth series (random-walk FM) the second differences are many orders of
magnitude smaller than the phase values, and any float64 evaluation of the sums
loses digits there.

This module must not import allantools: it is the independent check on it.
"""

import math
from fractions import Fraction


def _exact_ints(x):
    """Scale phase samples to exact integers.

    Returns (X, K) with X[i] = x[i] * 2**K exactly (an int), or None where
    x[i] is NaN. K is the smallest non-negative integer making every finite
    sample integral.
    """
    fr = []
    K = 0
    for v in x:
        v = float(v)
        if math.isnan(v):
            fr.append(None)
            continue
        if math.isinf(v):
            raise ValueError("infinite phase sample")
        f = Fraction(v)  # exact; denominator is a power of two
        fr.append(f)
        K = max(K, f.denominator.bit_length() - 1)
    scale = 1 << K
    X = [None if f is None else (f.numerator * (scale // f.denominator)) for f in fr]
    return X, K


def _second_difference(X, i, m):
    """X[i+2m] - 2X[i+m] + X[i], 0-based (SP 1065 uses 1-based i)."""
    return X[i + 2 * m] - 2 * X[i + m] + X[i]


def oadev(x, m, tau0):
    """Overlapping Allan deviation, SP 1065 eq. (11), with the gap skip rule.

    sigma_y^2(tau) = 1 / (2 n tau^2) * sum over valid i of
                     [x(i+2m) - 2x(i+m) + x(i)]^2,  i = 1..N-2m
    where n is the number of valid terms (N-2m without gaps).
    """
    X, K = _exact_ints(x)
    N = len(X)
    total = 0
    n = 0
    for i in range(0, N - 2 * m):  # SP 1065: i = 1 .. N-2m
        if X[i] is None or X[i + m] is None or X[i + 2 * m] is None:
            continue
        d = _second_difference(X, i, m)
        total += d * d
        n += 1
    if n == 0:
        return None, 0
    tau = Fraction(m) * Fraction(tau0)
    var = Fraction(total, 2 * n * 4 ** K) / (tau * tau)
    return math.sqrt(float(var)), n


def mvar_exact(x, m, tau0):
    """Modified Allan variance, SP 1065 eq. (14), with the gap skip rule.

    Mod sigma_y^2(tau) = 1 / (2 m^2 tau^2 n) * sum over valid j of
                         { sum_{i=j}^{j+m-1} [x(i+2m) - 2x(i+m) + x(i)] }^2,
    j = 1..N-3m+1, where n is the number of valid outer terms (N-3m+1
    without gaps). Outer term j touches the samples j..j+3m-1.

    Returns (exact Fraction or None, n).
    """
    X, K = _exact_ints(x)
    N = len(X)
    total = 0
    n = 0
    for j in range(0, N - 3 * m + 1):  # SP 1065: j = 1 .. N-3m+1
        if any(v is None for v in X[j:j + 3 * m]):
            continue
        inner = 0
        for i in range(j, j + m):  # SP 1065: i = j .. j+m-1
            inner += _second_difference(X, i, m)
        total += inner * inner
        n += 1
    if n == 0:
        return None, 0
    tau = Fraction(m) * Fraction(tau0)
    var = Fraction(total, 2 * m * m * n * 4 ** K) / (tau * tau)
    return var, n


def mdev(x, m, tau0):
    """Modified Allan deviation: square root of eq. (14)."""
    var, n = mvar_exact(x, m, tau0)
    if var is None:
        return None, 0
    return math.sqrt(float(var)), n


def tdev(x, m, tau0):
    """Time deviation, SP 1065 eq. (15): sigma_x^2 = (tau^2 / 3) Mod sigma_y^2.

    Same terms and counts as MDEV. Result in seconds.
    """
    var, n = mvar_exact(x, m, tau0)
    if var is None:
        return None, 0
    tau = Fraction(m) * Fraction(tau0)
    return math.sqrt(float(tau * tau / 3 * var)), n


def mtie(x, n, tau0=None):
    """Maximum time interval error, SP 1065 eq. (35), with the gap skip rule.

    MTIE(n tau0) = max over valid k = 1..N-n of
                   [ max_{k<=i<=k+n} x(i) - min_{k<=i<=k+n} x(i) ]
    Each window is inclusive and holds n+1 samples; a window containing a NaN
    is skipped. Returns (MTIE in seconds, number of valid windows). tau0 is
    accepted for a uniform signature; MTIE does not depend on it. The maximum
    and minimum are exact selections and the final subtraction is one IEEE
    754 operation, so the result is correctly rounded.
    """
    x = [float(v) for v in x]
    N = len(x)
    best = None
    count = 0
    for k in range(0, N - n):  # SP 1065: k = 1 .. N-n
        window = x[k:k + n + 1]
        if any(math.isnan(v) for v in window):
            continue
        count += 1
        tie = max(window) - min(window)
        if best is None or tie > best:
            best = tie
    return best, count
