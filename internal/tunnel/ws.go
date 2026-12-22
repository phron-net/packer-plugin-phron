package tunnel

import (
	"bufio"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sync"
)

// The little of RFC 6455 the tunnel needs: a client that sends masked binary
// frames and reads the server's frames. The payload of every data frame is
// the next bytes of the stream, so fragmentation does not matter.

const (
	opContinuation = 0x0
	opText         = 0x1
	opBinary       = 0x2
	opClose        = 0x8
	opPing         = 0x9
	opPong         = 0xA

	// maxPayload bounds one frame the server sends; the server's own frames are
	// a few KiB.
	maxPayload = 1 << 24

	handshakeGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
)

// acceptKey is the Sec-WebSocket-Accept value for a client key.
func acceptKey(clientKey string) string {
	sum := sha1.Sum([]byte(clientKey + handshakeGUID))
	return base64.StdEncoding.EncodeToString(sum[:])
}

// newClientKey is a fresh Sec-WebSocket-Key.
func newClientKey() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(b), nil
}

// frame is one WebSocket frame, unmasked.
type frame struct {
	opcode  byte
	payload []byte
}

// readFrame reads one frame from r.
func readFrame(r *bufio.Reader) (frame, error) {
	var head [2]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return frame{}, err
	}
	if head[0]&0x70 != 0 {
		return frame{}, errors.New("a reserved bit is set")
	}
	opcode := head[0] & 0x0f
	masked := head[1]&0x80 != 0
	length := uint64(head[1] & 0x7f)
	switch length {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(r, ext[:]); err != nil {
			return frame{}, err
		}
		length = uint64(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err := io.ReadFull(r, ext[:]); err != nil {
			return frame{}, err
		}
		length = binary.BigEndian.Uint64(ext[:])
	}
	if length > maxPayload {
		return frame{}, fmt.Errorf("a frame of %d bytes is too large", length)
	}
	var key [4]byte
	if masked {
		if _, err := io.ReadFull(r, key[:]); err != nil {
			return frame{}, err
		}
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(r, payload); err != nil {
		return frame{}, err
	}
	if masked {
		for i := range payload {
			payload[i] ^= key[i%4]
		}
	}
	return frame{opcode: opcode, payload: payload}, nil
}

// frameWriter writes masked client frames; one frame at a time.
type frameWriter struct {
	mu sync.Mutex
	w  io.Writer
}

// write sends one frame with the FIN bit set.
func (f *frameWriter) write(opcode byte, payload []byte) error {
	var key [4]byte
	if _, err := rand.Read(key[:]); err != nil {
		return err
	}
	out := make([]byte, 0, len(payload)+14)
	out = append(out, 0x80|opcode)
	switch n := len(payload); {
	case n < 126:
		out = append(out, 0x80|byte(n))
	case n <= 0xffff:
		out = append(out, 0x80|126, byte(n>>8), byte(n))
	default:
		var ext [8]byte
		binary.BigEndian.PutUint64(ext[:], uint64(n))
		out = append(out, 0x80|127)
		out = append(out, ext[:]...)
	}
	out = append(out, key[:]...)
	for i, b := range payload {
		out = append(out, b^key[i%4])
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	_, err := f.w.Write(out)
	return err
}

// closePayload is a close frame's body: the status code and a reason.
func closePayload(code uint16, reason string) []byte {
	b := make([]byte, 2, 2+len(reason))
	binary.BigEndian.PutUint16(b, code)
	return append(b, reason...)
}

// parseClose reads a close frame's status code and reason; 1005 when it has none.
func parseClose(payload []byte) (uint16, string) {
	if len(payload) < 2 {
		return 1005, ""
	}
	return binary.BigEndian.Uint16(payload), string(payload[2:])
}
