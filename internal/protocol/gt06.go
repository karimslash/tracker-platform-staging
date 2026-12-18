// Package protocol implements the GT06 wire format: framing, CRC, decoding and ACKs.
package protocol

import (
	"errors"
	"fmt"
)

const (
	StartA = 0x78
	StartB = 0x78
	StopA  = 0x0d
	StopB  = 0x0a

	ProtoLogin    = 0x01
	ProtoLocation = 0x12
	ProtoStatus   = 0x13
	ProtoString   = 0x15
	ProtoHeart    = 0x13

	// MaxFrameLen is the largest content length we accept. A GT06 frame is never
	// longer than this; anything bigger is a broken or hostile stream.
	MaxFrameLen = 1024
)

var (
	ErrShortFrame = errors.New("gt06: frame shorter than the minimum")
	ErrBadStart   = errors.New("gt06: missing 0x7878 start bits")
	ErrBadStop    = errors.New("gt06: missing 0x0d0a stop bits")
	ErrBadCRC     = errors.New("gt06: crc mismatch")
	ErrTooLong    = errors.New("gt06: frame length above limit")
)

// Position is the canonical record every protocol decoder produces. The rest of the
// system only ever sees this type, which is what keeps device models out of the core.
type Position struct {
	Protocol  string
	DeviceID  string
	Lat       float64
	Lon       float64
	SpeedKmh  float64
	Course    float64
	Sats      int
	AccuracyM float64 // horizontal accuracy in metres when the device reports it
	Battery   float64 // battery percent when the device reports it
	Valid     bool
	Ignition  bool
	Timestamp int64
	Raw       []byte
}

// Frame is a parsed GT06 frame before it becomes a Position.
type Frame struct {
	Protocol byte
	Serial   uint16
	Content  []byte
	CRC      uint16
	CRCOK    bool
}

// CRC16X25 is the checksum GT06 uses.
func CRC16X25(data []byte) uint16 {
	crc := uint16(0xFFFF)
	for _, b := range data {
		crc ^= uint16(b)
		for i := 0; i < 8; i++ {
			if crc&1 != 0 {
				crc = (crc >> 1) ^ 0x8408
			} else {
				crc >>= 1
			}
		}
	}
	return ^crc
}

// ParseFrame parses one complete frame. It does not do stream splitting; see Decoder.
func ParseFrame(buf []byte) (*Frame, error) {
	if len(buf) < 10 {
		return nil, ErrShortFrame
	}
	if buf[0] != StartA || buf[1] != StartB {
		return nil, ErrBadStart
	}
	length := int(buf[2])
	if length < 5 {
		return nil, fmt.Errorf("gt06: declared length %d is below the minimum", length)
	}
	if length > MaxFrameLen {
		return nil, ErrTooLong
	}
	if len(buf) < length+5 {
		return nil, ErrShortFrame
	}
	if buf[length+3] != StopA || buf[length+4] != StopB {
		return nil, ErrBadStop
	}
	body := buf[3 : length+3] // protocol + content + serial + crc
	crcIn := uint16(buf[length+1])<<8 | uint16(buf[length+2])
	crcCalc := CRC16X25(body[:len(body)-2])
	f := &Frame{
		Protocol: buf[3],
		Content:  buf[4 : len(body)-2],
		Serial:   uint16(body[len(body)-4])<<8 | uint16(body[len(body)-3]),
		CRC:      crcIn,
		CRCOK:    crcIn == crcCalc,
	}
	if !f.CRCOK {
		return f, ErrBadCRC
	}
	return f, nil
}

// EncodeFrame builds a frame with a correct CRC. Used by the simulator and by tests.
func EncodeFrame(protocol byte, serial uint16, content []byte) []byte {
	length := len(content) + 5
	out := make([]byte, 0, length+5)
	out = append(out, StartA, StartB, byte(length), protocol)
	out = append(out, content...)
	out = append(out, byte(serial>>8), byte(serial))
	crc := CRC16X25(out[3:])
	out = append(out, byte(crc>>8), byte(crc), StopA, StopB)
	return out
}

// ACK builds the acknowledgement a device expects for a given protocol and serial.
func ACK(protocol byte, serial uint16) []byte {
	return EncodeFrame(protocol, serial, nil)
}

// EncodeLogin builds a login frame carrying the IMEI as packed BCD.
func EncodeLogin(imei string, serial uint16) ([]byte, error) {
	if len(imei) != 15 {
		return nil, fmt.Errorf("gt06: imei must be 15 digits, got %d", len(imei))
	}
	// A GT06 terminal id is eight BCD bytes: sixteen digits. A 15-digit IMEI is
	// therefore sent with a leading zero, which is what real hardware does.
	digits := "0" + imei
	content := make([]byte, 0, 9)
	for i := 0; i < 16; i += 2 {
		hi := digits[i] - '0'
		lo := digits[i+1] - '0'
		if hi > 9 || lo > 9 {
			return nil, errors.New("gt06: imei contains a non-digit")
		}
		content = append(content, hi<<4|lo)
	}
	content = append(content, 0x00, 0x00, 0x00, 0x00) // language / reserved
	return EncodeFrame(ProtoLogin, serial, content), nil
}

// EncodePosition builds a 0x12 location frame.
func EncodePosition(serial uint16, lat, lon, speed, course float64, sats int, ignition bool, ts int64) []byte {
	content := make([]byte, 0, 20)
	content = append(content,
		byte(ts>>40), byte(ts>>32), byte(ts>>24), byte(ts>>16), byte(ts>>8), byte(ts))
	content = append(content, byte(sats))
	latRaw := uint32(int32(lat * 1e6))
	lonRaw := uint32(int32(lon * 1e6))
	content = append(content,
		byte(latRaw>>24), byte(latRaw>>16), byte(latRaw>>8), byte(latRaw),
		byte(lonRaw>>24), byte(lonRaw>>16), byte(lonRaw>>8), byte(lonRaw))
	content = append(content, byte(speed))
	content = append(content, byte(uint16(course)>>8), byte(uint16(course)))
	status := byte(0)
	if ignition {
		status |= 0x01
	}
	content = append(content, status, 0x00) // status + LBS length 0
	return EncodeFrame(ProtoLocation, serial, content)
}

// DecodeLogin extracts the IMEI from a login frame.
func DecodeLogin(f *Frame) (string, error) {
	if f.Protocol != ProtoLogin {
		return "", fmt.Errorf("gt06: not a login frame (0x%02x)", f.Protocol)
	}
	if len(f.Content) < 8 {
		return "", ErrShortFrame
	}
	out := make([]byte, 0, 16)
	for i := 0; i < 8; i++ {
		hi := f.Content[i] >> 4
		lo := f.Content[i] & 0x0f
		if hi > 9 || lo > 9 {
			return "", errors.New("gt06: imei is not valid BCD")
		}
		out = append(out, '0'+hi, '0'+lo)
	}
	return string(out[1:16]), nil
}

// DecodePosition converts a 0x12 frame into a Position.
func DecodePosition(f *Frame) (*Position, error) {
	if f.Protocol != ProtoLocation {
		return nil, fmt.Errorf("gt06: not a location frame (0x%02x)", f.Protocol)
	}
	if len(f.Content) < 19 {
		return nil, ErrShortFrame
	}
	c := f.Content
	ts := int64(c[0])<<40 | int64(c[1])<<32 | int64(c[2])<<24 | int64(c[3])<<16 | int64(c[4])<<8 | int64(c[5])
	sats := int(c[6] & 0x0f)
	lat := float64(int32(uint32(c[7])<<24|uint32(c[8])<<16|uint32(c[9])<<8|uint32(c[10]))) / 1e6
	lon := float64(int32(uint32(c[11])<<24|uint32(c[12])<<16|uint32(c[13])<<8|uint32(c[14]))) / 1e6
	speed := float64(c[15])
	course := float64(uint16(c[16])<<8 | uint16(c[17]))
	ignition := c[18]&0x01 == 1
	return &Position{
		Protocol:  "gt06",
		Lat:       lat,
		Lon:       lon,
		SpeedKmh:  speed,
		Course:    course,
		Sats:      sats,
		Valid:     lat >= -90 && lat <= 90 && lon >= -180 && lon <= 180,
		Ignition:  ignition,
		Timestamp: ts,
	}, nil
}
