package domain

import (
	"errors"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// An OpenVPN client profile, the `.ovpn` file providers hand out:
//
//   client                        <ca> … </ca>          (PEM, inline)
//   remote vpn.example.com 1194   <tls-crypt> … </tls-crypt>
//   proto udp  cipher …  auth …   <auth-user-pass> user⏎pass </auth-user-pass>
//
// Only what mihomo's `openvpn` outbound reads is kept. Everything else
// (nobind, persist-key, verb, remote-cert-tls, key-direction, …) is ignored,
// and what mihomo cannot run is recorded in Unrunnable, so the server still
// imports and shows why it will not start instead of failing silently.
//
// This mirrors extension/src/lib/subscription-formats/openvpn-conf.ts, the
// reasons in openvpn-reasons.ts and the builder in uri-builders/openvpn.ts.

var (
	ovpnOpenRe     = regexp.MustCompile(`(?i)<(ca|cert|key|tls-crypt|tls-auth|tls-crypt-v2|auth-user-pass)>`)
	ovpnCommentRe  = regexp.MustCompile(`(?m)^[ \t]*[#;].*$`)
	ovpnNameRe     = regexp.MustCompile(`(?im)^\s*#\s*name\s*=\s*(.+)$`)
	ovpnNewlinesRe = regexp.MustCompile(`\s*[\r\n]+\s*`)
	ovpnDigitsRe   = regexp.MustCompile(`^\d+$`)
	ovpnTCPRe      = regexp.MustCompile(`(?i)^tcp`)
	ovpnTapRe      = regexp.MustCompile(`(?i)^tap`)
)

// ovpnCiphers and ovpnDigests are the names mihomo's openvpn option accepts.
var ovpnCiphers = map[string]bool{
	"AES-128-GCM": true, "AES-192-GCM": true, "AES-256-GCM": true,
	"AES-128-CBC": true, "AES-192-CBC": true, "AES-256-CBC": true,
	"CHACHA20-POLY1305": true,
}

var ovpnDigests = map[string]bool{"MD5": true, "SHA1": true, "SHA256": true, "SHA384": true, "SHA512": true}

const (
	ovpnInlineOnly   = "certificates must be inline in the .ovpn"
	ovpnLoginReason  = "the .ovpn asks for a login: enter the login and password in the server's settings"
	ovpnNoKeyReason  = "the OpenVPN profile has a client certificate without its key"
	ovpnNoAuthReason = "the OpenVPN profile has neither a login nor a client certificate"
)

// ErrOpenVPNLogin is what `noctis add` says about a .ovpn that asks for a login
// it does not carry. The CLI has no dialog to ask in, so it refuses instead of
// importing a server that cannot start.
var ErrOpenVPNLogin = errors.New("the .ovpn asks for a login: add an <auth-user-pass> block with the login and password lines")

// ovpnDirective is one source line. `line` is the trimmed line. An unrunnable
// inline block stands in the text as a placeholder line `\0<index>`, which
// keeps it in file order.
type ovpnDirective struct {
	name string
	args []string
	line string
}

// arg is the i-th argument, and whether there is one.
func (d ovpnDirective) arg(i int) (string, bool) {
	if i < len(d.args) {
		return d.args[i], true
	}
	return "", false
}

type ovpnBlocks struct {
	rest   string
	blocks map[string]string
	whole  []string
}

// utf8BOM opens many Windows-written files. JS trim() and \s drop it; Go's do
// not, so it is taken off before a line is read.
const utf8BOM = "\ufeff"

// ovpnBlock is one `<tag> … </tag>` pair found in a text.
type ovpnBlock struct {
	tag              string // lower-cased
	start, bodyStart int
	bodyEnd, end     int
}

// nextOvpnBlock finds the first block at or after `from` whose opening tag
// matches `open` and that has its closing tag. An opening tag with no closing
// one is plain text, and the scan goes on after its first character.
func nextOvpnBlock(text string, from int, open *regexp.Regexp) (ovpnBlock, bool) {
	for from < len(text) {
		m := open.FindStringSubmatchIndex(text[from:])
		if m == nil {
			return ovpnBlock{}, false
		}
		b := ovpnBlock{start: from + m[0], bodyStart: from + m[1], tag: strings.ToLower(text[from+m[2] : from+m[3]])}
		if end := regexp.MustCompile(`(?i)</` + regexp.QuoteMeta(b.tag) + `>`).FindStringIndex(text[b.bodyStart:]); end != nil {
			b.bodyEnd, b.end = b.bodyStart+end[0], b.bodyStart+end[1]
			return b, true
		}
		from = b.start + 1
	}
	return ovpnBlock{}, false
}

// takeOvpnBlocks lifts the inline blocks out first, so a PEM line is never read
// as a directive. Names are lower-cased; bodies are trimmed and otherwise kept
// exactly.
func takeOvpnBlocks(text string) ovpnBlocks {
	out := ovpnBlocks{blocks: map[string]string{}}
	text = strings.TrimPrefix(text, utf8BOM)
	// Comment lines go first, so a commented-out block is not read as a block
	// (a PEM body never starts with # or ;). Line endings are normalised so the
	// stored bodies do not depend on the file's.
	clean := ovpnCommentRe.ReplaceAllString(strings.ReplaceAll(text, "\r\n", "\n"), "")
	var rest strings.Builder
	copied := 0 // clean[:copied] is in rest
	for {
		blk, ok := nextOvpnBlock(clean, copied, ovpnOpenRe)
		if !ok {
			break
		}
		rest.WriteString(clean[copied:blk.start])
		if blk.tag == "tls-auth" || blk.tag == "tls-crypt-v2" {
			out.whole = append(out.whole, strings.TrimSpace(clean[blk.start:blk.end]))
			rest.WriteString("\n\x00" + strconv.Itoa(len(out.whole)-1) + "\n")
		} else if _, seen := out.blocks[blk.tag]; !seen {
			out.blocks[blk.tag] = strings.TrimSpace(clean[blk.bodyStart:blk.bodyEnd])
		}
		copied = blk.end
	}
	rest.WriteString(clean[copied:])
	out.rest = rest.String()
	return out
}

func readOvpnDirectives(text string) []ovpnDirective {
	var out []ovpnDirective
	for _, rawLine := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		fields := strings.Fields(line)
		out = append(out, ovpnDirective{name: strings.ToLower(fields[0]), args: fields[1:], line: line})
	}
	return out
}

// isOpenVPNConf recognises a client profile by its client/remote line and its CA.
func isOpenVPNConf(text string) bool {
	b := takeOvpnBlocks(text)
	names := map[string]bool{}
	for _, d := range readOvpnDirectives(b.rest) {
		names[d.name] = true
	}
	_, inlineCA := b.blocks["ca"]
	// A `ca <file>` profile counts too: without it the parser that explains
	// "certificates must be inline" would never see the file.
	return (names["client"] || names["remote"]) && (inlineCA || names["ca"])
}

func ovpnProto(raw string, ok bool) string {
	if ok && ovpnTCPRe.MatchString(raw) {
		return "tcp"
	}
	return "udp"
}

func ovpnPort(raw string) (int, error) {
	port, err := strconv.Atoi(raw)
	if !ovpnDigitsRe.MatchString(raw) || err != nil || port < 1 || port > 65535 {
		return 0, errors.New("the .ovpn has an invalid port")
	}
	return port, nil
}

// ovpnPositiveInt reads a directive argument the way the extension's Number()
// does for a whole number above zero: "1400" and "1e3" count, "abc", "0" and
// "-5" do not.
func ovpnPositiveInt(raw string, ok bool) int {
	if !ok || strings.Contains(raw, "_") {
		return 0
	}
	var f float64
	if len(raw) > 2 && raw[0] == '0' && strings.ContainsRune("xXbBoO", rune(raw[1])) {
		base := map[byte]int{'x': 16, 'b': 2, 'o': 8}[strings.ToLower(raw[1:2])[0]]
		n, err := strconv.ParseUint(raw[2:], base, 32)
		if err != nil {
			return 0
		}
		f = float64(n)
	} else {
		var err error
		if f, err = strconv.ParseFloat(raw, 64); err != nil {
			return 0
		}
	}
	if math.IsNaN(f) || math.IsInf(f, 0) || f != math.Trunc(f) || f <= 0 || f > math.MaxInt32 {
		return 0
	}
	return int(f)
}

// normaliseOvpnCipher: `AES-CBC` is the old spelling of the 128-bit one.
func normaliseOvpnCipher(raw string) string {
	up := strings.ToUpper(raw)
	if up == "AES-CBC" {
		return "AES-128-CBC"
	}
	return up
}

// normaliseOvpnDigest: `SHA-1` is the other spelling of SHA1; a name mihomo
// does not know stays as written.
func normaliseOvpnDigest(raw string) string {
	up := strings.ToUpper(raw)
	if up == "SHA-1" {
		up = "SHA1"
	}
	if ovpnDigests[up] {
		return up
	}
	return raw
}

// parseOpenVPNConf reads a client profile. The error is the reason a file that
// looks like one cannot become a server.
func parseOpenVPNConf(text string) (*Server, error) {
	text = strings.TrimPrefix(text, utf8BOM)
	b := takeOvpnBlocks(text)
	directives := readOvpnDirectives(b.rest)
	first := func(name string) *ovpnDirective {
		for i := range directives {
			if directives[i].name == name {
				return &directives[i]
			}
		}
		return nil
	}
	// The first argument of the first directive of that name, if there is one.
	firstArg := func(name string) (string, bool) {
		if d := first(name); d != nil {
			return d.arg(0)
		}
		return "", false
	}
	has := func(name string) bool { return first(name) != nil }

	remote := first("remote")
	if remote == nil {
		return nil, errors.New("the .ovpn has no remote line")
	}
	host, ok := remote.arg(0)
	if !ok {
		return nil, errors.New("the .ovpn has no remote line")
	}
	rawPort, havePort := remote.arg(1)
	if !havePort {
		if rawPort, havePort = firstArg("port"); !havePort {
			if rawPort, havePort = firstArg("rport"); !havePort {
				rawPort = "1194"
			}
		}
	}
	port, err := ovpnPort(rawPort)
	if err != nil {
		return nil, err
	}
	rawProto, haveProto := remote.arg(2)
	if !haveProto {
		rawProto, haveProto = firstArg("proto")
	}

	// What mihomo cannot run, kept as it was written (see Server.Unrunnable).
	var unrunnable []string
	for _, d := range directives {
		_, inline := b.blocks[d.name]
		first0, _ := d.arg(0)
		switch {
		case strings.HasPrefix(d.name, "\x00"):
			index, _ := strconv.Atoi(d.name[1:])
			unrunnable = append(unrunnable, b.whole[index])
		case (d.name == "ca" || d.name == "cert" || d.name == "key" || d.name == "tls-crypt") && !inline:
			unrunnable = append(unrunnable, d.line)
		case d.name == "tls-auth" || d.name == "tls-crypt-v2" || d.name == "http-proxy" || d.name == "socks-proxy":
			unrunnable = append(unrunnable, d.line)
		case (d.name == "dev" || d.name == "dev-type") && ovpnTapRe.MatchString(first0):
			unrunnable = append(unrunnable, d.line)
		// mihomo reads only lzo; `compress` alone means stub.
		case d.name == "compress" && strings.ToLower(first0) != "lzo":
			unrunnable = append(unrunnable, d.line)
		}
	}

	name := host + ":" + strconv.Itoa(port)
	if m := ovpnNameRe.FindStringSubmatch(text); m != nil && strings.TrimSpace(m[1]) != "" {
		name = strings.TrimSpace(m[1])
	}
	s := &Server{
		Protocol: OpenVPN, Name: name, Host: host, Port: port,
		Proto: ovpnProto(rawProto, haveProto), CA: b.blocks["ca"],
		Cert: b.blocks["cert"], Key: b.blocks["key"], TLSCrypt: b.blocks["tls-crypt"],
		Unrunnable: unrunnable,
	}

	// data-ciphers is what OpenVPN 2.5+ negotiates; `cipher` is the older single
	// choice. mihomo takes one, so the first entry it knows wins.
	rawCiphers, ok := firstArg("data-ciphers")
	if !ok {
		rawCiphers, _ = firstArg("cipher")
	}
	var named []string
	for _, c := range strings.Split(rawCiphers, ":") {
		if c != "" {
			named = append(named, normaliseOvpnCipher(c))
		}
	}
	if len(named) > 0 {
		for _, c := range named {
			if ovpnCiphers[c] {
				s.Cipher = c
				break
			}
		}
		// Without a supported one, the first name as written: the reason quotes it.
		if s.Cipher == "" {
			s.Cipher = strings.Split(rawCiphers, ":")[0]
		}
	}

	if auth, ok := firstArg("auth"); ok && auth != "" {
		s.Auth = normaliseOvpnDigest(auth)
	}

	lzo, _ := firstArg("comp-lzo")
	lzo = strings.ToLower(lzo)
	compress, _ := firstArg("compress")
	if has("comp-lzo") && lzo != "no" {
		s.CompLZO = "yes"
		if lzo == "adaptive" {
			s.CompLZO = "adaptive"
		}
	} else if !has("comp-lzo") && strings.ToLower(compress) == "lzo" {
		s.CompLZO = "yes"
	}
	rawMTU, haveMTU := firstArg("tun-mtu")
	s.MTU = ovpnPositiveInt(rawMTU, haveMTU)
	rawPing, havePing := firstArg("ping")
	s.Ping = ovpnPositiveInt(rawPing, havePing)
	rawRestart, haveRestart := firstArg("ping-restart")
	s.PingRestart = ovpnPositiveInt(rawRestart, haveRestart)

	if login, inline := b.blocks["auth-user-pass"]; inline {
		var lines []string
		for _, l := range strings.Split(login, "\n") {
			if l = strings.TrimSpace(l); l != "" {
				lines = append(lines, l)
			}
		}
		if len(lines) > 0 {
			s.Username = lines[0]
		}
		if len(lines) > 1 {
			s.Password = lines[1]
		}
	} else if has("auth-user-pass") {
		s.AskCredentials = true
	}

	// The normalised file as raw: the same profile imported twice dedupes, and
	// a re-read of the saved server parses it back unchanged.
	s.Raw = serializeOpenVPN(s)
	return s, nil
}

// parseOpenVPNPayload is the payload format. A file that is recognisably a
// .ovpn but cannot be read says why, in Skipped, rather than falling through
// to "no proxy entries".
func parseOpenVPNPayload(raw string) *Payload {
	if !isOpenVPNConf(raw) {
		return nil
	}
	s, err := parseOpenVPNConf(raw)
	if err != nil {
		return &Payload{Servers: []*Server{}, Skipped: []string{err.Error()}}
	}
	return &Payload{Servers: []*Server{s}}
}

// serializeOpenVPN writes the normalised `.ovpn`: the directives mihomo reads,
// then the inline blocks. The login goes in an `<auth-user-pass>` block
// (OpenVPN 2.4+), so the text is self-contained and parseOpenVPNConf reads it
// back unchanged.
func serializeOpenVPN(s *Server) string {
	// The name travels in a leading comment; a newline in it would end the comment.
	lines := []string{"# Name = " + ovpnNewlinesRe.ReplaceAllString(s.Name, " "), "client", "dev tun",
		"proto " + s.Proto, "remote " + s.Host + " " + strconv.Itoa(s.Port)}
	if s.Cipher != "" {
		lines = append(lines, "cipher "+s.Cipher)
	}
	if s.Auth != "" {
		lines = append(lines, "auth "+s.Auth)
	}
	if s.CompLZO != "" {
		lines = append(lines, "comp-lzo "+s.CompLZO)
	}
	if s.MTU != 0 {
		lines = append(lines, "tun-mtu "+strconv.Itoa(s.MTU))
	}
	if s.Ping != 0 {
		lines = append(lines, "ping "+strconv.Itoa(s.Ping))
	}
	if s.PingRestart != 0 {
		lines = append(lines, "ping-restart "+strconv.Itoa(s.PingRestart))
	}
	if s.Username != "" {
		lines = append(lines, "<auth-user-pass>", s.Username, s.Password, "</auth-user-pass>")
	} else if s.AskCredentials {
		lines = append(lines, "auth-user-pass")
	}
	// Kept verbatim so a re-read finds the same reasons the first one did.
	lines = append(lines, s.Unrunnable...)
	for _, block := range [][2]string{{"ca", s.CA}, {"cert", s.Cert}, {"key", s.Key}, {"tls-crypt", s.TLSCrypt}} {
		if block[1] != "" {
			lines = append(lines, "<"+block[0]+">", block[1], "</"+block[0]+">")
		}
	}
	return strings.Join(lines, "\n") + "\n"
}

// --- Why mihomo cannot run it ---------------------------------------------------

// ovpnUnrunnableName is the directive an Unrunnable entry stands for: its
// first word, or the tag of an inline block.
func ovpnUnrunnableName(entry string) string {
	fields := strings.Fields(strings.TrimSpace(entry))
	if len(fields) == 0 {
		return ""
	}
	return strings.TrimSuffix(strings.TrimPrefix(strings.ToLower(fields[0]), "<"), ">")
}

// ovpnUnrunnableReason is the one classifier for the parser and for every later
// reader of the field.
func ovpnUnrunnableReason(entry string) string {
	name := ovpnUnrunnableName(entry)
	switch name {
	case "ca", "cert", "key", "tls-crypt":
		return ovpnInlineOnly
	case "tls-auth":
		return "tls-auth is not supported; mihomo reads only tls-crypt"
	case "tls-crypt-v2":
		return "tls-crypt-v2 is not supported; mihomo reads only tls-crypt"
	case "dev", "dev-type":
		return "dev tap is not supported; mihomo runs only dev tun"
	case "compress":
		arg := "stub"
		if f := strings.Fields(strings.TrimSpace(entry)); len(f) > 1 {
			arg = strings.ToLower(f[1])
		}
		return "compress " + arg + " is not supported; mihomo supports only lzo"
	case "http-proxy", "socks-proxy":
		return "connecting through " + name + " is not supported"
	}
	return name + " is not supported by mihomo"
}

// openVPNReasons says why mihomo cannot run this server, from its fields alone,
// so a rename or a re-read of the saved file gives the same answer as the first
// import. Empty when mihomo can run it.
func openVPNReasons(s *Server) []string {
	var reasons []string
	add := func(r string) {
		for _, have := range reasons {
			if have == r {
				return
			}
		}
		reasons = append(reasons, r)
	}
	// A `ca <file>` entry already explains the empty CA.
	namesCA := false
	for _, e := range s.Unrunnable {
		if ovpnUnrunnableName(e) == "ca" {
			namesCA = true
		}
	}
	if s.CA == "" && !namesCA {
		add("the .ovpn has no CA certificate")
	}
	if s.Cipher != "" && !ovpnCiphers[s.Cipher] {
		add("cipher " + s.Cipher + " is not supported by mihomo")
	}
	if s.Auth != "" && !ovpnDigests[s.Auth] {
		add("auth " + s.Auth + " is not supported by mihomo")
	}
	if s.AskCredentials && s.Username == "" {
		add(ovpnLoginReason)
	}
	// mihomo refuses to start without either a login or a certificate and key.
	if (s.Cert != "") != (s.Key != "") {
		add(ovpnNoKeyReason)
	}
	if s.Username == "" && !s.AskCredentials && !(s.Cert != "" && s.Key != "") {
		add(ovpnNoAuthReason)
	}
	for _, e := range s.Unrunnable {
		add(ovpnUnrunnableReason(e))
	}
	return reasons
}
