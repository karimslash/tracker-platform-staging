package protocol

import (
	"bytes"
	"io"
	"testing"
)

func TestStreamTwoFramesOneWrite(t *testing.T) {
	a := EncodePosition(1, 26.4, 50.1, 30, 90, 9, true, 1700000000)
	b := EncodePosition(2, 26.5, 50.2, 31, 91, 9, true, 1700000001)
	dec := NewStreamDecoder(bytes.NewReader(append(a, b...)))
	for i := 0; i < 2; i++ {
		if _, err := dec.Next(); err != nil {
			t.Fatalf("frame %d: %v", i, err)
		}
	}
	if _, err := dec.Next(); err != io.EOF {
		t.Fatalf("want EOF, got %v", err)
	}
}

func TestStreamFrameSplitAcrossWrites(t *testing.T) {
	raw := EncodePosition(3, 26.4, 50.1, 30, 90, 9, true, 1700000000)
	pr, pw := io.Pipe()
	dec := NewStreamDecoder(pr)
	done := make(chan error, 1)
	go func() {
		f, err := dec.Next()
		if err == nil && f.Serial != 3 {
			t.Errorf("serial = %d", f.Serial)
		}
		done <- err
	}()
	// write the frame in three pieces, with the start bits split
	_, _ = pw.Write(raw[:1])
	_, _ = pw.Write(raw[1:9])
	_, _ = pw.Write(raw[9:])
	_ = pw.Close()
	if err := <-done; err != nil {
		t.Fatalf("decode: %v", err)
	}
}

func TestStreamGarbageBeforeStartBits(t *testing.T) {
	raw := append([]byte{0x00, 0x01, 0x02, 0x03}, EncodePosition(4, 26.4, 50.1, 30, 90, 9, true, 1700000000)...)
	dec := NewStreamDecoder(bytes.NewReader(raw))
	f, err := dec.Next()
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if f.Serial != 4 {
		t.Fatalf("serial = %d", f.Serial)
	}
}

func TestStreamRejectsSillyLength(t *testing.T) {
	dec := NewStreamDecoder(bytes.NewReader([]byte{0x78, 0x78, 0x02, 0x01, 0x00, 0x00}))
	if _, err := dec.Next(); err == nil {
		t.Fatal("want an error for a length below the minimum")
	}
}
