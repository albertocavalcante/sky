package bazeldebug

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// WriteDelimitedFrame writes a length-prefixed protobuf message using unsigned
// LEB128 varint framing (matching Java Protobuf writeDelimitedTo).
func WriteDelimitedFrame(w io.Writer, payload []byte) error {
	if len(payload) > MaxFrameBytes {
		return fmt.Errorf("%w: %d > %d", ErrFrameTooLarge, len(payload), MaxFrameBytes)
	}
	var hdr [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(hdr[:], uint64(len(payload)))
	frame := make([]byte, n+len(payload))
	copy(frame, hdr[:n])
	copy(frame[n:], payload)

	written := 0
	for written < len(frame) {
		k, err := w.Write(frame[written:])
		written += k
		if err != nil {
			return err
		}
		if k == 0 {
			return io.ErrShortWrite
		}
	}
	return nil
}

// ReadDelimitedFrame reads a single unsigned LEB128 varint-prefixed protobuf
// frame from r, enforcing varint bounds (<= 10 bytes) and MaxFrameBytes BEFORE
// allocating payload memory.
func ReadDelimitedFrame(r *bufio.Reader) ([]byte, error) {
	var length uint64
	var shift uint
	for i := range maxVarintBytes {
		b, err := r.ReadByte()
		if err != nil {
			if i == 0 {
				return nil, err
			}
			if errors.Is(err, io.EOF) {
				return nil, io.ErrUnexpectedEOF
			}
			return nil, err
		}
		if i == maxVarintBytes-1 && b > 1 {
			return nil, ErrVarintOverflow
		}
		length |= uint64(b&0x7f) << shift
		if b < 0x80 {
			if length > MaxFrameBytes {
				return nil, fmt.Errorf("%w: %d > %d", ErrFrameTooLarge, length, MaxFrameBytes)
			}
			buf := make([]byte, int(length))
			if _, err := io.ReadFull(r, buf); err != nil {
				if errors.Is(err, io.EOF) {
					return nil, io.ErrUnexpectedEOF
				}
				return nil, err
			}
			return buf, nil
		}
		shift += 7
	}
	return nil, ErrVarintOverflow
}
