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
	svc := m.svc
	if svc == nil {
		return m, nil
	}
	if p.Active {
		return m, profileCmd(svc.ClearProfile)
	}
	return m, profileCmd(func() error { return svc.SelectProfile(p.ID) })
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
		return m, profileCmd(func() error { return svc.CreateProfile(value) })
	case renameForkedFrom:
		id := m.renameID
		return m, profileCmd(func() error { return svc.ForkProfile(id, value) })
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

// profileRules is the focused profile's rules for the detail panel, bucket by
// bucket, each line "bucket kind value". A profile whose rules have not arrived
// yet says so rather than reading as a profile with none.
func (m Model) profileRules() []string {
	p, ok := m.focusedProfile()
	if !ok {
		return nil
	}
	if p.ID != m.profileDetailID {
		if p.Rules == 0 {
			return nil
		}
		return []string{m.cat.T("tui.profile.loading")}
	}
	d := m.profileDetail
	var out []string
	add := func(bucketKey, kindKey string, values []string) {
		for _, v := range values {
			out = append(out, m.cat.T(bucketKey)+" "+m.cat.T(kindKey)+" "+present.Line(v))
		}
	}
	add("tui.bucket.proxy", "tui.rule.domain", d.ProxyDomains)
	add("tui.bucket.proxy", "tui.rule.geosite", d.ProxyGeosite)
	add("tui.bucket.proxy", "tui.rule.geoip", d.ProxyGeoIP)
	add("tui.bucket.direct", "tui.rule.domain", d.DirectDomains)
	add("tui.bucket.direct", "tui.rule.geosite", d.DirectGeosite)
	add("tui.bucket.direct", "tui.rule.geoip", d.DirectGeoIP)
	add("tui.bucket.block", "tui.rule.domain", d.BlockDomains)
	add("tui.bucket.block", "tui.rule.geosite", d.BlockGeosite)
	add("tui.bucket.block", "tui.rule.geoip", d.BlockGeoIP)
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
