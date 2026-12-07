// Package uuid generates the random identifiers noctis hands out: server ids,
// session ids, operation ids.
//
// A dependency for 30 lines of RFC 4122 §4.4 would be its own liability in a
// binary that has to cross-compile to six targets without cgo.
package uuid

import (
	"crypto/rand"
	"encoding/hex"
)

// Read is the entropy source. A seam so a test can pin the ids in a golden
// frame, and so an exhausted or broken source is a testable failure.
var Read = rand.Read

// New returns a random (version 4) UUID in the canonical 8-4-4-4-12 form.
//
// crypto/rand.Read is documented never to fail on the platforms noctis
// supports, so the error is not propagated to every caller; if it ever did
// fail, an id built from a partially filled buffer would be worse than a
// panic that names the cause.
func New() string {
	var b [16]byte
	if _, err := Read(b[:]); err != nil {
		panic("uuid: entropy source failed: " + err.Error())
	}
	b[6] = (b[6] & 0x0f) | 0x40 // version 4
	b[8] = (b[8] & 0x3f) | 0x80 // RFC 4122 variant
	buf := make([]byte, 36)
	hex.Encode(buf[0:8], b[0:4])
	buf[8] = '-'
	hex.Encode(buf[9:13], b[4:6])
	buf[13] = '-'
	hex.Encode(buf[14:18], b[6:8])
	buf[18] = '-'
	hex.Encode(buf[19:23], b[8:10])
	buf[23] = '-'
	hex.Encode(buf[24:36], b[10:16])
	return string(buf)
}

// Valid reports whether s has the canonical shape. Ids read back from disk are
// used as file names, so "looks like a UUID" is also a path-safety check.
func Valid(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range []byte(s) {
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
			if !isHex {
				return false
			}
		}
	}
	return true
}
