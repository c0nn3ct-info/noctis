package ui

import (
	"net"
	"net/url"
	"strings"

	tea "charm.land/bubbletea/v2"

	"noctis/internal/app"
	"noctis/internal/domain"
	"noctis/internal/present"
)

// The rules of one routing profile: the page behind a row of the Routes screen.
// A rule is a site, or a published list of them, and where it goes; the last row
// is every site no rule names. Each change is stored as it is made, and a session
// that runs by this profile takes them together, when the page is left: a
// reconnection for each of five sites in a row would be five breaks.

// screenRules is the page's place in the registry and the help. It is not a
// screen of its own — it has no tab and no digit — but its keys are not those of
// the list it opens from.
const screenRules Screen = 100

// place is where the reader is, as the registry, the palette and the help know it.
func (m Model) place() Screen {
	if m.rulesOn() {
		return screenRules
	}
	return m.screen
}

// ruleRow is one rule.
type ruleRow struct {
	to    string // proxy | direct | block
	kind  string // domain | geosite | geoip
	value string
}

// same reports whether two rules name the same sites, wherever they go.
func (r ruleRow) same(o ruleRow) bool {
	return r.kind == o.kind && strings.EqualFold(r.value, o.value)
}

// text is the rule as it is typed: a site's name, or a list with its kind.
func (r ruleRow) text() string {
	if r.kind == "domain" {
		return present.Line(r.value)
	}
	return r.kind + ":" + present.Line(r.value)
}

// edit is the rule as a change to the stored profile.
func (r ruleRow) edit(remove bool) app.RuleEdit {
	return app.RuleEdit{Bucket: r.to, Kind: r.kind, Value: r.value, Remove: remove}
}

// ruleDirections is where a rule can send its sites, in the order space and Tab
// step through them.
var ruleDirections = []string{"proxy", "direct", "block"}

// rulesPage is the open page.
type rulesPage struct {
	id   string // the profile, "" when the page is closed
	read bool   // its rules have arrived
	rows []ruleRow
	rest string // where the sites no rule names go: proxy | direct
	undo []ruleUndo
}

// ruleStore is the changes on their way to the store. They go one after another:
// two at once could be stored the other way round. It outlives the page, which
// can be left before the last of them is written.
type ruleStore struct {
	busy  string // the profile a change is being stored for, "" when none is
	queue []ruleEdits
	// dirty marks changes to the rules in use that are stored and that a live
	// session has not taken.
	dirty bool
}

// ruleEdits is changes to one profile.
type ruleEdits struct {
	id   string
	edit app.EditProfileInput
}

// pending reports whether a change to profile id has not been stored yet.
func (s ruleStore) pending(id string) bool {
	if s.busy == id {
		return true
	}
	for _, e := range s.queue {
		if e.id == id {
			return true
		}
	}
	return false
}

// ruleUndo takes one change back.
type ruleUndo struct {
	edit   app.EditProfileInput
	rows   []ruleRow
	rest   string
	cursor int
}

// ruleForm is the field a rule is typed into.
type ruleForm struct {
	open  bool
	input input
	to    string
	from  *ruleRow // the rule being changed, nil for a new one
}

func (m Model) rulesOn() bool { return m.screen == ScreenRoutes && m.rules.id != "" }

// rulesProfile is the profile whose rules are open.
func (m Model) rulesProfile() (app.ProfileSummary, bool) {
	for _, p := range m.profiles {
		if p.ID == m.rules.id {
			return p, true
		}
	}
	return app.ProfileSummary{}, false
}

// openFocusedRules opens the page for the profile under the cursor.
func (m Model) openFocusedRules() (tea.Model, tea.Cmd) {
	if m.refuse("profile.rules") {
		return m, nil
	}
	p, _ := m.focusedProfile()
	return m.openRules(p.ID)
}

func (m Model) openRules(id string) (Model, tea.Cmd) {
	m.rules = rulesPage{id: id}
	m.cursor, m.top = 0, 0
	return m, m.profileDetailCmd(id)
}

// closeRules goes back to the list of profiles, on the one the page was about.
func (m Model) closeRules() (Model, tea.Cmd) {
	id := m.rules.id
	m.rules, m.ruleForm = rulesPage{}, ruleForm{}
	m.cursor, m.top = 0, 0
	for i, p := range m.profiles {
		if p.ID == id {
			m.cursor = i
		}
	}
	m.clampCursor()
	return m.settleRules()
}

// settleRules restarts a live session whose rules have changed, once the page is
// closed and the last change is stored.
func (m Model) settleRules() (Model, tea.Cmd) {
	if !m.ruleStore.dirty || m.rules.id != "" || m.ruleStore.busy != "" || m.conn == nil || m.stopping {
		return m, nil
	}
	m.ruleStore.dirty = false
	m.say(m.cat.T("tui.flash.rules.reconnect"))
	next, cmd := m.reroute()
	return next.(Model), cmd
}

// rulesRead takes the profile's rules in. The rows keep the places they have: a
// rule moved to another group would otherwise jump from under the cursor. New
// ones come after them, in the order the groups are looked at.
func (m *Model) rulesRead(d app.ProfileDetail) {
	if d.ID != m.rules.id || m.ruleStore.pending(d.ID) {
		return
	}
	stored := rowsOf(d)
	left := make(map[ruleRow]bool, len(stored))
	for _, r := range stored {
		left[r] = true
	}
	rows := make([]ruleRow, 0, len(stored))
	for _, list := range [][]ruleRow{m.rules.rows, stored} {
		for _, r := range list {
			if left[r] {
				rows = append(rows, r)
				delete(left, r)
			}
		}
	}
	m.rules.rows, m.rules.rest, m.rules.read = rows, d.Final, true
	m.clampCursor()
}

// rulesReloaded is a fresh list of profiles arriving under the open page. Another
// program can have changed the profile, or removed it.
func (m Model) rulesReloaded() (tea.Model, tea.Cmd) {
	p, ok := m.rulesProfile()
	switch {
	case !ok:
		next, cmd := m.closeRules()
		next.warn(m.cat.T("tui.flash.rules.gone"))
		return next, cmd
	case m.rules.read && !m.ruleStore.pending(p.ID) && (p.Rules != len(m.rules.rows) || p.Final != m.rules.rest):
		return m, m.profileDetailCmd(p.ID)
	}
	return m, nil
}

// rowsOf is a profile's rules, group by group in the order a core looks at them.
func rowsOf(d app.ProfileDetail) []ruleRow {
	var out []ruleRow
	for _, dir := range domain.RuleOrder(d.RuleOrder).Directions() {
		to := string(dir)
		lists := map[string][3][]string{
			"proxy":  {d.ProxyDomains, d.ProxyGeosite, d.ProxyGeoIP},
			"direct": {d.DirectDomains, d.DirectGeosite, d.DirectGeoIP},
			"block":  {d.BlockDomains, d.BlockGeosite, d.BlockGeoIP},
		}[to]
		for i, kind := range []string{"domain", "geosite", "geoip"} {
			for _, v := range lists[i] {
				out = append(out, ruleRow{to, kind, v})
			}
		}
	}
	return out
}

// focusedRule is the rule under the cursor; ok is false on the last row, which is
// every other site.
func (m Model) focusedRule() (ruleRow, bool) {
	if m.cursor < 0 || m.cursor >= len(m.rules.rows) {
		return ruleRow{}, false
	}
	return m.rules.rows[m.cursor], true
}

// offRules is why the rules cannot be changed, or "".
func offRules(m Model) string {
	p, ok := m.rulesProfile()
	switch {
	case !m.rules.read:
		return m.cat.T("tui.profile.loading")
	case ok && p.Subscription != "":
		return m.cat.T("tui.off.rules.sub", "name", present.Line(p.Subscription))
	}
	return ""
}

// offNoRule is offRules for a key that needs a rule under the cursor.
func offNoRule(m Model) string {
	if why := offRules(m); why != "" {
		return why
	}
	if _, ok := m.focusedRule(); !ok {
		return m.cat.T("tui.off.rules.rest")
	}
	return ""
}

func offNoRuleUndo(m Model) string {
	if len(m.rules.undo) == 0 {
		return m.cat.T("tui.off.rules.undo")
	}
	return ""
}

// rulesCommand is the page's keys.
func (m Model) rulesCommand(k tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	ids := map[string]string{"a": "rule.add", " ": "rule.move", "space": "rule.move", "enter": "rule.edit", "e": "rule.edit",
		"d": "rule.remove", "u": "rule.undo", "R": "rule.use", "f": "rule.copy"}
	if id, ok := ids[k.String()]; ok && m.refuse(id) {
		return m, nil
	}
	switch k.String() {
	case "left", "h", "tab", "shift+tab":
		return m.closeRules()
	case "a":
		m.ruleForm = ruleForm{open: true, to: m.newRuleTo()}
		return m, nil
	case " ", "space":
		return m.moveRule()
	case "enter", "e":
		r, ok := m.focusedRule()
		if !ok {
			return m.moveRule()
		}
		m.ruleForm = ruleForm{open: true, to: r.to, from: &r, input: newInput(r.text(), false)}
		return m, nil
	case "d":
		return m.removeRule()
	case "u":
		return m.undoRule()
	case "R":
		return m.useRules()
	case "f":
		return m.askForkProfile()
	}
	return m.navigate(k), nil
}

// newRuleTo is where a new rule goes until the reader says otherwise: past the
// server when the rest goes through it, and through it when the rest does not. A
// rule that sends a site where it was going anyway is not what one is added for.
func (m Model) newRuleTo() string {
	if m.rules.rest == "proxy" {
		return "direct"
	}
	return "proxy"
}

// moveRule sends the focused row's sites to the next group.
func (m Model) moveRule() (tea.Model, tea.Cmd) {
	r, ok := m.focusedRule()
	if !ok {
		rest := "proxy"
		if m.rules.rest == "proxy" {
			rest = "direct"
		}
		return m.changeRules(app.EditProfileInput{Final: &rest}, m.rules.rows, rest, m.cursor)
	}
	to := r
	to.to = nextChoice(ruleDirections, r.to)
	return m.replaceRule(r, to)
}

// replaceRule puts one rule in another's place.
func (m Model) replaceRule(from, to ruleRow) (Model, tea.Cmd) {
	rows := make([]ruleRow, 0, len(m.rules.rows))
	edit := []app.RuleEdit{from.edit(true)}
	at := m.cursor
	for _, r := range m.rules.rows {
		switch {
		case r == from:
			at = len(rows)
			rows = append(rows, to)
		case r.same(to): // the same sites were named by another rule
			edit = append(edit, r.edit(true))
		default:
			rows = append(rows, r)
		}
	}
	return m.changeRules(app.EditProfileInput{Rules: append(edit, to.edit(false))}, rows, m.rules.rest, at)
}

// removeRule drops the focused rule. It asks nothing: `u` brings it back.
func (m Model) removeRule() (tea.Model, tea.Cmd) {
	gone, _ := m.focusedRule()
	rows := make([]ruleRow, 0, len(m.rules.rows))
	for _, r := range m.rules.rows {
		if r != gone {
			rows = append(rows, r)
		}
	}
	m, cmd := m.changeRules(app.EditProfileInput{Rules: []app.RuleEdit{gone.edit(true)}}, rows, m.rules.rest, m.cursor)
	m.say(m.cat.T("tui.flash.rules.removed", "rule", gone.text()))
	return m, cmd
}

// undoRule takes the last change back.
func (m Model) undoRule() (tea.Model, tea.Cmd) {
	last := m.rules.undo[len(m.rules.undo)-1]
	left := m.rules.undo[:len(m.rules.undo)-1]
	m, cmd := m.changeRules(last.edit, last.rows, last.rest, last.cursor)
	m.rules.undo = left
	m.say(m.cat.T("tui.flash.rules.undone"))
	return m, cmd
}

// useRules puts the profile in use, for a reader who has just written it.
func (m Model) useRules() (tea.Model, tea.Cmd) {
	p, ok := m.rulesProfile()
	switch {
	case !ok:
		return m, nil
	case !p.Active:
		return m, m.useProfileCmd(p)
	case m.effectiveRouting() != "rules":
		return m.setRouting("rules")
	}
	m.say(m.cat.T("tui.flash.rules.inUse", "name", present.Line(p.Name)))
	return m, nil
}

// maxRuleUndo bounds how many changes can be taken back.
const maxRuleUndo = 50

// changeRules shows the rules as they will be and sends the change to the store.
func (m Model) changeRules(edit app.EditProfileInput, rows []ruleRow, rest string, cursor int) (Model, tea.Cmd) {
	back := app.EditProfileInput{}
	was, is := make(map[ruleRow]bool, len(m.rules.rows)), make(map[ruleRow]bool, len(rows))
	for _, r := range m.rules.rows {
		was[r] = true
	}
	for _, r := range rows {
		is[r] = true
		if !was[r] {
			back.Rules = append(back.Rules, r.edit(true))
		}
	}
	for _, r := range m.rules.rows {
		if !is[r] {
			back.Rules = append(back.Rules, r.edit(false))
		}
	}
	if rest != m.rules.rest {
		before := m.rules.rest
		back.Final = &before
	}
	undo := append(append([]ruleUndo(nil), m.rules.undo...), ruleUndo{back, m.rules.rows, m.rules.rest, m.cursor})
	if len(undo) > maxRuleUndo {
		undo = undo[1:]
	}
	m.rules.undo, m.rules.rows, m.rules.rest = undo, rows, rest
	m.cursor = cursor
	m.clampCursor()
	// The list behind the page has the count and the rest too.
	profiles := append([]app.ProfileSummary(nil), m.profiles...)
	for i := range profiles {
		if profiles[i].ID == m.rules.id {
			profiles[i].Rules, profiles[i].Final = len(rows), rest
		}
	}
	m.profiles = profiles

	m.ruleStore.queue = append(append([]ruleEdits(nil), m.ruleStore.queue...), ruleEdits{m.rules.id, edit})
	return m.storeRules()
}

// rulesStoredMsg says how storing a change went.
type rulesStoredMsg struct {
	id     string
	detail app.ProfileDetail
	err    error
}

// storeRules sends what is waiting to the store, unless a change is on its way.
func (m Model) storeRules() (Model, tea.Cmd) {
	if m.ruleStore.busy != "" || m.svc == nil || len(m.ruleStore.queue) == 0 {
		return m, nil
	}
	svc, next := m.svc, m.ruleStore.queue[0]
	m.ruleStore.busy, m.ruleStore.queue = next.id, m.ruleStore.queue[1:]
	return m, func() tea.Msg {
		d, err := svc.EditProfile(next.id, next.edit)
		return rulesStoredMsg{id: next.id, detail: d, err: err}
	}
}

// rulesStored takes the store's answer: the next change goes, or, with none
// waiting, the page shows what is stored. A change that was refused leaves the
// page showing something that is not so, and it is read again; the changes after
// it to the same profile were made on top of it and go with it, while another
// profile's are nothing to do with it.
func (m Model) rulesStored(msg rulesStoredMsg) (tea.Model, tea.Cmd) {
	m.ruleStore.busy = ""
	if msg.err != nil {
		var rest []ruleEdits
		for _, e := range m.ruleStore.queue {
			if e.id != msg.id {
				rest = append(rest, e)
			}
		}
		m.ruleStore.queue = rest
		if m.rules.id == msg.id {
			m.rules.undo = nil
		}
		read := tea.Batch(m.profileDetailCmd(msg.id), m.reloadCmd())
		next, cmd := m.nextStored()
		next.warn(m.cat.T("tui.flash.rules.err", "error", present.Line(msg.err.Error())))
		return next, tea.Batch(read, cmd)
	}
	if m.inForce(msg.id) {
		m.ruleStore.dirty = true
	}
	m.profileDetail, m.profileDetailID = msg.detail, msg.id
	m.rulesRead(msg.detail)
	return m.nextStored()
}

// nextStored goes on after an answer: to the next change waiting, or to the
// session the stored ones are for.
func (m Model) nextStored() (Model, tea.Cmd) {
	if len(m.ruleStore.queue) > 0 {
		return m.storeRules()
	}
	return m.settleRules()
}

// inForce reports whether connections run by a profile's rules.
func (m Model) inForce(id string) bool {
	for _, p := range m.profiles {
		if p.ID == id {
			return p.Active && m.effectiveRouting() == "rules"
		}
	}
	return false
}

// The field a rule is typed into.

// ruleKey drives it: Tab says where the sites go, Enter stores.
func (m Model) ruleKey(k tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch k.String() {
	case "esc":
		m.ruleForm = ruleForm{}
		return m, nil
	case "tab":
		m.ruleForm.to = nextChoice(ruleDirections, m.ruleForm.to)
		return m, nil
	case "shift+tab":
		m.ruleForm.to = nextChoice(ruleDirections, nextChoice(ruleDirections, m.ruleForm.to))
		return m, nil
	case "enter":
		return m.submitRules()
	}
	m.ruleForm.input, _ = m.ruleForm.input.key(k)
	return m, nil
}

// submitRules stores what the field holds. A part that is no rule keeps the field
// open, where the note under it says which.
func (m Model) submitRules() (tea.Model, tea.Cmd) {
	typed, bad := readRules(m.ruleForm.input.value)
	if len(typed) == 0 || bad.text != "" || m.ruleForm.from != nil && len(typed) > 1 {
		return m, nil
	}
	for i := range typed {
		typed[i].to = m.ruleForm.to
	}
	from := m.ruleForm.from
	m.ruleForm = ruleForm{}
	where := m.cat.T("tui.rules.to." + typed[0].to)
	if from != nil {
		if typed[0] == *from {
			return m, nil
		}
		m, cmd := m.replaceRule(*from, typed[0])
		m.say(m.cat.T("tui.flash.rules.set", "rule", typed[0].text(), "where", where))
		return m, cmd
	}
	var edit []app.RuleEdit
	rows := append([]ruleRow(nil), m.rules.rows...)
	at, added := len(rows), 0
	for _, r := range typed {
		i := 0
		for i < len(rows) && !rows[i].same(r) {
			i++
		}
		switch {
		case i == len(rows):
			rows = append(rows, r)
		case rows[i] == r:
			if added == 0 {
				at = i // there already, and shown
			}
			continue
		default: // named by a rule that sends it elsewhere
			edit = append(edit, rows[i].edit(true))
			rows[i] = r
		}
		edit = append(edit, r.edit(false))
		at, added = i, added+1
	}
	if added == 0 {
		m.cursor = at
		m.clampCursor()
		m.say(m.cat.T("tui.flash.rules.have", "rule", typed[0].text(), "where", where))
		return m, nil
	}
	m, cmd := m.changeRules(app.EditProfileInput{Rules: edit}, rows, m.rules.rest, at)
	if added == 1 {
		m.say(m.cat.T("tui.flash.rules.set", "rule", rows[at].text(), "where", where))
	} else {
		m.say(m.cat.N("tui.flash.rules.added", added, "where", where))
	}
	return m, cmd
}

// badRule is a part of the field that is no rule, and why.
type badRule struct{ text, why string }

// readRules reads what was typed or pasted: names, addresses of pages and lists,
// separated by spaces or commas.
func readRules(text string) (rules []ruleRow, bad badRule) {
	for _, part := range strings.FieldsFunc(text, func(r rune) bool { return r == ',' || r == ';' || r == ' ' }) {
		r, why := readRule(part)
		if why != "" {
			return rules, badRule{present.Line(part), why}
		}
		dup := false
		for _, have := range rules {
			dup = dup || have.same(r)
		}
		if !dup {
			rules = append(rules, r)
		}
	}
	return rules, badRule{}
}

// readRule reads one part. A page's address gives its site, without the scheme,
// the port, the path and a leading www: a rule covers every name under its own,
// and the reader who copied an address meant the site.
func readRule(part string) (r ruleRow, why string) {
	part = strings.Trim(part, `"'<>`)
	kind, list, isList := strings.Cut(part, ":")
	switch kind = strings.ToLower(kind); {
	case isList && (kind == "geosite" || kind == "geoip"):
		list = strings.ToLower(list)
		if list == "" || strings.Trim(list, "abcdefghijklmnopqrstuvwxyz0123456789-_!@.") != "" {
			return r, "name"
		}
		return ruleRow{kind: kind, value: list}, ""
	case isList && (kind == "domain" || kind == "full"):
		part = list // the forms other clients write a name in
	}
	host := strings.TrimSuffix(strings.TrimPrefix(part, "||"), "^")
	if strings.Contains(host, "://") {
		if u, err := url.Parse(host); err == nil {
			host = u.Hostname()
		}
	} else if at := strings.IndexAny(host, "/#"); at >= 0 {
		host = host[:at]
	}
	if net.ParseIP(strings.Trim(host, "[]")) != nil {
		return r, "ip"
	}
	if h, port, ok := strings.Cut(host, ":"); ok && strings.Trim(port, "0123456789") == "" {
		host = h
	}
	host = strings.ToLower(strings.Trim(host, "."))
	if net.ParseIP(host) != nil {
		return r, "ip"
	}
	if rest, ok := strings.CutPrefix(host, "www."); ok && strings.Contains(rest, ".") {
		host = rest
	}
	if !hostName(host) {
		return r, "name"
	}
	return ruleRow{kind: "domain", value: host}, ""
}

// hostName reports whether s can be a host's name or a pattern of one. Letters of
// any alphabet do.
func hostName(s string) bool {
	if s == "" || len(s) > 253 || strings.Contains(s, "..") {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 0x80, r >= 'a' && r <= 'z', r >= '0' && r <= '9', strings.ContainsRune("-_.*?", r):
		default:
			return false
		}
	}
	return true
}

// The words.

// ruleWhat is the sites a rule names, in words.
func (m Model) ruleWhat(r ruleRow) string {
	switch {
	case r.kind == "geosite":
		return m.cat.T("tui.rules.what.geosite", "list", present.Line(r.value))
	case r.kind == "geoip":
		if country := present.CountryName(r.value); country != "" {
			return m.cat.T("tui.rules.what.country", "country", country)
		}
		return m.cat.T("tui.rules.what.geoip", "list", present.Line(r.value))
	case domain.HasWildcard(r.value):
		return m.cat.T("tui.rules.what.pattern", "pattern", present.Line(r.value))
	case !strings.Contains(r.value, "."):
		return m.cat.T("tui.rules.what.zone", "zone", present.Line(r.value))
	}
	return m.cat.T("tui.rules.what.site", "site", present.Line(r.value))
}

// ruleHidden is the rule that is looked at before r and names its site too, so
// that r decides nothing.
func (m Model) ruleHidden(r ruleRow) (ruleRow, bool) {
	if r.kind != "domain" || domain.HasWildcard(r.value) {
		return ruleRow{}, false
	}
	name := strings.ToLower(r.value)
	for _, dir := range domain.RuleOrder(m.profileDetail.RuleOrder).Directions() {
		if string(dir) == r.to {
			break
		}
		for _, o := range m.rules.rows {
			if o.to != string(dir) || o.kind != "domain" {
				continue
			}
			if v := strings.ToLower(o.value); name == v || strings.HasSuffix(name, "."+v) {
				return o, true
			}
		}
	}
	return ruleRow{}, false
}

// ruleSentence is what the focused row does.
func (m Model) ruleSentence() (string, tone) {
	if !m.rules.read {
		return m.cat.T("tui.profile.loading"), toneDim
	}
	r, ok := m.focusedRule()
	if !ok {
		key := "tui.rules.rest.what"
		if len(m.rules.rows) == 0 {
			key = "tui.rules.rest.first"
		}
		return m.cat.T(key, "where", m.cat.T("tui.rules.to."+m.rules.rest)), toneText
	}
	if o, hidden := m.ruleHidden(r); hidden {
		return m.cat.T("tui.rules.hidden", "rule", o.text(), "where", m.cat.T("tui.rules.to."+o.to)), toneWarn
	}
	if r.kind != "domain" && !domain.IsKnownGeo(r.kind, r.value) {
		return m.cat.T("tui.rules.unknown", "list", r.text()), toneWarn
	}
	return m.cat.T("tui.rules.sentence", "what", m.ruleWhat(r), "where", m.cat.T("tui.rules.to."+r.to)), toneText
}

// rulesTitle is the page's first line: whose rules these are, and whether
// anything runs by them.
func (m Model) rulesTitle(w int) string {
	p, _ := m.rulesProfile()
	name := m.cat.T("tui.rules.title", "name", present.Line(p.Name))
	note, noteTone := "", toneDim
	inForce := p.Active && m.effectiveRouting() == "rules"
	switch {
	case p.Subscription != "":
		note = m.cat.T("tui.rules.note.sub", "name", present.Line(p.Subscription))
	case inForce && m.conn != nil && m.ruleStore.dirty:
		note, noteTone = m.cat.T("tui.rules.note.later"), toneWarn
	case inForce:
		note = m.cat.T("tui.profile.active")
	default:
		note = m.cat.T("tui.rules.note.idle")
	}
	name = truncEllipsis(name, w-1)
	room := w - 1 - present.Width(name) - 3
	if room < 8 {
		return " " + m.paint(toneStrong, name)
	}
	return " " + m.paint(toneStrong, name) + m.paint(toneDim, " · ") + m.paint(noteTone, truncEllipsis(note, room))
}

// rulesBody is the page: whose rules, what the focused one does, then the rules
// and every other site.
func (m Model) rulesBody(w, n int) []string {
	sentence, t := m.ruleSentence()
	top := padLines([]string{m.rulesTitle(w), " " + m.paint(t, truncEllipsis(sentence, w-1))}, w, routingRows)
	whereW := 0
	for _, to := range ruleDirections {
		whereW = maxInt(whereW, present.Width(m.cat.T("tui.rules.to."+to)))
	}
	siteW := clamp(w-serverMarkW-2-whereW, 12, 48)
	out := []string{m.paint(toneDim, strings.Repeat(" ", serverMarkW)+padCol(m.colHead("tui.col.site"), siteW, false)+"  "+m.colHead("tui.col.goes"))}
	start, end := m.listWindow(m.rowCount())
	for i := start; i < end; i++ {
		focused := i == m.cursor
		site, to, siteTone := m.cat.T("tui.rules.rest"), m.rules.rest, toneDim
		if i < len(m.rules.rows) {
			site, to, siteTone = m.rules.rows[i].text(), m.rules.rows[i].to, toneText
		}
		whereTone := toneText
		switch to {
		case "direct":
			whereTone = toneDim
		case "block":
			whereTone = toneWarn
		}
		row := m.markCells(focused, toneGood, " ") +
			m.paintRow(focused, siteTone, padCol(truncEllipsis(site, siteW), siteW, false)+"  ") +
			m.paintRow(focused, whereTone, padCol(m.cat.T("tui.rules.to."+to), whereW, false))
		out = append(out, m.selectFlat(focused, row))
	}
	return append(top, padLines(out, w, n-routingRows)...)
}

// ruleNote is what the overlay says under the field: what is being read into it.
func (m Model) ruleNote(w int) ([]string, tone) {
	typed, bad := readRules(m.ruleForm.input.value)
	switch {
	case bad.text != "":
		return wrapWidth(m.cat.T("tui.rules.bad."+bad.why, "text", bad.text), w), toneWarn
	case len(typed) == 0:
		return wrapWidth(m.cat.T("tui.rules.add.what"), w), toneDim
	case len(typed) > 1 && m.ruleForm.from != nil:
		return wrapWidth(m.cat.T("tui.rules.one"), w), toneWarn
	case len(typed) > 1:
		return wrapWidth(m.cat.N("tui.rules.add.many", len(typed)), w), toneGood
	}
	r := typed[0]
	if r.kind != "domain" && !domain.IsKnownGeo(r.kind, r.value) {
		key, lists := "tui.rules.lists", listsLike(r)
		if len(lists) == 0 {
			key, lists = "tui.rules.lists.none", listsLike(ruleRow{kind: r.kind})
		}
		return wrapWidth(m.cat.T(key, "lists", strings.Join(lists, ", ")), w), toneDim
	}
	return wrapWidth(m.ruleWhat(r), w), toneGood
}

// listsLike is the published lists whose names begin as what is being typed does.
func listsLike(r ruleRow) []string {
	all := domain.KnownGeosite
	if r.kind == "geoip" {
		all = domain.KnownGeoIP
	}
	var out []string
	for _, name := range all {
		if strings.HasPrefix(name, r.value) {
			out = append(out, name)
		}
	}
	return out
}

// ruleNoteLines is the lines the note is given, so the box does not change height
// under what is typed.
const ruleNoteLines = 3

// ruleLines is the overlay's content at width w: the title, the field, what it is
// read as, and where the sites will go.
func (m Model) ruleLines(w int) []string {
	title := "tui.rules.add.title"
	if m.ruleForm.from != nil {
		title = "tui.rules.edit.title"
	}
	prompt := m.cat.T("tui.rules.add.prompt")
	lines := []string{
		m.paint(toneStrong, m.cat.T(title)), "",
		m.paint(toneKey, prompt) + m.paint(toneText, m.ruleForm.input.view(w-present.Width(prompt))), "",
	}
	note, t := m.ruleNote(w)
	for i := 0; i < ruleNoteLines; i++ {
		switch {
		case i >= len(note):
			lines = append(lines, "")
		case i == ruleNoteLines-1 && len(note) > ruleNoteLines:
			lines = append(lines, m.paint(t, truncEllipsis(note[i]+" "+note[i+1], w)))
		default:
			lines = append(lines, m.paint(t, note[i]))
		}
	}
	goes := ""
	for i, to := range ruleDirections {
		if i > 0 {
			goes += "   "
		}
		mark, label := " ", toneDim
		if to == m.ruleForm.to {
			mark, label = m.cardMark(false), toneStrong
		}
		goes += m.paint(toneGood, mark) + " " + m.paint(label, m.cat.T("tui.rules.to."+to))
	}
	return append(lines, goes, m.paint(toneDim, m.cat.T("tui.rules.add.tab")))
}

// renderRule draws the overlay on the flat path.
func (m Model) renderRule() string {
	lines := make([]string, 0, 10)
	for _, ln := range m.ruleLines(m.width - 2) {
		lines = append(lines, " "+ln)
	}
	body := fit(lines, m.height-1, m.width)
	body = append(body, m.pad(" "+m.buttonRowFlat(m.buttons())))
	return strings.Join(body, "\n")
}
