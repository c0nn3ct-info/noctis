package app

import (
	"fmt"
	"strings"

	"noctis/internal/domain"
)

// ServerSummary is what a server looks like on the way out of the service.
//
// It is not the stored server. Credentials are absent unless the caller asked
// for them and said so on the command line, because the ordinary path for this
// value is a terminal, a pipe into a file, or a bug report.
type ServerSummary struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Protocol string `json:"protocol"`
	Host     string `json:"host"`
	Port     int    `json:"port"`

	Transport string `json:"transport,omitempty"`
	Security  string `json:"security,omitempty"`
	// UDP marks a server that listens on UDP, which a TCP connection says
	// nothing about.
	UDP bool `json:"udp,omitempty"`

	// Cores lists the engines that can run this server, in priority order.
	Cores []string `json:"cores"`
	// Unsupported explains why Cores is empty.
	Unsupported []string `json:"unsupported,omitempty"`
	// Sentinel names a panel placeholder that is not a server at all.
	Sentinel string `json:"sentinel,omitempty"`

	Fingerprint string `json:"fingerprint"`
	// Selected is the user's pick, which is not a statement about anything
	// running: what is running lives in the runtime registry.
	Selected bool   `json:"selected,omitempty"`
	Source   string `json:"source,omitempty"` // manual | subscription
	// Subscription names the list this server came with, when it did.
	SubscriptionID string `json:"subscriptionId,omitempty"`
	Subscription   string `json:"subscription,omitempty"`

	// Set only when the caller asked for secrets.
	Raw         string            `json:"raw,omitempty"`
	Credentials map[string]string `json:"credentials,omitempty"`
}

// Summarize renders one server for display.
func Summarize(s *domain.Server, includeSecrets bool) ServerSummary {
	out := ServerSummary{
		ID:          s.ID,
		Name:        s.Name,
		Protocol:    string(s.Protocol),
		Host:        s.Host,
		Port:        s.Port,
		Transport:   DescribeTransport(s.Transport),
		Security:    DescribeSecurity(s.Security),
		UDP:         overUDP(s),
		Unsupported: s.Unsupported,
		Fingerprint: s.Fingerprint,
	}
	for _, c := range domain.SupportedBy(s) {
		out.Cores = append(out.Cores, string(c))
	}
	if domain.IsSentinel(s) {
		out.Sentinel = string(domain.HintForSentinel(s.Name))
	}
	if includeSecrets {
		out.Raw = s.Raw
		out.Credentials = domain.Credentials(s)
	}
	return out
}

// DescribeTransport renders the stream layer as one line of technical shorthand
// — the same tokens the share link used, so a user comparing noctis with
// another client is comparing the same words.
func DescribeTransport(t *domain.Transport) string {
	if t == nil {
		return ""
	}
	var parts []string
	switch t.Kind {
	case domain.TransportUnsupported:
		return t.Type + " (no core implements this)"
	case domain.TransportTCP:
		parts = append(parts, "tcp")
		if t.HeaderType != "" {
			parts = append(parts, "header="+t.HeaderType)
		}
	case domain.TransportKCP:
		// The seed is a credential, so only the header is shown.
		parts = append(parts, "kcp")
		if t.HeaderType != "" {
			parts = append(parts, "header="+t.HeaderType)
		}
	case domain.TransportGRPC:
		parts = append(parts, "grpc")
		if t.ServiceName != "" {
			parts = append(parts, t.ServiceName)
		}
		if t.Mode != "" {
			parts = append(parts, "mode="+t.Mode)
		}
	default:
		parts = append(parts, string(t.Kind))
		if t.Path != "" {
			parts = append(parts, t.Path)
		}
		if len(t.Host) > 0 {
			parts = append(parts, "host="+strings.Join(t.Host, ","))
		}
		if t.Mode != "" {
			parts = append(parts, "mode="+t.Mode)
		}
		if len(t.Extra) > 0 {
			parts = append(parts, fmt.Sprintf("+%d extra", len(t.Extra)))
		}
	}
	return strings.Join(parts, " ")
}

// DescribeSecurity renders the TLS layer the same way.
func DescribeSecurity(s *domain.Security) string {
	if s == nil || s.Kind == domain.SecurityNone {
		return ""
	}
	if s.Kind == domain.SecurityUnsupported {
		return s.Type + " (not supported)"
	}
	parts := []string{string(s.Kind)}
	if s.ServerName != "" {
		parts = append(parts, "sni="+s.ServerName)
	}
	if len(s.ALPN) > 0 {
		parts = append(parts, "alpn="+strings.Join(s.ALPN, ","))
	}
	if s.Fingerprint != "" {
		parts = append(parts, "fp="+s.Fingerprint)
	}
	// Worth its own word rather than a flag: it turns off the check that makes
	// TLS mean anything.
	if s.AllowInsecure {
		parts = append(parts, "insecure")
	}
	return strings.Join(parts, " ")
}

// ParseURI reads one share link. A thin pass-through today; it is here so the
// CLI and the TUI import through the same call once import gains a preview.
func (a *App) ParseURI(uri string) (*domain.Server, error) { return domain.ParseURI(uri) }
