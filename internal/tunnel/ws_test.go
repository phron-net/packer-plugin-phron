package tunnel

import (
	"bufio"
	"bytes"
	"testing"
)

func TestAcceptKeyMatchesTheRFCExample(t *testing.T) {
	// RFC 6455, section 1.3.
	if got := acceptKey("dGhlIHNhbXBsZSBub25jZQ=="); got != "s3pPLMBiTxaQ9kYGzzhZRbK+xOo=" {
		t.Fatalf("accept key = %q", got)
	}
}

func TestAMaskedFrameRoundTrips(t *testing.T) {
	for _, size := range []int{0, 5, 125, 126, 4096, 70000} {
		payload := bytes.Repeat([]byte{0xAB, 0x01}, size/2+1)[:size]
		var buf bytes.Buffer
		w := &frameWriter{w: &buf}
		if err := w.write(opBinary, payload); err != nil {
			t.Fatal(err)
		}
		got, err := readFrame(bufio.NewReader(&buf))
		if err != nil {
			t.Fatalf("size %d: %v", size, err)
		}
		if got.opcode != opBinary || !bytes.Equal(got.payload, payload) {
			t.Fatalf("size %d: frame did not round trip", size)
		}
	}
}

func TestCloseFramesCarryTheirCodeAndReason(t *testing.T) {
	code, reason := parseClose(closePayload(4404, "No such Server."))
	if code != 4404 || reason != "No such Server." {
		t.Fatalf("got %d %q", code, reason)
	}
	if code, _ := parseClose(nil); code != 1005 {
		t.Fatalf("an empty close is 1005, got %d", code)
	}
}
