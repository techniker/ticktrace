// Package hwts reports whether a network interface supports hardware (PHC)
// packet timestamping, as the kernel describes it in ETHTOOL_GET_TS_INFO.
//
// Hardware timestamping is not used in this version: the capability is
// only shown on the Measurement health page as "hardware timestamping:
// supported / not supported — not used in this version". Decoding and classification are pure functions tested with
// fixtures; only the ioctl is platform specific (hwts_linux.go).
package hwts

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// RawSize is the size of struct ethtool_ts_info (include/uapi/linux/ethtool.h):
// cmd, so_timestamping, phc_index, tx_types, tx_reserved[3], rx_filters,
// rx_reserved[3], all 32-bit.
const RawSize = 44

// cmdGetTSInfo is ETHTOOL_GET_TS_INFO.
const cmdGetTSInfo = 0x41

// SOF_TIMESTAMPING_* bits (include/uapi/linux/net_tstamp.h) and the
// HWTSTAMP_TX_* modes, as indexes into tx_types.
const (
	sofTxHardware  = 1 << 0
	sofTxSoftware  = 1 << 1
	sofRxHardware  = 1 << 2
	sofRxSoftware  = 1 << 3
	sofSoftware    = 1 << 4
	sofRawHardware = 1 << 6

	hwtstampTxOff = 0
	hwtstampTxOn  = 1

	// HWTSTAMP_FILTER_* values that stamp NTP packets, as indexes into
	// rx_filters: every packet, or NTP (UDP port 123) packets. All other
	// filters select PTP messages only.
	hwtstampFilterAll    = 1
	hwtstampFilterNTPAll = 15
)

// TSInfo is the decoded ethtool_ts_info.
type TSInfo struct {
	SOTimestamping uint32 // SOF_TIMESTAMPING_* capability bits
	PHCIndex       int32  // PTP hardware clock index, -1 for none
	TxTypes        uint32 // bit n set: HWTSTAMP_TX mode n supported
	RxFilters      uint32 // bit n set: HWTSTAMP_FILTER n supported
}

// DecodeRaw decodes the kernel's struct ethtool_ts_info from b, which is in
// the host's byte order (pass binary.NativeEndian for live data).
func DecodeRaw(b []byte, order binary.ByteOrder) (TSInfo, error) {
	if len(b) < RawSize {
		return TSInfo{}, fmt.Errorf("hwts: ethtool_ts_info is %d bytes, got %d", RawSize, len(b))
	}
	if cmd := order.Uint32(b[0:]); cmd != cmdGetTSInfo {
		return TSInfo{}, fmt.Errorf("hwts: unexpected ethtool command 0x%x", cmd)
	}
	return TSInfo{
		SOTimestamping: order.Uint32(b[4:]),
		PHCIndex:       int32(order.Uint32(b[8:])),
		TxTypes:        order.Uint32(b[12:]),
		RxFilters:      order.Uint32(b[28:]),
	}, nil
}

// Status is the hardware timestamping capability of an interface.
type Status int

const (
	Unknown Status = iota
	Supported
	NotSupported
	// PTPOnly: the NIC stamps in hardware, but its receive filters cover
	// PTP messages only, so NTP packets would get no RX stamp.
	PTPOnly
)

func (s Status) String() string {
	switch s {
	case Supported:
		return "supported"
	case NotSupported:
		return "not supported"
	case PTPOnly:
		return "supported for PTP only — not usable for NTP"
	}
	return "unknown"
}

// NotUsedNote is shown next to the status in every case.
const NotUsedNote = "not used in this version"

// Capability is what the health page shows.
type Capability struct {
	Status Status
	Detail string // why, for the operator
	Note   string // always NotUsedNote
}

// Classify decides whether info describes hardware timestamping usable for
// NTP: TX and RX hardware stamps reported in raw (PHC) time, a PHC to read
// them against, a TX mode that turns stamping on, and a receive filter
// that covers NTP packets (HWTSTAMP_FILTER_ALL or HWTSTAMP_FILTER_NTP_ALL).
// Many NICs stamp only PTP messages on receive; those are PTPOnly.
// Anything less is NotSupported.
func Classify(info TSInfo) Capability {
	c := Capability{Status: NotSupported, Note: NotUsedNote}
	const need = sofTxHardware | sofRxHardware | sofRawHardware
	const ntpFilters = 1<<hwtstampFilterAll | 1<<hwtstampFilterNTPAll
	switch {
	case info.SOTimestamping&need != need:
		c.Detail = "the driver reports no TX and RX hardware timestamps"
	case info.PHCIndex < 0:
		c.Detail = "the interface has no PTP hardware clock"
	case info.TxTypes&(1<<hwtstampTxOn) == 0:
		c.Detail = "the driver offers no TX hardware timestamping mode"
	case info.RxFilters&ntpFilters == 0:
		c.Status = PTPOnly
		c.Detail = fmt.Sprintf("PTP hardware clock /dev/ptp%d; the receive filters cover PTP messages only", info.PHCIndex)
	default:
		c.Status = Supported
		c.Detail = fmt.Sprintf("PTP hardware clock /dev/ptp%d", info.PHCIndex)
	}
	return c
}

// errNoInterface is reported when the egress interface is not known.
var errNoInterface = errors.New("no network interface detected")

// Detect queries the interface's capability. It never fails: when the
// query is impossible (no interface, other platform, ioctl error) the
// status is Unknown with the reason in Detail.
func Detect(ifname string) Capability {
	if ifname == "" {
		return unknown(errNoInterface)
	}
	info, err := query(ifname)
	if err != nil {
		return unknown(err)
	}
	return Classify(info)
}

func unknown(err error) Capability {
	return Capability{Status: Unknown, Detail: err.Error(), Note: NotUsedNote}
}
