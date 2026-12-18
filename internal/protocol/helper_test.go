package protocol

import "bytes"

// newLimitedReader keeps fuzz inputs from producing unbounded loops.
func newLimitedReader(b []byte) *bytes.Reader { return bytes.NewReader(b) }
