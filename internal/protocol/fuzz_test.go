package protocol

import "testing"

// FuzzParseFrame: the decoder must never panic or hang on arbitrary bytes.
func FuzzParseFrame(f *testing.F) {
	f.Add(EncodePosition(1, 26.4, 50.1, 30, 90, 9, true, 1700000000))
	login, _ := EncodeLogin("869999000000101", 1)
	f.Add(login)
	f.Add([]byte{0x78, 0x78, 0xFF})
	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = ParseFrame(data)
	})
}

// FuzzStreamDecoder: random streams must not panic the framing layer either.
func FuzzStreamDecoder(f *testing.F) {
	f.Add(EncodePosition(1, 26.4, 50.1, 30, 90, 9, true, 1700000000))
	f.Fuzz(func(t *testing.T, data []byte) {
		dec := NewStreamDecoder(newLimitedReader(data))
		for i := 0; i < 8; i++ {
			if _, err := dec.Next(); err != nil {
				return
			}
		}
	})
}
