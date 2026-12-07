package privileged

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
)

// Framing: each message is a four-byte big-endian length followed by that many
// bytes of JSON. The length is checked against MaxMessage before a byte of the
// body is read, and the body's nesting against MaxDepth before it is decoded, so
// a hostile or broken peer cannot make the reader allocate or recurse without
// bound (§4.5).

// writeFrame marshals v and writes it as one length-prefixed frame.
func writeFrame(w io.Writer, v any) error {
	payload, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(payload) > MaxMessage {
		return fmt.Errorf("message of %d bytes exceeds the %d limit", len(payload), MaxMessage)
	}
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(payload)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	_, err = w.Write(payload)
	return err
}

// readFrame reads one frame and decodes it into v. It returns io.EOF cleanly
// when the peer has closed between messages.
func readFrame(r io.Reader, v any) error {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return err // io.EOF at a clean boundary, io.ErrUnexpectedEOF mid-header
	}
	n := binary.BigEndian.Uint32(hdr[:])
	if n > MaxMessage {
		return fmt.Errorf("frame of %d bytes exceeds the %d limit", n, MaxMessage)
	}
	payload := make([]byte, n)
	if _, err := io.ReadFull(r, payload); err != nil {
		return err
	}
	if err := checkDepth(payload); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(payload))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

// checkDepth rejects JSON nested past MaxDepth without building the value, so the
// limit is enforced before json.Unmarshal recurses.
func checkDepth(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	depth := 0
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		switch tok {
		case json.Delim('{'), json.Delim('['):
			depth++
			if depth > MaxDepth {
				return fmt.Errorf("json nested past the depth limit of %d", MaxDepth)
			}
		case json.Delim('}'), json.Delim(']'):
			depth--
		}
	}
}
