package ui

import (
	"errors"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"noctis/internal/app"
	"noctis/internal/domain"
	"noctis/internal/present"
)

// The server editor (§5.7). `e` used to open a one-line rename, which is the
// only edit a stored server had: an endpoint typed wrong, or a credential the
// panel published with a mistake in it, meant deleting the server and pasting a
// corrected link.
//
// It is a form with permanent labels, the same shape as the settings screen and
// aria2t's: what can be edited is a field, what cannot is shown anyway and said
// to be read-only, because a protocol or a transport the reader cannot change is
// still something they came here to check. Nothing is written until Apply, which
// is what §5.7 means by an edit of the active server not touching the running
// session — the session keeps the settings it started with either way, and the
// screen says so.
//
// A row is typed into as soon as the cursor is on it, and Enter applies the form,
// as in every other form here: a step that opened the row first was one more
// thing to know, and nothing on the screen told it. Only what was changed is sent,
// so a form opened to look at something writes nothing.
//
// Credentials are masked. The value is in the store in the clear, so this is not
// secrecy from the machine; it is secrecy from the room.

// editTarget is what the editor is editing: a server, or the subscription its
// servers group under. The form machinery — rows, cursor, typing, apply — is the
// same; only what a row means and where the apply goes differ.
type editTarget int

const (
	targetServer editTarget = iota
	targetSubscription
)

// editKind is how one row of the editor behaves.
type editKind int

const (
	editText   editKind = iota // an editable value
	editSecret                 // an editable value, drawn as stars
	editFixed                  // shown, not editable
)

// editField is one row of the editor.
type editField struct {
	labelKey string
	kind     editKind
	value    input
	was      string // what the row opened with
	// fixed is the text of a read-only row. note suppresses the "read-only" tag
	// on a row that is a reason rather than a value someone might try to change.
	fixed string
	note  bool
}

// openEditor loads the focused server in full and builds its form. The full
// record is needed because the summary hides credentials, which is exactly what
// an editor has to be able to correct.
func (m Model) openEditor() (tea.Model, tea.Cmd) {
	s, ok := m.focusedServer()
	if !ok {
		return m, nil
	}
	return m, m.serverDetailCmd(s.ID)
}

// buildEditor turns a stored server into the form's rows.
func (m Model) buildEditor(s *domain.Server) Model {
	fields := []editField{
		{labelKey: "tui.edit.name", kind: editText, value: newInput(s.Name, false)},
		{labelKey: "tui.edit.protocol", kind: editFixed, fixed: string(s.Protocol)},
		{labelKey: "tui.edit.address", kind: editText, value: newInput(s.Host, false)},
		{labelKey: "tui.edit.port", kind: editText, value: newInput(strconv.Itoa(s.Port), false)},
	}
	// Only the credential this protocol actually has: a uuid box on a
	// shadowsocks server would be a field nothing reads.
	if s.UUID != "" {
		fields = append(fields, editField{labelKey: "tui.edit.uuid", kind: editSecret, value: newInput(s.UUID, true)})
	}
	if s.Password != "" {
		fields = append(fields, editField{labelKey: "tui.edit.password", kind: editSecret, value: newInput(s.Password, true)})
	}
	if s.User != "" {
		fields = append(fields, editField{labelKey: "tui.edit.user", kind: editText, value: newInput(s.User, false)})
	}
	if s.PrivateKey != "" {
		fields = append(fields, editField{labelKey: "tui.edit.privateKey", kind: editSecret, value: newInput(s.PrivateKey, true)})
	}
	// Transport and security are shown, not edited: they are structured records
	// a form of six boxes could not honestly represent, and a reader opening the
	// editor still wants to see what they are. An unsupported transport shows
	// the token the panel actually sent, as §5.7 asks.
	if s.Transport != nil {
		kind, note := string(s.Transport.Kind), false
		if s.Transport.Type != "" {
			kind, note = s.Transport.Type+"  "+m.cat.T("tui.edit.unsupportedToken"), true
		}
		if kind != "" {
			fields = append(fields, editField{labelKey: "tui.edit.transport", kind: editFixed, note: note, fixed: present.Line(kind)})
		}
	}
	if s.Security != nil && s.Security.Kind != "" {
		fields = append(fields, editField{labelKey: "tui.edit.security", kind: editFixed, fixed: string(s.Security.Kind)})
	}
	if len(s.Unsupported) > 0 {
		fields = append(fields, editField{labelKey: "tui.edit.unsupported", kind: editFixed, note: true,
			fixed: present.Line(strings.Join(s.Unsupported, "; "))})
	}
	return m.openForm(targetServer, s.ID, fields)
}

// openForm puts a form on the screen with the cursor in its first row.
func (m Model) openForm(target editTarget, id string, fields []editField) Model {
	for i := range fields {
		fields[i].was = fields[i].value.value
	}
	m.editing, m.editTarget, m.editID, m.editFields = true, target, id, fields
	m.editCursor, m.editErr = 0, ""
	return m
}

// changed reports whether the reader has changed a row.
func (f editField) changed() bool { return f.kind != editFixed && f.value.value != f.was }

// draft is the rows that were changed.
func (m Model) draft() []editField {
	var out []editField
	for _, f := range m.editFields {
		if f.changed() {
			out = append(out, f)
		}
	}
	return out
}

// editRow is the row the cursor is on, ok false when it takes no typing.
func (m Model) editRow() (editField, bool) {
	if m.editCursor < 0 || m.editCursor >= len(m.editFields) {
		return editField{}, false
	}
	f := m.editFields[m.editCursor]
	return f, f.kind != editFixed
}

// setEditRow stores the row under the cursor after a change. The form is the
// model's own, so it is copied rather than written into.
func (m *Model) setEditRow(value input) {
	fields := append([]editField(nil), m.editFields...)
	fields[m.editCursor].value = value
	m.editFields, m.editErr = fields, ""
}

// openSubEditor loads the selected subscription in full and builds its form. The
// URL and interval it edits are not in the library snapshot, so they are read
// off the update loop the same way a server's credentials are.
func (m Model) openSubEditor() (tea.Model, tea.Cmd) {
	key := m.selectedSubKey()
	if !strings.HasPrefix(key, "sub:") {
		// The manual bucket is not a subscription: there is nothing to edit.
		return m, nil
	}
	return m, m.subDetailCmd(strings.TrimPrefix(key, "sub:"))
}

// buildSubEditor turns a subscription into the form's rows: its name, the URL it
// fetches from, and the refresh interval. Re-pointing the URL does not fetch;
// the next refresh reconciles the library against it (§5.7 for servers, the same
// rule here).
func (m Model) buildSubEditor(sum app.SubscriptionSummary) Model {
	return m.openForm(targetSubscription, sum.ID, []editField{
		{labelKey: "tui.edit.name", kind: editText, value: newInput(subName(sum), false)},
		{labelKey: "tui.edit.url", kind: editText, value: newInput(sum.URL, false)},
		{labelKey: "tui.edit.interval", kind: editText, value: newInput(formatInterval(time.Duration(sum.IntervalMs)*time.Millisecond), false)},
	})
}

// formatInterval is how often a subscription is fetched, the way it is typed.
func formatInterval(d time.Duration) string {
	const day = 24 * time.Hour
	switch {
	case d <= 0:
		return "off"
	case d%day == 0:
		return strconv.Itoa(int(d/day)) + "d"
	case d%time.Hour == 0:
		return strconv.Itoa(int(d/time.Hour)) + "h"
	case d%time.Minute == 0:
		return strconv.Itoa(int(d/time.Minute)) + "m"
	}
	return d.String()
}

// parseInterval reads one back: a number of days, hours or minutes, written short
// or out, or a word for never.
func parseInterval(s string) (time.Duration, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	switch s {
	case "", "off", "0", "never":
		return 0, true
	}
	number := strings.TrimRight(s, "abcdefghijklmnopqrstuvwxyz")
	if n, err := strconv.Atoi(strings.TrimSpace(number)); err == nil && n >= 0 && n <= 10_000 {
		unit := time.Duration(0)
		switch s[len(number):] {
		case "d", "day", "days":
			unit = 24 * time.Hour
		case "h", "hour", "hours":
			unit = time.Hour
		case "m", "min", "minute", "minutes":
			unit = time.Minute
		}
		return time.Duration(n) * unit, unit != 0
	}
	d, err := time.ParseDuration(s)
	return d, err == nil && d >= 0
}

// subEditInput collects the subscription form: the rows that were changed, a nil
// pointer leaving the rest alone. An interval that is not one is refused here,
// where it was typed: the store would only have been told nothing about it.
func (m Model) subEditInput() (app.EditSubscriptionInput, error) {
	var in app.EditSubscriptionInput
	for _, f := range m.draft() {
		v := f.value.value
		switch f.labelKey {
		case "tui.edit.name":
			in.Name = &v
		case "tui.edit.url":
			in.URL = &v
		case "tui.edit.interval":
			d, ok := parseInterval(v)
			if !ok {
				return in, errors.New(m.cat.T("tui.edit.interval.bad", "value", present.Line(v)))
			}
			in.Interval = &d
		}
	}
	return in, nil
}

// editorKey drives the editor: the arrows and Tab move between the rows that can be
// changed, Enter applies, Esc leaves without. Everything else is typed into the row
// under the cursor (§5.4).
func (m Model) editorKey(k tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch k.String() {
	case "esc":
		if len(m.draft()) > 0 {
			m.say(m.cat.T("tui.flash.edit.dropped"))
		}
		return m.closeEditor(), nil
	case "enter", "ctrl+s":
		return m.applyForm()
	case "up", "shift+tab":
		m.editCursor = m.nextEditable(-1)
		return m, nil
	case "down", "tab":
		m.editCursor = m.nextEditable(1)
		return m, nil
	}
	if f, ok := m.editRow(); ok {
		if value, changed := f.value.key(k); changed || value.cursor != f.value.cursor {
			m.setEditRow(value)
		}
	}
	return m, nil
}

// applyForm sends what was changed, or closes a form nothing was changed in.
func (m Model) applyForm() (tea.Model, tea.Cmd) {
	if len(m.draft()) == 0 {
		m.say(m.cat.T("tui.flash.edit.same"))
		return m.closeEditor(), nil
	}
	if m.editTarget != targetSubscription {
		return m, m.applyEditCmd()
	}
	in, err := m.subEditInput()
	if err != nil {
		m.editErr = err.Error()
		return m, nil
	}
	return m, m.applySubEditCmd(in)
}

// nextEditable is the next row in the given direction that can be changed,
// wrapping. The rows that cannot are there to be read, and a cursor on one would
// be a place where typing does nothing.
func (m Model) nextEditable(step int) int {
	n := len(m.editFields)
	for i, at := 0, m.editCursor; i < n; i++ {
		if at = ((at+step)%n + n) % n; m.editFields[at].kind != editFixed {
			return at
		}
	}
	return m.editCursor
}

// closeEditor throws the draft away.
func (m Model) closeEditor() Model {
	m.editing, m.editID, m.editFields, m.editErr = false, "", nil, ""
	m.editTarget = targetServer
	return m
}

// editInput collects the form into the app's edit, sending only what changed —
// so an untouched credential is not rewritten, and a protocol that has none is
// not asked to take one.
func (m Model) editInput() app.EditServerInput {
	var in app.EditServerInput
	for _, f := range m.draft() {
		v := f.value.value
		switch f.labelKey {
		case "tui.edit.name":
			in.Name = &v
		case "tui.edit.address":
			in.Host = &v
		case "tui.edit.port":
			if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
				in.Port = &n
			} else {
				bad := -1
				in.Port = &bad // let the app name the refusal, in its own words
			}
		case "tui.edit.uuid":
			in.UUID = &v
		case "tui.edit.password":
			in.Password = &v
		case "tui.edit.user":
			in.User = &v
		case "tui.edit.privateKey":
			in.PrivateKey = &v
		}
	}
	return in
}

// editorLines is the form at width w.
func (m Model) editorLines(w int) []string {
	labelW := 12
	valW := w - labelW - 6
	if valW < 10 {
		valW = 10
	}
	titleKey := "tui.edit.title"
	if m.editTarget == targetSubscription {
		titleKey = "tui.subedit.title"
	}
	out := []string{m.paint(toneStrong, m.cat.T(titleKey)), ""}
	for i, f := range m.editFields {
		label := padCol(m.cat.T(f.labelKey), labelW, false)
		var value string
		switch {
		case f.kind == editFixed && f.note:
			value = m.paint(toneDim, truncEllipsis(f.fixed, valW))
		case f.kind == editFixed:
			value = m.paint(toneDim, truncEllipsis(f.fixed, valW)+"  "+m.cat.T("tui.edit.readonly"))
		case i == m.editCursor:
			value = m.paint(toneKey, "[") + m.paint(toneText, f.value.view(valW-2)) + m.paint(toneKey, "]")
		default:
			value = m.paint(toneText, truncEllipsis(f.value.shown(), valW))
		}
		marker := "  "
		if i == m.editCursor {
			marker = m.paint(toneKey, m.caretMark())
			label = m.paint(toneStrong, label)
		} else {
			label = m.paint(toneText, label)
		}
		out = append(out, marker+label+" "+value)
	}
	if m.editErr == "" {
		return append(out, m.editHint(w)...)
	}
	out = append(out, "")
	for _, ln := range wrapWidth(m.cat.T("tui.settings.rejected", "error", present.Line(m.editErr)), w) {
		out = append(out, m.paint(toneBad, ln))
	}
	return out
}

// editHint is what the row under the cursor is for, where its name does not say.
// It takes as many lines whichever row that is, so the form does not change size
// under the cursor.
func (m Model) editHint(w int) []string {
	var hint []string
	most := 0
	for i, f := range m.editFields {
		key, ok := editHints[f.labelKey]
		if !ok || m.editTarget != targetSubscription {
			continue
		}
		lines := wrapWidth(m.cat.T(key), w)
		most = maxInt(most, len(lines))
		if i == m.editCursor {
			hint = lines
		}
	}
	if most == 0 {
		return nil
	}
	out := make([]string, most+1)
	for i, ln := range hint {
		out[i+1] = m.paint(toneDim, ln)
	}
	return out
}

var editHints = map[string]string{
	"tui.edit.name":     "tui.edit.name.hint",
	"tui.edit.url":      "tui.edit.url.hint",
	"tui.edit.interval": "tui.edit.interval.hint",
}

// renderEdit draws the editor for the flat path: the form, then its buttons.
func (m Model) renderEdit() string {
	lines := make([]string, 0, len(m.editFields)+4)
	for _, ln := range m.editorLines(m.width - 2) {
		lines = append(lines, " "+ln)
	}
	body := fit(lines, m.height-1, m.width)
	return strings.Join(append(body, m.pad(" "+m.buttonRowFlat(m.buttons()))), "\n")
}

// editFlash says what the apply did beyond taking the fields: a share link that
// stopped describing the server, a subscription the server had to leave, and a
// running session that keeps the settings it started with (§5.7).
func (m Model) editFlash(res app.EditResult) string {
	parts := []string{m.cat.T("tui.flash.edited", "name", present.Line(res.Server.Name))}
	if res.LinkDropped {
		parts = append(parts, m.cat.T("tui.flash.edited.link"))
	}
	if res.Detached {
		parts = append(parts, m.cat.T("tui.flash.edited.detached"))
	}
	if m.conn != nil && m.connMeta.ServerID == res.Server.ID {
		parts = append(parts, m.cat.T("tui.flash.edited.session"))
	}
	return strings.Join(parts, " ")
}
