package ntp

import (
	"encoding/binary"
	"errors"
)

// PacketSize is the length of the fixed NTP header (RFC 5905 Fig. 8).
const PacketSize = 48

// ErrShortPacket is returned by Decode when the input is under 48 bytes.
var ErrShortPacket = errors.New("ntp: packet shorter than 48 bytes")

// Packet is the decoded fixed NTP header. Extension fields are not kept.
type Packet struct {
	LI, VN, Mode, Stratum uint8
	Poll, Precision       int8
	RootDelay             uint32 // NTP short format
	RootDispersion        uint32 // NTP short format
	RefID                 [4]byte
	RefTime, OrigTime     Time64
	RecvTime, XmitTime    Time64
}

// EncodeRequest builds a client request (LI=0, VN=4, Mode=3) whose transmit
// timestamp is nonce and whose other fields are zero.
func EncodeRequest(nonce Time64) [PacketSize]byte {
	var b [PacketSize]byte
	b[0] = 4<<3 | 3
	binary.BigEndian.PutUint64(b[40:], uint64(nonce))
	return b
}

// Decode parses the fixed header of b. Trailing bytes (extension fields,
// MAC) are ignored.
func Decode(b []byte) (Packet, error) {
	if len(b) < PacketSize {
		return Packet{}, ErrShortPacket
	}
	p := Packet{
		LI:             b[0] >> 6,
		VN:             b[0] >> 3 & 7,
		Mode:           b[0] & 7,
		Stratum:        b[1],
		Poll:           int8(b[2]),
		Precision:      int8(b[3]),
		RootDelay:      binary.BigEndian.Uint32(b[4:]),
		RootDispersion: binary.BigEndian.Uint32(b[8:]),
		RefTime:        Time64(binary.BigEndian.Uint64(b[16:])),
		OrigTime:       Time64(binary.BigEndian.Uint64(b[24:])),
		RecvTime:       Time64(binary.BigEndian.Uint64(b[32:])),
		XmitTime:       Time64(binary.BigEndian.Uint64(b[40:])),
	}
	copy(p.RefID[:], b[12:16])
	return p, nil
}
