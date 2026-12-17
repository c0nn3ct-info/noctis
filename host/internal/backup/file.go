// Package backup is the exchange with the browser extension: the noctis-backup
// file, read and written in the extension's own shape.
//
// The file is the one channel between the two server lists (§1), and it is
// crossed by an explicit user action in each direction. Nothing here touches
// the network or starts anything; an import changes the store and only the
// store.
package backup

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"noctis/internal/domain"
	"noctis/internal/store"
)

const (
	// Kind and ProfileKind are the two file kinds the extension writes.
	Kind        = "noctis-backup"
	ProfileKind = "noctis-routing-profile"
	// Format is the layout this build reads and writes. Bumped when the
	// layout changes in a way an older reader would misread.
	Format = 1
	// SchemaVersion is the extension's storage schema the file describes. A
	// property of the exchange file, not of this store.
	SchemaVersion = 3
)

// Errors a caller tells apart.
var (
	// ErrUnknown: not a file this program wrote or the extension wrote.
	ErrUnknown = errors.New("not a noctis backup or routing profile file")
	// ErrFutureFormat: a newer layout. Refused before the collections are
	// read, because a reader that guesses at a layout it has never seen
	// merges the wrong thing.
	ErrFutureFormat = errors.New("this backup was written by a newer version")
)

// File is a parsed noctis-backup, already in this program's types.
type File struct {
	Format     int
	ExportedAt string
	// Servers, Subscriptions and Profiles are the entries that read. Invalid
	// names the ones that did not, by position and reason.
	Servers       []*domain.Server
	Subscriptions []*store.Subscription
	Profiles      []*store.RoutingProfile
	Invalid       []string
	// InvalidCounts is how many of each collection did not read.
	InvalidCounts struct{ Servers, Subscriptions, Profiles int }
	// Settings are the carried settings the file holds, keyed as the
	// extension spells them; a partial map is normal for an older file.
	Settings   map[string]any
	ClientHWID string
}

// Empty reports whether there is nothing to merge.
func (f *File) Empty() bool {
	return len(f.Servers)+len(f.Subscriptions)+len(f.Profiles) == 0
}

// ProfileFile is the extension's single-profile export.
type ProfileFile struct {
	Name    string
	Routing domain.Routing
}

// Parsed is either kind of file.
type Parsed struct {
	Backup  *File
	Profile *ProfileFile
}

// carriedSettings are the settings a backup carries. What is left out is
// either live state or bound to the machine: bindInterface names an adapter the
// next machine will not have.
var carriedSettings = []string{
	"theme", "accent", "language", "webrtcLeakMitigation", "keepServerOnSubscriptionDrop",
	"preferredCore", "speedUnit", "showLatency", "clipboardWatch",
}

// MaxDepth bounds the document's nesting.
const MaxDepth = 64

// Parse reads a file the extension or this program wrote.
func Parse(data []byte) (*Parsed, error) {
	if jsonTooDeep(string(data), MaxDepth) {
		return nil, ErrUnknown
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil || doc == nil {
		return nil, ErrUnknown
	}
	switch doc["kind"] {
	case ProfileKind:
		routing, ok := doc["routing"].(map[string]any)
		if !ok {
			return nil, ErrUnknown
		}
		r, err := routingFromWire(routing)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrUnknown, err)
		}
		r.SourceSubscriptionID = ""
		return &Parsed{Profile: &ProfileFile{Name: strings.TrimSpace(str(doc["name"])), Routing: *r}}, nil
	case Kind:
	default:
		return nil, ErrUnknown
	}
	// The format is checked before any collection is read.
	format, _ := num(doc["format"])
	if int(format) > Format {
		return nil, fmt.Errorf("%w (format %d, this build reads %d)", ErrFutureFormat, int(format), Format)
	}
	f := &File{Format: int(format), ExportedAt: str(doc["exportedAt"]), Settings: map[string]any{}, ClientHWID: str(doc["clientHwid"])}
	if settings, ok := doc["settings"].(map[string]any); ok {
		for _, k := range carriedSettings {
			if v, ok := settings[k]; ok {
				f.Settings[k] = v
			}
		}
	}
	for i, raw := range list(doc["servers"]) {
		s, err := serverFromWire(raw)
		if err != nil {
			f.Invalid = append(f.Invalid, fmt.Sprintf("server %d: %v", i+1, err))
			f.InvalidCounts.Servers++
			continue
		}
		f.Servers = append(f.Servers, s)
	}
	for i, raw := range list(doc["subscriptions"]) {
		s, err := subscriptionFromWire(raw)
		if err != nil {
			f.Invalid = append(f.Invalid, fmt.Sprintf("subscription %d: %v", i+1, err))
			f.InvalidCounts.Subscriptions++
			continue
		}
		f.Subscriptions = append(f.Subscriptions, s)
	}
	for i, raw := range list(doc["routingProfiles"]) {
		p, err := profileFromWire(raw)
		if err != nil {
			f.Invalid = append(f.Invalid, fmt.Sprintf("routing profile %d: %v", i+1, err))
			f.InvalidCounts.Profiles++
			continue
		}
		f.Profiles = append(f.Profiles, p)
	}
	return &Parsed{Backup: f}, nil
}

func list(v any) []any {
	arr, _ := v.([]any)
	return arr
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func num(v any) (float64, bool) {
	n, ok := v.(float64)
	return n, ok
}

// jsonTooDeep mirrors the payload reader's guard.
func jsonTooDeep(text string, max int) bool {
	dec := json.NewDecoder(strings.NewReader(text))
	depth := 0
	for {
		tok, err := dec.Token()
		if err != nil {
			return false
		}
		switch tok {
		case json.Delim('{'), json.Delim('['):
			depth++
			if depth > max {
				return true
			}
		case json.Delim('}'), json.Delim(']'):
			depth--
		}
	}
}

// --- the wire shapes ----------------------------------------------------------
//
// The extension's Server is a union with per-protocol fields; this program's
// is one struct. The JSON names agree except where noted below, so both
// directions go through encoding/json with a few fields rewritten by hand.

// roundTrip re-encodes a value through JSON into a map.
func roundTrip(v any) (map[string]any, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	// Bytes Marshal just produced always decode.
	_ = json.Unmarshal(data, &m)
	return m, nil
}

// decodeInto reads a decoded JSON value into a typed struct. The value came
// out of a JSON decoder, so re-encoding it cannot fail; decoding it into the
// struct can, and that error is the one worth reporting.
func decodeInto(v any, out any) error {
	data, _ := json.Marshal(v)
	return json.Unmarshal(data, out)
}

// singleHostTransports carry `host` as one string in the extension's shape;
// http carries a list, as here.
var singleHostTransports = map[string]bool{"ws": true, "httpupgrade": true, "xhttp": true}

// serverToWire renders a server as the extension stores it.
func serverToWire(s *domain.Server) (map[string]any, error) {
	m, err := roundTrip(s)
	if err != nil {
		return nil, err
	}
	// Not the extension's fields: it derives neither.
	delete(m, "source")
	delete(m, "fingerprint")
	if t, ok := m["transport"].(map[string]any); ok && singleHostTransports[str(t["kind"])] {
		if hosts, ok := t["host"].([]any); ok && len(hosts) > 0 {
			t["host"] = hosts[0]
		}
	}
	switch s.Protocol {
	case domain.Hysteria2:
		delete(m, "obfs")
		delete(m, "obfsPassword")
		if s.Obfs != "" {
			m["obfs"] = map[string]any{"type": s.Obfs, "password": s.ObfsPassword}
		}
	case domain.SOCKS:
		delete(m, "socksVersion")
		if s.SocksVersion != "" {
			m["version"] = s.SocksVersion
		}
	case domain.Naive:
		// A required boolean in the extension's NaiveServer.
		m["quic"] = s.QUIC
	case domain.OpenVPN:
		// A required boolean in the extension's OpenVpnServer; omitempty would
		// leave it out of every server that has a login.
		m["askCredentials"] = s.AskCredentials
		// Likewise `ca`, a required string, empty for a `ca <file>` profile.
		m["ca"] = s.CA
	}
	return m, nil
}

// serverFromWire reads a server the extension stored. The id and the raw link
// are what the extension itself requires of an entry.
func serverFromWire(raw any) (*domain.Server, error) {
	m, ok := raw.(map[string]any)
	if !ok || str(m["id"]) == "" || str(m["raw"]) == "" {
		return nil, errors.New("not a server entry")
	}
	patched := map[string]any{}
	for k, v := range m {
		patched[k] = v
	}
	if t, ok := patched["transport"].(map[string]any); ok {
		if host, ok := t["host"].(string); ok {
			t2 := map[string]any{}
			for k, v := range t {
				t2[k] = v
			}
			t2["host"] = []any{host}
			patched["transport"] = t2
		}
	}
	switch str(m["protocol"]) {
	case "hysteria2":
		delete(patched, "obfs")
		if obfs, ok := m["obfs"].(map[string]any); ok {
			patched["obfs"], patched["obfsPassword"] = obfs["type"], obfs["password"]
		}
	case "socks":
		delete(patched, "version")
		if v, ok := m["version"].(string); ok {
			patched["socksVersion"] = v
		}
	}
	var s domain.Server
	if err := decodeInto(patched, &s); err != nil {
		return nil, fmt.Errorf("does not read as a server: %v", err)
	}
	if !knownProtocol(s.Protocol) {
		return nil, fmt.Errorf("unknown protocol %q", s.Protocol)
	}
	if s.Host == "" || s.Port < 1 || s.Port > 65535 {
		return nil, errors.New("missing host or port")
	}
	if domain.IsSentinel(&s) {
		return nil, errors.New("a panel placeholder, not a server")
	}
	s.Source = domain.SourceManual
	return domain.Identify(&s), nil
}

func knownProtocol(p domain.Protocol) bool {
	switch p {
	case domain.VLESS, domain.VMess, domain.Trojan, domain.Shadowsocks, domain.SSR, domain.Snell, domain.Mieru, domain.Hysteria, domain.Hysteria2,
		domain.TUIC, domain.WireGuard, domain.AnyTLS, domain.ShadowTLS, domain.SSH, domain.SOCKS, domain.HTTP, domain.OpenVPN, domain.Naive:
		return true
	}
	return false
}

// wireSubscription is the extension's Subscription: milliseconds where this
// store keeps seconds.
type wireSubscription struct {
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	URL          string          `json:"url"`
	LastFetched  int64           `json:"lastFetched"`
	IntervalMs   int64           `json:"intervalMs"`
	ServerIDs    []string        `json:"serverIds"`
	ProfileTitle string          `json:"profileTitle,omitempty"`
	Usage        *wireUsage      `json:"usage,omitempty"`
	Routing      *domain.Routing `json:"routing,omitempty"`
}

type wireUsage struct {
	Upload   int64  `json:"upload"`
	Download int64  `json:"download"`
	Total    int64  `json:"total"`
	Expire   *int64 `json:"expire"`
}

func subscriptionToWire(s *store.Subscription) wireSubscription {
	w := wireSubscription{
		ID: s.ID, Name: s.Name, URL: s.URL, LastFetched: s.LastSucceededAt * 1000, IntervalMs: s.IntervalMs,
		ServerIDs: s.ServerIDs, ProfileTitle: s.ProfileTitle, Routing: s.Routing,
	}
	if w.ServerIDs == nil {
		w.ServerIDs = []string{}
	}
	if s.Usage != nil {
		w.Usage = &wireUsage{Upload: s.Usage.Upload, Download: s.Usage.Download, Total: s.Usage.Total}
		if s.Usage.Expire > 0 {
			ms := s.Usage.Expire * 1000
			w.Usage.Expire = &ms
		}
	}
	return w
}

func subscriptionFromWire(raw any) (*store.Subscription, error) {
	m, ok := raw.(map[string]any)
	if !ok || str(m["id"]) == "" || str(m["url"]) == "" {
		return nil, errors.New("not a subscription entry")
	}
	var w wireSubscription
	if err := decodeInto(m, &w); err != nil {
		return nil, fmt.Errorf("does not read as a subscription: %v", err)
	}
	s := &store.Subscription{
		ID: w.ID, Name: w.Name, URL: w.URL, IntervalMs: w.IntervalMs, ServerIDs: w.ServerIDs,
		ProfileTitle: w.ProfileTitle, Routing: w.Routing,
		LastAttemptAt: w.LastFetched / 1000, LastSucceededAt: w.LastFetched / 1000,
	}
	if s.Name == "" {
		s.Name = s.URL
	}
	if s.ServerIDs == nil {
		s.ServerIDs = []string{}
	}
	if w.Usage != nil {
		s.Usage = &domain.Usage{Upload: w.Usage.Upload, Download: w.Usage.Download, Total: w.Usage.Total}
		if w.Usage.Expire != nil && *w.Usage.Expire > 0 {
			s.Usage.Expire = *w.Usage.Expire / 1000
		}
	}
	return s, nil
}

// wireProfile is the extension's RoutingProfile, milliseconds included.
type wireProfile struct {
	ID                   string         `json:"id"`
	Name                 string         `json:"name"`
	Source               string         `json:"source"`
	SourceSubscriptionID string         `json:"sourceSubscriptionId,omitempty"`
	ForkedFromProfileID  string         `json:"forkedFromProfileId,omitempty"`
	Routing              domain.Routing `json:"routing"`
	CreatedAt            int64          `json:"createdAt"`
	UpdatedAt            int64          `json:"updatedAt"`
}

func profileToWire(p *store.RoutingProfile) wireProfile {
	return wireProfile{
		ID: p.ID, Name: p.Name, Source: p.Source, SourceSubscriptionID: p.SourceSubscriptionID,
		ForkedFromProfileID: p.ForkedFromProfileID, Routing: normalizedRouting(p.Routing),
		CreatedAt: p.CreatedAt * 1000, UpdatedAt: p.UpdatedAt * 1000,
	}
}

func profileFromWire(raw any) (*store.RoutingProfile, error) {
	m, ok := raw.(map[string]any)
	if !ok || str(m["id"]) == "" || str(m["name"]) == "" {
		return nil, errors.New("not a routing profile entry")
	}
	routing, ok := m["routing"].(map[string]any)
	if !ok {
		return nil, errors.New("not a routing profile entry")
	}
	r, err := routingFromWire(routing)
	if err != nil {
		return nil, err
	}
	var w wireProfile
	if err := decodeInto(m, &w); err != nil {
		return nil, fmt.Errorf("does not read as a routing profile: %v", err)
	}
	source := w.Source
	if source != "imported" && source != "system" {
		source = "user"
	}
	return &store.RoutingProfile{
		ID: w.ID, Name: w.Name, Source: source, SourceSubscriptionID: w.SourceSubscriptionID,
		ForkedFromProfileID: w.ForkedFromProfileID, Routing: *r,
		CreatedAt: w.CreatedAt / 1000, UpdatedAt: w.UpdatedAt / 1000,
	}, nil
}

// routingFromWire reads an ImportedRouting, tolerating the buckets a file left
// out.
func routingFromWire(m map[string]any) (*domain.Routing, error) {
	var r domain.Routing
	if err := decodeInto(m, &r); err != nil {
		return nil, fmt.Errorf("does not read as a rule set: %v", err)
	}
	r = normalizedRouting(r)
	return &r, nil
}

// normalizedRouting has the three mandatory buckets present.
func normalizedRouting(r domain.Routing) domain.Routing {
	if r.ProxyDomains == nil {
		r.ProxyDomains = []string{}
	}
	if r.DirectDomains == nil {
		r.DirectDomains = []string{}
	}
	if r.BlockDomains == nil {
		r.BlockDomains = []string{}
	}
	return r
}

// --- export -------------------------------------------------------------------

// wireFile is the file as written.
type wireFile struct {
	Kind            string             `json:"kind"`
	Format          int                `json:"format"`
	ExportedAt      string             `json:"exportedAt"`
	SchemaVersion   int                `json:"schemaVersion"`
	Servers         []map[string]any   `json:"servers"`
	Subscriptions   []wireSubscription `json:"subscriptions"`
	RoutingProfiles []wireProfile      `json:"routingProfiles"`
	Settings        map[string]any     `json:"settings"`
	ClientHWID      string             `json:"clientHwid"`
}

// Export renders the store as a backup the extension reads. The result holds
// every credential in the library; where it goes is the caller's decision.
func Export(st *store.State, now time.Time) ([]byte, error) {
	w := wireFile{
		Kind: Kind, Format: Format, ExportedAt: now.UTC().Format("2006-01-02T15:04:05.000Z07:00"), SchemaVersion: SchemaVersion,
		Servers: []map[string]any{}, Subscriptions: []wireSubscription{}, RoutingProfiles: []wireProfile{},
		Settings: exportSettings(st), ClientHWID: st.Identity.ClientHWID,
	}
	for _, s := range st.Servers {
		m, err := serverToWire(s)
		if err != nil {
			return nil, err
		}
		w.Servers = append(w.Servers, m)
	}
	for _, s := range st.Subscriptions {
		w.Subscriptions = append(w.Subscriptions, subscriptionToWire(s))
	}
	for _, p := range st.RoutingProfiles {
		w.RoutingProfiles = append(w.RoutingProfiles, profileToWire(p))
	}
	// Every server already rendered above; the rest is plain data.
	data, _ := json.MarshalIndent(w, "", "  ")
	return append(data, '\n'), nil
}

// ExportProfile renders one routing profile as the extension's single-profile
// file, the shape Parse reads back. Unlike a full backup it carries no
// credentials — a routing profile has none.
func ExportProfile(name string, routing domain.Routing) []byte {
	doc := map[string]any{
		"kind":    ProfileKind,
		"format":  Format,
		"name":    name,
		"routing": normalizedRouting(routing),
	}
	// A map of strings and a rule set; the encoder cannot fail on it.
	data, _ := json.MarshalIndent(doc, "", "  ")
	return append(data, '\n')
}

// exportSettings renders the carried settings in the extension's vocabulary.
// Browser-only settings a previous import carried come back out unchanged.
func exportSettings(st *store.State) map[string]any {
	p := st.Preferences
	theme := p.Theme
	if theme != "light" && theme != "dark" {
		// mono and high-contrast are terminal themes; dark is the honest
		// nearest for a browser.
		theme = "dark"
	}
	language := p.Language
	if language == "" {
		language = "auto"
	}
	out := map[string]any{
		"theme":                        theme,
		"language":                     language,
		"keepServerOnSubscriptionDrop": p.KeepServerOnSubscriptionDrop,
		"preferredCore":                p.PreferredCore,
		"speedUnit":                    p.SpeedUnit,
		"showLatency":                  p.ShowLatency,
	}
	for _, k := range []string{"accent", "webrtcLeakMitigation", "clipboardWatch"} {
		if v, ok := st.ExchangeMetadata[k]; ok {
			out[k] = v
		}
	}
	return out
}

// FileName is the default name for an export: `noctis-backup-2026-09-01.json`.
func FileName(now time.Time) string {
	return "noctis-backup-" + now.UTC().Format("2006-01-02") + ".json"
}

// ProfileFileName is the default name for a single-profile export, the profile's
// name folded to a filename-safe slug: `noctis-profile-work-2026-09-01.json`.
func ProfileFileName(name string, now time.Time) string {
	slug := slugify(name)
	if slug != "" {
		slug += "-"
	}
	return "noctis-profile-" + slug + now.UTC().Format("2006-01-02") + ".json"
}

// slugify keeps letters and digits, folds everything else to single dashes, and
// lowercases, so a profile name becomes a safe filename fragment.
func slugify(s string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(s) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			dash = false
			b.WriteRune(r)
		default:
			dash = true
		}
	}
	return b.String()
}
