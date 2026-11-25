//go:build !linux

package ntp_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/ntp"
)

func TestUserTimestampsOnNonLinux(t *testing.T) {
	res, err := ntp.NewTransport().Exchange(context.Background(), startEchoServer(t), ntp.EncodeRequest(3), time.Second)
	require.NoError(t, err)
	require.Equal(t, ntp.TSUser, res.TxSrc)
	require.Equal(t, ntp.TSUser, res.RxSrc)
}
