package ui

import (
	"strings"

	tea "charm.land/bubbletea/v2"

	"noctis/internal/app"
	"noctis/internal/present"
)

// The Routes screen manages routing profiles (§5.2 row 2, §5.5: profile.*). The
// screen has two subjects and the case tells them apart, the way §5.4 sets out:
// a lowercase key acts on the profile under the cursor — select it, rename it,
// fork it, remove it — and an uppercase one acts on the screen, which is where
// the routing mode lives. That is why the mode moved from g/r/d to G/R/D when
// the profile keys arrived: `d` removes a row on every other screen and had to
// mean the same here.

// focusedProfile is the profile the cursor is on.
func (m Model) focusedProfile() (app.ProfileSummary, bool) {
	if m.rulesOn() {
		return m.rulesProfile() // the cursor is on its rules
	}
	if m.screen != ScreenRoutes || m.cursor < 0 || m.cursor >= len(m.profiles) {
		return app.ProfileSummary{}, false
	}
	return m.profiles[m.cursor], true
}

// ensureProfileDetail asks for the focused profile's rules when the panel is
// showing someone else's. It is a no-op once they match, so the cursor can rest
// on a row without re-reading it every tick.
func (m Model) ensureProfileDetail() tea.Cmd {
	p, ok := m.focusedProfile()
	if !ok || p.ID == m.profileDetailID {
		return nil
	}
	return m.profileDetailCmd(p.ID)
}

// selectFocusedProfile makes the focused profile the active one. On the profile
// that is already active it clears the selection instead, the same toggle Enter
// has on the servers screen — one key, and the second press undoes the first.
func (m Model) selectFocusedProfile() (tea.Model, tea.Cmd) {
	p, ok := m.focusedProfile()
	if !ok {
		return m, nil
	}
	return m, m.useProfileCmd(p)
}

// profileUsedMsg says a profile was put in use, or taken out of it, and what the
// routing is now: choosing a profile sets the mode as well, and giving one up
// brings back the mode it replaced.
type profileUsedMsg struct {
	name     string
	used     bool
	profiles []app.ProfileSummary
	routing  string
	err      error
}

// useProfileCmd toggles whether a profile is in use, off the update loop.
func (m Model) useProfileCmd(p app.ProfileSummary) tea.Cmd {
	svc := m.svc
	if svc == nil {
		return nil
	}
	return func() tea.Msg {
		msg := profileUsedMsg{name: present.Line(p.Name), used: !p.Active}
		if p.Active {
			msg.err = svc.ClearProfile()
		} else {
			msg.err = svc.SelectProfile(p.ID)
		}
		if msg.err != nil {
			return msg
		}
		if msg.profiles, msg.err = svc.ListProfiles(); msg.err != nil {
			return msg
		}
		msg.routing, msg.err = svc.RoutingMode()
		return msg
	}
}

// profileUsed takes the new profile and the routing that came with it, and
// restarts a live session so that it follows them.
func (m Model) profileUsed(msg profileUsedMsg) (tea.Model, tea.Cmd) {
	if msg.err != nil {
		m.warn(m.cat.T("tui.flash.routingErr", "error", present.Line(msg.err.Error())))
		return m, m.reloadCmd()
	}
	m.profiles, m.routing = msg.profiles, msg.routing
	m.routingGen++
	m.clampCursor()
	if msg.used {
		m.say(m.cat.T("tui.flash.profile.used", "name", msg.name))
	} else {
		m.say(m.cat.T("tui.flash.profile.unused", "name", msg.name))
	}
	return m.reroute()
}

// askNewProfile opens the field for a new profile's name.
func (m Model) askNewProfile() (tea.Model, tea.Cmd) {
	m.renaming, m.renameKind, m.renameID, m.renameInput, m.renameErr = true, renameNewProfile, "", newInput("", false), false
	return m, nil
}

// askRenameProfile opens the field on the focused profile's name.
func (m Model) askRenameProfile() (tea.Model, tea.Cmd) {
	p, ok := m.focusedProfile()
	if !ok {
		return m, nil
	}
	m.renaming, m.renameKind, m.renameID, m.renameInput, m.renameErr = true, renameProfile, p.ID, newInput(p.Name, false), false
	return m, nil
}

// askForkProfile opens the field for the name of the copy. The suggestion is
// the original's name with a suffix, so Enter alone is a working answer.
func (m Model) askForkProfile() (tea.Model, tea.Cmd) {
	p, ok := m.focusedProfile()
	if !ok {
		return m, nil
	}
	m.renaming, m.renameKind, m.renameID, m.renameErr = true, renameForkedFrom, p.ID, false
	m.renameInput = newInput(m.cat.T("tui.profile.copyName", "name", present.Line(p.Name)), false)
	return m, nil
}

// askRemoveProfile opens the confirmation for removing the focused profile. A
// profile is a rule set the user wrote, so it asks first (§5.8).
func (m Model) askRemoveProfile() (tea.Model, tea.Cmd) {
	p, ok := m.focusedProfile()
	if !ok {
		return m, nil
	}
	m.confirm, m.confirmID, m.confirmName = confirmRemoveProfile, p.ID, present.Line(p.Name)
	return m, nil
}

// submitProfileName runs whichever profile call the open field is filling in.
// An empty name is rejected here rather than sent, so the field stays open with
// what was typed (§5.7: input survives an error).
func (m Model) submitProfileName(value string) (tea.Model, tea.Cmd) {
	svc := m.svc
	if svc == nil {
		return m, nil
	}
	if strings.TrimSpace(value) == "" {
		m.renameErr = true
		return m, nil
	}
	switch m.renameKind {
	case renameNewProfile:
		return m, newProfileCmd(func() (app.ProfileSummary, error) { return svc.CreateProfile(value) })
	case renameForkedFrom:
		id := m.renameID
		return m, newProfileCmd(func() (app.ProfileSummary, error) { return svc.ForkProfile(id, value) })
	case renameProfile:
		id := m.renameID
		return m, profileCmd(func() error { return svc.RenameProfile(id, value) })
	}
	return m, nil
}

// removeProfileCmd removes one profile off the update loop.
func (m Model) removeProfileCmd(id string) tea.Cmd {
	svc := m.svc
	if svc == nil || id == "" {
		return nil
	}
	return profileCmd(func() error { return svc.RemoveProfiles([]string{id}) })
}

// profileRules is the focused profile's rules for the detail panel: each group's
// name and the sites under it, in the words the page of rules uses. A profile
// whose rules have not arrived yet says so rather than reading as one with none.
func (m Model) profileRules() []string {
	p, ok := m.focusedProfile()
	if !ok || p.Rules == 0 {
		return nil
	}
	if p.ID != m.profileDetailID {
		return []string{m.cat.T("tui.profile.loading")}
	}
	var out []string
	to := ""
	for _, r := range rowsOf(m.profileDetail) {
		if r.to != to {
			to = r.to
			out = append(out, m.cat.T("tui.rules.to."+to))
		}
		out = append(out, "  "+r.text())
	}
	return out
}

// askExportProfile opens the field for where to write the focused profile, with
// a name suggested from its own.
func (m Model) askExportProfile() (tea.Model, tea.Cmd) {
	p, ok := m.focusedProfile()
	if !ok {
		return m, nil
	}
	m.renaming, m.renameKind, m.renameID, m.renameErr = true, renameProfileOut, p.ID, false
	m.renameInput = newInput(profileFileName(p.Name), false)
	return m, nil
}

// askImportProfile opens the field for the file to read.
func (m Model) askImportProfile() (tea.Model, tea.Cmd) {
	m.renaming, m.renameKind, m.renameID, m.renameErr = true, renameProfileIn, "", false
	m.renameInput = newInput("", false)
	return m, nil
}

// profileFileName suggests a file for an export: the profile's name reduced to
// what a file name can hold, so Enter alone is a working answer.
func profileFileName(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(present.Line(name)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		case r == ' ' || r == '.':
			b.WriteByte('-')
		}
	}
	stem := strings.Trim(b.String(), "-")
	if stem == "" {
		stem = "profile"
	}
	return "noctis-profile-" + stem + ".json"
}
