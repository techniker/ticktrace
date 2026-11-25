package meinberg

import (
	"errors"
	"fmt"
	"math/big"
)

// ParseDecimalNs converts a plain decimal string ("-0.001079", "12.5") that
// is expressed in units of unitNs nanoseconds into an exact int64 number of
// nanoseconds. It uses integer arithmetic only: no float is ever parsed.
//
// Accepted form: optional '-' or '+', one or more digits, optionally '.' and
// one or more digits. Exponents, spaces, empty strings and bare fractions
// are rejected. A value with finer than 1 ns precision (for example
// "1.0000001" with a 1e6 unit) is an error and is never rounded. A result
// outside the int64 range is an error.
func ParseDecimalNs(s string, unitNs int64) (int64, error) {
	if unitNs <= 0 {
		return 0, errors.New("meinberg: unit must be positive")
	}
	rest := s
	neg := false
	if rest != "" && (rest[0] == '-' || rest[0] == '+') {
		neg = rest[0] == '-'
		rest = rest[1:]
	}
	intPart, fracPart := rest, ""
	hasDot := false
	for i := 0; i < len(rest); i++ {
		if rest[i] == '.' {
			intPart, fracPart, hasDot = rest[:i], rest[i+1:], true
			break
		}
	}
	if intPart == "" || (hasDot && fracPart == "") || !allDigits(intPart) || !allDigits(fracPart) {
		return 0, fmt.Errorf("meinberg: %q is not a plain decimal number", s)
	}
	num, _ := new(big.Int).SetString(intPart+fracPart, 10)
	den := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(len(fracPart))), nil)
	num.Mul(num, big.NewInt(unitNs))
	q, r := new(big.Int).QuoRem(num, den, new(big.Int))
	if r.Sign() != 0 {
		return 0, fmt.Errorf("meinberg: %q has sub-nanosecond precision", s)
	}
	if neg {
		q.Neg(q)
	}
	if !q.IsInt64() {
		return 0, fmt.Errorf("meinberg: %q is out of range", s)
	}
	return q.Int64(), nil
}

func allDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
