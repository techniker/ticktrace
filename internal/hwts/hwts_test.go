package hwts

import (
	"encoding/binary"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// raw builds a struct ethtool_ts_info (include/uapi/linux/ethtool.h) as the
// kernel returns it on a little-endian host: cmd, so_timestamping,
// phc_index, tx_types, tx_reserved[3], rx_filters, rx_reserved[3].
func raw(soTimestamping uint32, phc int32, txTypes, rxFilters uint32) []byte {
	b := make([]byte, RawSize)
	le := binary.LittleEndian
	le.PutUint32(b[0:], cmdGetTSInfo)
	le.PutUint32(b[4:], soTimestamping)
	le.PutUint32(b[8:], uint32(phc))
	le.PutUint32(b[12:], txTypes)
	le.PutUint32(b[28:], rxFilters)
	return b
}

// Fixtures derived from the drivers' get_ts_info implementations in Linux
// 6.x: igb/ixgbe-class NICs report the hardware flags and a PHC; veth and
// virtio_net report software timestamping only and phc_index -1.
var (
	fixtureIGB = raw(sofTxHardware|sofTxSoftware|sofRxHardware|sofRxSoftware|sofSoftware|sofRawHardware, 0,
		1<<hwtstampTxOff|1<<hwtstampTxOn, 1<<0|1<<1)
	fixtureVeth   = raw(sofTxSoftware|sofRxSoftware|sofSoftware, -1, 0, 0)
	fixtureVirtio = raw(sofRxSoftware|sofSoftware, -1, 0, 0)
	// RX hardware stamps only (some PHYs): not enough for NTP T1/T4.
	fixtureRxOnly = raw(sofRxHardware|sofRawHardware|sofSoftware, 2, 0, 1<<1)
	// Full hardware stamping, but the receive filters are HWTSTAMP_FILTER_NONE
	// and the PTP event filters only (PTP_V1_L4_EVENT 3, PTP_V2_L4_EVENT 6,
	// PTP_V2_L2_EVENT 9, PTP_V2_EVENT 12), as many embedded MACs report:
	// NTP packets get no RX hardware stamp.
	fixturePTPOnly = raw(sofTxHardware|sofTxSoftware|sofRxHardware|sofRxSoftware|sofSoftware|sofRawHardware, 1,
		1<<hwtstampTxOff|1<<hwtstampTxOn, 1<<0|1<<3|1<<6|1<<9|1<<12)
	// The same NIC class with HWTSTAMP_FILTER_NTP_ALL (15) instead of ALL.
	fixtureNTPAll = raw(sofTxHardware|sofRxHardware|sofRawHardware, 0, 1<<hwtstampTxOn, 1<<0|1<<12|1<<hwtstampFilterNTPAll)
)

func TestDecodeRaw(t *testing.T) {
	info, err := DecodeRaw(fixtureIGB, binary.LittleEndian)
	require.NoError(t, err)
	assert.Equal(t, int32(0), info.PHCIndex)
	assert.Equal(t, uint32(0x5f), info.SOTimestamping)
	assert.Equal(t, uint32(3), info.TxTypes)
	assert.Equal(t, uint32(3), info.RxFilters)

	info, err = DecodeRaw(fixtureVeth, binary.LittleEndian)
	require.NoError(t, err)
	assert.Equal(t, int32(-1), info.PHCIndex)
}

func TestDecodeRawBigEndian(t *testing.T) {
	b := make([]byte, RawSize)
	be := binary.BigEndian
	be.PutUint32(b[0:], cmdGetTSInfo)
	be.PutUint32(b[4:], sofTxHardware|sofRxHardware|sofRawHardware)
	be.PutUint32(b[8:], 1)
	be.PutUint32(b[12:], 1<<hwtstampTxOn)
	be.PutUint32(b[28:], 1<<hwtstampFilterNTPAll)
	info, err := DecodeRaw(b, be)
	require.NoError(t, err)
	assert.Equal(t, int32(1), info.PHCIndex)
	assert.Equal(t, Supported, Classify(info).Status)
}

func TestDecodeRawRejects(t *testing.T) {
	_, err := DecodeRaw(fixtureIGB[:RawSize-1], binary.LittleEndian)
	require.Error(t, err, "short buffer")
	bad := append([]byte(nil), fixtureIGB...)
	binary.LittleEndian.PutUint32(bad[0:], 0x42)
	_, err = DecodeRaw(bad, binary.LittleEndian)
	require.Error(t, err, "wrong command")
}

func TestClassify(t *testing.T) {
	cases := []struct {
		name string
		raw  []byte
		want Status
	}{
		{"igb", fixtureIGB, Supported},
		{"veth", fixtureVeth, NotSupported},
		{"virtio", fixtureVirtio, NotSupported},
		{"rx only", fixtureRxOnly, NotSupported},
		{"ptp filters only", fixturePTPOnly, PTPOnly},
		{"ntp filter", fixtureNTPAll, Supported},
	}
	for _, c := range cases {
		info, err := DecodeRaw(c.raw, binary.LittleEndian)
		require.NoError(t, err, c.name)
		cap := Classify(info)
		assert.Equal(t, c.want, cap.Status, c.name)
		assert.Equal(t, NotUsedNote, cap.Note, c.name)
	}
	// Hardware flags without a PHC cannot be used for clock comparison.
	info := TSInfo{SOTimestamping: sofTxHardware | sofRxHardware | sofRawHardware, PHCIndex: -1, TxTypes: 1 << hwtstampTxOn, RxFilters: 1 << hwtstampFilterAll}
	assert.Equal(t, NotSupported, Classify(info).Status)
	// A PHC and flags but no TX mode that turns stamping on.
	info = TSInfo{SOTimestamping: sofTxHardware | sofRxHardware | sofRawHardware, PHCIndex: 0, TxTypes: 1 << hwtstampTxOff, RxFilters: 1 << hwtstampFilterAll}
	assert.Equal(t, NotSupported, Classify(info).Status)
	// No receive filter at all is PTP-only at best, never "supported".
	info = TSInfo{SOTimestamping: sofTxHardware | sofRxHardware | sofRawHardware, PHCIndex: 0, TxTypes: 1 << hwtstampTxOn}
	assert.Equal(t, PTPOnly, Classify(info).Status)
	assert.Contains(t, Classify(info).Detail, "PTP messages only")
}

func TestStatusText(t *testing.T) {
	assert.Equal(t, "supported", Supported.String())
	assert.Equal(t, "not supported", NotSupported.String())
	assert.Equal(t, "unknown", Unknown.String())
	assert.Equal(t, "supported for PTP only — not usable for NTP", PTPOnly.String())
	assert.Equal(t, "not used in this version", NotUsedNote)
}

func TestDetectEmptyInterface(t *testing.T) {
	cap := Detect("")
	assert.Equal(t, Unknown, cap.Status)
	assert.NotEmpty(t, cap.Detail)
}
