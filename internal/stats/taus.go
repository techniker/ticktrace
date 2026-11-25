package stats

// Kind selects a stability estimator.
type Kind int

const (
	OADEV Kind = iota
	MDEV
	TDEV
	MTIE
)

// Taus returns the octave averaging factors m = 2^k evaluated for a series of
// n phase points (NaN grid points included). OADEV, MDEV and TDEV run up to
// m <= n/4; MTIE runs up to m <= n/2.
func Taus(n int, kind Kind) []int {
	div := 4
	if kind == MTIE {
		div = 2
	}
	var ms []int
	for m := 1; m <= n/div; m *= 2 {
		ms = append(ms, m)
	}
	return ms
}
