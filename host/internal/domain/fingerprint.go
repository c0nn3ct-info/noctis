package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"noctis/internal/uuid"
)

func newID() string          { return uuid.New() }
func sortStrings(s []string) { sort.Strings(s) }

// FingerprintOf identifies a server by what it connects to, not by the bytes of
// the URI it arrived in.
//
// Subscriptions rewrite query strings: the same endpoint comes back with its
// parameters in a different order, or with a `sni` that was already implied. A
// digest over the raw link would call that a new server every refresh, orphan
// the old one and lose whatever the user had renamed it to. The digest below
// covers the endpoint, the credentials and the transport/security shape — the
// things that decide whether two entries are the same tunnel — and deliberately
// leaves out the name, the id and the source.
func FingerprintOf(s *Server) string {
	var b strings.Builder
	w := func(parts ...string) {
		for _, p := range parts {
			b.WriteString(p)
			b.WriteByte('\x1f') // a separator no field can contain
		}
	}
	w(string(s.Protocol), s.Host, strconv.Itoa(s.Port))
	w(s.UUID, s.Password, s.User, s.Method, s.PrivateKey, s.PeerPublicKey, s.AuthPayload)
	// "none" is the only VLESS encryption and the URI parser's default; a
	// document that leaves the field out means the same thing.
	encryption := s.Encryption
	if encryption == "" {
		encryption = "none"
	}
	w(encryption, s.Flow, s.Cipher, strconv.Itoa(s.AlterID))
	w(s.Plugin, s.PluginOpts, s.Obfs, s.ObfsPassword)
	// Only SSR carries these, so they are written only when present: every
	// other protocol keeps the fingerprint it had before SSR was added, and a
	// subscription refresh still matches the servers already in the store.
	if s.ObfsParam != "" || s.SSRProtocol != "" || s.SSRProtocolParam != "" {
		w(s.ObfsParam, s.SSRProtocol, s.SSRProtocolParam)
	}
	// Likewise Snell's credential and obfs host. Obfs and Version are already
	// hashed above for every protocol.
	if s.PSK != "" || s.ObfsHost != "" {
		w(s.PSK, s.ObfsHost)
	}
	// Mieru's carrier, port range and traffic shaping decide what the server
	// answers; the account is User and Password, hashed above. Only hashed when
	// present, so every other protocol keeps its digest.
	if s.MieruTransport != "" {
		w(s.MieruTransport, s.PortRange, s.Multiplexing, s.HandshakeMode, s.TrafficPattern)
	}
	// AmneziaWG's obfuscation changes what the peer answers, so a plain
	// WireGuard tunnel and its AmneziaWG version are different servers. Only
	// hashed when present, so every other protocol keeps its digest.
	if s.Amnezia != nil {
		for _, key := range amneziaKeys {
			if v, ok := amneziaEntry(s.Amnezia, key); ok {
				w(key, fmt.Sprint(v))
			}
		}
	}
	// An OpenVPN profile is its endpoint plus the crypto and credentials of the
	// file. Only hashed for OpenVPN, so every other protocol keeps its digest.
	if s.Protocol == OpenVPN {
		w(s.Proto, s.CA, s.Cert, s.Key, s.TLSCrypt, s.Auth, s.CompLZO, s.Username,
			strconv.Itoa(s.MTU), strconv.Itoa(s.Ping), strconv.Itoa(s.PingRestart), strconv.FormatBool(s.AskCredentials),
			strings.Join(s.Unrunnable, "\x1e"))
	}
	// A NaïveProxy server is its login, its QUIC flag and its headers. Only
	// hashed for naive, so every other protocol keeps its digest; the headers
	// are sorted so an object that arrives in another order is the same server.
	if s.Protocol == Naive {
		w(s.Username, strconv.FormatBool(s.QUIC))
		names := make([]string, 0, len(s.ExtraHeaders))
		for name := range s.ExtraHeaders {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			w(name, s.ExtraHeaders[name])
		}
	}
	w(s.CongestionControl, s.UDPRelayMode, strconv.Itoa(s.Version), s.SocksVersion)
	w(strings.Join(s.LocalAddress, ","))

	// A nil transport is plain TCP and a nil security is none: the URI parsers
	// always set both, the document parsers set them when the document does,
	// and the same tunnel must hash the same either way.
	t := s.Transport
	if t == nil {
		t = &Transport{Kind: TransportTCP}
	}
	{
		w(string(t.Kind), t.HeaderType, t.Path, strings.Join(t.Host, ","), t.ServiceName, t.Mode, t.Type)
		// `extra` is free-form JSON; its keys are sorted so two equal objects
		// that arrived in a different order hash the same.
		if len(t.Extra) > 0 {
			keys := make([]string, 0, len(t.Extra))
			for k := range t.Extra {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				w(k, fmt.Sprint(t.Extra[k]))
			}
		}
	}
	sec := s.Security
	if sec == nil {
		sec = &Security{Kind: SecurityNone}
	}
	{
		w(string(sec.Kind), sec.ServerName, strings.Join(sec.ALPN, ","), sec.Fingerprint,
			strconv.FormatBool(sec.AllowInsecure), sec.PublicKey, sec.ShortID, sec.SpiderX, sec.Type)
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:16]) // 128 bits: a collision is not a threat model here
}
