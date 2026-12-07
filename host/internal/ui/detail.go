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
	if m.cursor < 0 || m.cursor >= len(m.profiles) {
		return []string{"", " " + m.cat.T("tui.detail.none")}
	}
	p := m.profiles[m.cursor]
	out := []string{present.TruncateWidth(" "+present.Line(p.Name), w), ""}
	add := func(labelKey, value string) {
		if value != "" {
			out = append(out, present.TruncateWidth("  "+m.cat.T(labelKey)+": "+value, w))
		}
	}
	add("tui.detail.source", p.Source)
	add("tui.detail.rules", strconv.Itoa(p.Rules))
	add("tui.detail.final", p.Final)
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

// tunnelsDetail is the side panel for the focused session (§5.2): the registry
// record as this reader saw it.
func (m Model) tunnelsDetail(w int) []string {
	if m.cursor < 0 || m.cursor >= len(m.sessions) {
		return []string{"", " " + m.cat.T("tui.detail.none")}
	}
	s := m.sessions[m.cursor]
	out := []string{present.TruncateWidth(" "+short(s.ID), w), ""}
	add := func(labelKey, value string) {
		if value != "" {
			out = append(out, present.TruncateWidth("  "+m.cat.T(labelKey)+": "+value, w))
		}
	}
	surface := s.Surface
	if surface == surfaceBrowser {
		surface = m.cat.T("session.surface.browser")
	}
	add("tui.detail.surface", surface)
	add("tui.detail.core", s.Core)
	add("tui.detail.mode", strconv.Itoa(s.Mode))
	state := present.Line(s.Lifecycle)
	if !s.Alive {
		state = m.cat.T("status.stale")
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
			lines = append(lines, present.TruncateWidth("  "+m.cat.T(labelKey)+": "+value, m.width))
		}
	}
	add("server.protocol", s.Protocol)
	if s.Host != "" {
		add("server.endpoint", present.Line(domain.JoinHostPort(s.Host, s.Port)))
	}
	add("server.transport", s.Transport)
	add("server.security", s.Security)
	if len(s.Cores) > 0 {
		add("server.cores", strings.Join(s.Cores, ", "))
	}
	if len(s.Unsupported) > 0 {
		add("server.unsupported", strings.Join(s.Unsupported, ", "))
	}
	add("tui.detail.source", s.Source)
	add("tui.detail.subscription", s.Subscription)
	add("server.fingerprint", s.Fingerprint)
	if r, ok := m.latency[s.ID]; ok && r.OK {
		add("tui.col.latency", strconv.FormatInt(r.LatencyMs, 10)+"ms")
	}
	return lines
}
