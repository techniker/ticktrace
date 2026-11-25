package ntp

// maxBackoffMult caps the RATE back-off multiplier.
const maxBackoffMult = 128

// KoDState tracks how a server has asked to be treated: BackoffMult scales
// the polling interval after RATE, Refused is set after DENY or RSTR.
type KoDState struct {
	BackoffMult int
	Refused     bool
}

// Apply returns the state after receiving a kiss-o'-death with the given
// code. Unknown codes leave the state unchanged.
func (s KoDState) Apply(kiss string) KoDState {
	switch kiss {
	case "RATE":
		if s.BackoffMult < 1 {
			s.BackoffMult = 1
		}
		s.BackoffMult = min(s.BackoffMult*2, maxBackoffMult)
	case "DENY", "RSTR":
		s.Refused = true
	}
	return s
}
