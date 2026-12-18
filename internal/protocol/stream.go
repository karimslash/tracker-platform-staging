package protocol

import (
	"bufio"
	"errors"
	"fmt"
	"io"
)

// ErrNoStart means the stream is not a GT06 stream. The caller closes the connection.
var ErrNoStart = errors.New("gt06: stream does not start with 0x7878")

// StreamDecoder splits a TCP byte stream into frames. It is the only place that knows
// how frames are delimited, so every protocol handler downstream sees whole frames.
type StreamDecoder struct {
	r *bufio.Reader
}

func NewStreamDecoder(r io.Reader) *StreamDecoder {
	return &StreamDecoder{r: bufio.NewReaderSize(r, 4096)}
}

// Next returns the next frame. It blocks until a frame arrives or the stream ends.
func (d *StreamDecoder) Next() (*Frame, error) {
	// Skip anything before the start bits, but refuse a stream that never has them.
	for {
		b, err := d.r.ReadByte()
		if err != nil {
			return nil, err
		}
		if b != StartA {
			continue
		}
		next, err := d.r.ReadByte()
		if err != nil {
			return nil, err
		}
		if next == StartB {
			break
		}
		// 0x78 followed by something else: re-examine that byte as a possible start.
		if next == StartA {
			peek, err := d.r.Peek(1)
			if err == nil && peek[0] == StartB {
				_, _ = d.r.ReadByte()
				break
			}
		}
	}

	lenByte, err := d.r.ReadByte()
	if err != nil {
		return nil, err
	}
	length := int(lenByte)
	if length < 5 {
		return nil, fmt.Errorf("gt06: declared length %d is below the minimum", length)
	}
	if length > MaxFrameLen {
		return nil, ErrTooLong
	}
	rest := make([]byte, length+2) // protocol..crc plus stop bits
	if _, err := io.ReadFull(d.r, rest); err != nil {
		return nil, err
	}
	full := make([]byte, 0, length+5)
	full = append(full, StartA, StartB, lenByte)
	full = append(full, rest...)
	return ParseFrame(full)
}
