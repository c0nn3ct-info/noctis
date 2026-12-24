package ui

import (
	"strconv"
	"strings"

	"noctis/internal/domain"
	"noctis/internal/present"
)

// routesDetail is the side panel for the focused routing profile (§5.2): its
// name and the fields the list has no room for.
func (m Model) routesDetail(w int) []string {
	p, ok := m.focusedProfile()
	if !ok {
		return []string{"", " " + m.cat.T("tui.detail.none")}
	}
	out := []string{present.TruncateWidth(" "+present.Line(p.Name), w), ""}
	add := func(labelKey, value string) {
		if value != "" {
			out = append(out, present.TruncateWidth("  "+m.cat.T(labelKey)+": "+present.Line(value), w))
		}
	}
	if p.Subscription == "" { // its own line says it, with the name
		add("tui.detail.source", m.profileSource(p.Source))
	}
	add("tui.detail.rules", strconv.Itoa(p.Rules))
	if p.Final != "" {
		add("tui.detail.final", m.cat.T("tui.rules.to."+p.Final))
	}
	add("tui.detail.subscription", p.Subscription)
	add("tui.detail.forkedFrom", p.ForkedFrom)
	if p.Active {
		out = append(out, present.TruncateWidth("  "+m.cat.T("tui.profile.active"), w))
	}
	// The rules themselves, which the list has only a count for (§5.2 row 2).
	if rules := m.profileRules(); len(rules) > 0 {
		out = append(out, "", present.TruncateWidth(" "+m.colHead("tui.col.rules"), w))
		for _, r := range rules {
			out = append(out, present.TruncateWidth("  "+r, w))
		}
	}
	return out
}

// profileSource is where a profile came from, in words; a kind this version does
// not know is shown as it is stored.
func (m Model) profileSource(source string) string {
	switch source {
	case "user", "imported", "system":
		return m.cat.T("tui.source." + source)
	}
	return present.Line(source)
}

// tunnelsDetail is the side panel for the focused session (§5.2): the registry
// record as this reader saw it.
func (m Model) tunnelsDetail(w int) []string {
	s, ok := m.focusedSession()
	if !ok {
		return []string{"", " " + m.cat.T("tui.detail.none")}
	}
	out := []string{present.TruncateWidth(" "+sessionName(s), w), ""}
	add := func(labelKey, value string) {
		if value != "" {
			out = append(out, present.TruncateWidth("  "+m.cat.T(labelKey)+": "+present.Line(value), w))
		}
	}
	add("tui.detail.id", short(s.ID))
	add("tui.detail.surface", m.openedBy(s))
	add("tui.detail.core", s.Core)
	add("tui.detail.reach", m.reachName(s.Mode))
	state := s.Lifecycle
	if !s.Alive {
		state = m.cat.T("tui.state.stale")
	}
	add("tui.detail.state", state)
	return out
}

// renderDetail is the full-detail overlay (§5.4: o) for the focused row of any
// list screen — a server (with its fingerprint), a routing profile or a session
// — at the full width, the same on a wide and a narrow terminal.
func (m Model) renderDetail() string {
	var lines []string
	switch m.screen {
	case ScreenServers:
		lines = m.serverDetailFull()
	case ScreenRoutes:
		lines = m.routesDetail(m.width)
	case ScreenTunnels:
		lines = m.tunnelsDetail(m.width)
	}
	if len(lines) == 0 {
		lines = []string{" " + m.cat.T("tui.detail.none")}
	}
	body := fit(lines, m.height-1, m.width)
	body = append(body, m.pad(" "+m.cat.T("tui.detail.close")))
	return strings.Join(body, "\n")
}

// serverDetailFull is the focused server's detail at full width: everything the
// side panel shows plus the fingerprint.
func (m Model) serverDetailFull() []string {
	s, ok := m.focusedServer()
	if !ok {
		return nil
	}
	lines := []string{" " + m.cat.T("tui.detail.title", "name", present.Line(s.Name)), ""}
	add := func(labelKey, value string) {
		if value != "" {
			lines = append(lines, present.TruncateWidth("  "+m.cat.T(labelKey)+": "+present.Line(value), m.width))
		}
	}
	add("server.protocol", s.Protocol)
	if s.Host != "" {
		add("server.endpoint", domain.JoinHostPort(s.Host, s.Port))
	}
	add("server.transport", s.Transport)
	add("server.security", s.Security)
	if len(s.Cores) > 0 {
		add("server.cores", strings.Join(s.Cores, ", "))
	}
	if len(s.Unsupported) > 0 {
		add("server.unsupported", strings.Join(s.Unsupported, ", "))
	}
	if s.SubscriptionID == "" {
		add("tui.detail.source", s.Source)
	}
	add("tui.detail.subscription", m.subTitle(s.SubscriptionID, s.Subscription))
	add("server.fingerprint", s.Fingerprint)
	switch r, ok := m.latency[s.ID]; {
	case s.UDP:
		add("tui.detail.latency", m.cat.T("tui.lat.udp.why"))
	case ok && r.OK:
		add("tui.detail.latency", fmtLatency(r.LatencyMs))
	}
	return lines
}
