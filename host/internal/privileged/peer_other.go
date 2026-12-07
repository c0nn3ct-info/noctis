//go:build unix && !darwin && !linux

package privileged

import "net"

// peerUID has no qualified form on this unix; a broker here cannot tell who
// connected, so every peer is refused rather than trusted blind.
func peerUID(net.Conn) (int, error) {
	return -1, ErrUnsupported
}
