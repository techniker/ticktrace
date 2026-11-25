package ntp

// Exchange holds the four RFC 5905 §8 timestamps of one request/response
// exchange, as Unix nanoseconds: T1 client transmit, T2 server receive,
// T3 server transmit, T4 client receive.
type Exchange struct{ T1, T2, T3, T4 int64 }

// Offset returns θ = ((T2-T1)+(T3-T4))/2, rounded half away from zero.
// Differences are formed before summing so intermediate values stay small.
func (e Exchange) Offset() int64 {
	s := (e.T2 - e.T1) + (e.T3 - e.T4)
	if s >= 0 {
		return (s + 1) / 2
	}
	return (s - 1) / 2
}

// Delay returns δ = (T4-T1)-(T3-T2), the round-trip network delay.
func (e Exchange) Delay() int64 {
	return (e.T4 - e.T1) - (e.T3 - e.T2)
}
