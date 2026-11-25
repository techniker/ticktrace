package ntp_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/ntp"
)

func TestKoDApply(t *testing.T) {
	s := ntp.KoDState{BackoffMult: 1}
	s = s.Apply("RATE")
	require.Equal(t, 2, s.BackoffMult)
	for i := 0; i < 10; i++ {
		s = s.Apply("RATE")
	}
	require.Equal(t, 128, s.BackoffMult)
	require.True(t, ntp.KoDState{BackoffMult: 1}.Apply("DENY").Refused)
	require.True(t, ntp.KoDState{BackoffMult: 1}.Apply("RSTR").Refused)
	require.Equal(t, ntp.KoDState{BackoffMult: 1}, ntp.KoDState{BackoffMult: 1}.Apply("INIT"))
	require.Equal(t, 2, ntp.KoDState{}.Apply("RATE").BackoffMult)
}
