package protocol

import (
	"bytes"
	"testing"
)

func TestCRC16X25KnownVector(t *testing.T) {
	// "123456789" is the canonical check value for CRC-16/X.25.
	got := CRC16X25([]byte("123456789"))
	if got != 0x906E {
		t.Fatalf("crc16x25(123456789) = 0x%04X, want 0x906E", got)
	}
}

func TestLoginRoundTrip(t *testing.T) {
	frameBytes, err := EncodeLogin("869999000000101", 7)
	if err != nil {
		t.Fatal(err)
	}
	f, err := ParseFrame(frameBytes)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if f.Protocol != ProtoLogin {
		t.Fatalf("protocol = 0x%02X", f.Protocol)
	}
	imei, err := DecodeLogin(f)
	if err != nil {
		t.Fatal(err)
	}
	if imei != "869999000000101" {
		t.Fatalf("imei = %q", imei)
	}
	if f.Serial != 7 {
		t.Fatalf("serial = %d", f.Serial)
	}
}

func TestPositionRoundTrip(t *testing.T) {
	lat, lon := 26.420712, 50.101234
	raw := EncodePosition(42, lat, lon, 48, 135, 11, true, 1700000000)
	f, err := ParseFrame(raw)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	p, err := DecodePosition(f)
	if err != nil {
		t.Fatal(err)
	}
	if diff := p.Lat - lat; diff > 1e-6 || diff < -1e-6 {
		t.Fatalf("lat = %f, want %f", p.Lat, lat)
	}
	if diff := p.Lon - lon; diff > 1e-6 || diff < -1e-6 {
		t.Fatalf("lon = %f, want %f", p.Lon, lon)
	}
	if p.SpeedKmh != 48 || p.Course != 135 || p.Sats != 11 || !p.Ignition {
		t.Fatalf("decoded fields wrong: %+v", p)
	}
	if !p.Valid {
		t.Fatal("position should be valid")
	}
}

func TestBadCRCIsRejected(t *testing.T) {
	raw := EncodePosition(1, 26.4, 50.1, 30, 90, 9, true, 1700000000)
	raw[len(raw)-3] ^= 0xFF // corrupt the CRC high byte
	_, err := ParseFrame(raw)
	if err != ErrBadCRC {
		t.Fatalf("err = %v, want ErrBadCRC", err)
	}
}

func TestTruncatedFrame(t *testing.T) {
	raw := EncodePosition(1, 26.4, 50.1, 30, 90, 9, true, 1700000000)
	if _, err := ParseFrame(raw[:len(raw)-4]); err != ErrShortFrame {
		t.Fatalf("err = %v, want ErrShortFrame", err)
	}
}

func TestBadStopBits(t *testing.T) {
	raw := EncodePosition(1, 26.4, 50.1, 30, 90, 9, true, 1700000000)
	raw[len(raw)-1] = 0x00
	if _, err := ParseFrame(raw); err != ErrBadStop {
		t.Fatalf("err = %v, want ErrBadStop", err)
	}
}

func TestDeclaredLengthBeyondBufferRefused(t *testing.T) {
	// A GT06 length byte can legitimately be 255, so the protection that matters is
	// refusing to guess: a frame that declares more bytes than it carries is an error,
	// never a partial record.
	raw := make([]byte, 12)
	raw[0], raw[1], raw[2] = StartA, StartB, 0xFF
	if _, err := ParseFrame(raw); err != ErrShortFrame {
		t.Fatalf("err = %v, want ErrShortFrame", err)
	}
}

func TestACKBytes(t *testing.T) {
	got := ACK(ProtoLogin, 0x0001)
	want := []byte{0x78, 0x78, 0x05, 0x01, 0x00, 0x01, 0x00, 0x00, 0x0D, 0x0A}
	// compute the expected crc the same way a device would
	crc := CRC16X25(want[3:6])
	want[6], want[7] = byte(crc>>8), byte(crc)
	if !bytes.Equal(got, want) {
		t.Fatalf("ack = % x, want % x", got, want)
	}
}
