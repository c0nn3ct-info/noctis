// Package privileged is the protocol and the two sides of the privileged
// component (§4.5): the narrow system service that leases the machine scope,
// performs the operations that need elevation, and recovers when its client
// goes.
//
// What lives here is everything that can be built and tested without root: the
// wire protocol and its limits, the typed specs a client passes (no argv, no
// paths, no URLs — the broker re-validates and generates the real config
// itself), the length-prefixed framing, and the two sides — the owner's client
// and the broker's request loop — over any transport, exercised in tests over an
// in-process pipe.
//
// What does NOT live here yet is the elevation and the operations themselves:
// creating the utun/wintun/tun device, the routes, the DNS interception, and the
// independent fail-closed packet filter (gate G14). Those need a real machine
// and are behind the Effects interface, whose implementation in this tree
// refuses them with ErrUnsupported. The install form of the service — a
// LaunchDaemon, a Windows service, a systemd unit — is milestone-IV work too.
// Until a broker is installed there is no root-owned endpoint to trust, which is
// what keeps mode 3 refused: the client checks the endpoint's ownership
// (CheckEndpoint) before it sends a byte, so a socket a user could have planted
// reads as no broker at all.
//
// The boundary is deliberate: a client asks for an effect by a typed spec and an
// operation id; the broker owns the durable journal, re-validates every value,
// and is the only code that touches the machine. The frontend never inherits the
// broker's rights — if the broker goes, the client stops and waits for an
// authorised, recovered service, it does not do the work itself.
package privileged
