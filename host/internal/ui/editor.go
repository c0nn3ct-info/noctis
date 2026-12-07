package ui

import (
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
	m.editing, m.editTarget, m.editID, m.editFields = true, targetServer, s.ID, fields
	m.editCursor, m.editActive, m.editErr = 0, false, ""
	return m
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
	interval := "off"
	if sum.IntervalMs > 0 {
		interval = (time.Duration(sum.IntervalMs) * time.Millisecond).String()
	}
	m.editFields = []editField{
		{labelKey: "tui.edit.name", kind: editText, value: newInput(sum.Name, false)},
		{labelKey: "tui.edit.url", kind: editText, value: newInput(sum.URL, false)},
		{labelKey: "tui.edit.interval", kind: editText, value: newInput(interval, false)},
	}
	m.editing, m.editTarget, m.editID = true, targetSubscription, sum.ID
	m.editCursor, m.editActive, m.editErr = 0, false, ""
	return m
}

// subEditInput collects the subscription form, sending only rows that differ
// from what the fields opened with — a nil pointer leaves a field alone. The
// interval is parsed here; "off", "0" or an empty value turn automatic refresh
// off, and anything unparseable is left for the store to keep as it was.
func (m Model) subEditInput() app.EditSubscriptionInput {
	var in app.EditSubscriptionInput
	for _, f := range m.editFields {
		v := f.value.value
		switch f.labelKey {
		case "tui.edit.name":
			in.Name = &v
		case "tui.edit.url":
			in.URL = &v
		case "tui.edit.interval":
			t := strings.TrimSpace(v)
			switch t {
			case "", "off", "0":
				zero := time.Duration(0)
				in.Interval = &zero
			default:
				if d, err := time.ParseDuration(t); err == nil {
					in.Interval = &d
				}
			}
		}
	}
	return in
}

// editorKey drives the editor: the arrows and tab move between rows, Enter opens
// the focused one for typing, ^s applies, Esc closes. While a row is open for
// typing it takes every key (§5.4).
func (m Model) editorKey(k tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if m.editActive {
		switch k.String() {
		case "esc":
			m.editActive = false
			return m, nil
		case "enter":
			m.editActive = false
			return m, nil
		}
		next := m.editFields[m.editCursor]
		next.value, _ = next.value.key(k)
		fields := append([]editField(nil), m.editFields...)
		fields[m.editCursor] = next
		m.editFields = fields
		return m, nil
	}
	switch k.String() {
	case "esc":
		return m.closeEditor(), nil
	case "ctrl+s":
		if m.editTarget == targetSubscription {
			return m, m.applySubEditCmd()
		}
		return m, m.applyEditCmd()
	case "up", "k", "shift+tab":
		m.editCursor = m.prevEditable(-1)
		return m, nil
	case "down", "j", "tab":
		m.editCursor = m.prevEditable(1)
		return m, nil
	case "enter":
		if m.editFields[m.editCursor].kind != editFixed {
			m.editActive, m.editErr = true, ""
		}
		return m, nil
	}
	return m, nil
}

// prevEditable is the next row in the given direction, wrapping. A read-only row
// is still landed on: it is information the reader came to see, and skipping it
// would make the cursor jump for no visible reason.
func (m Model) prevEditable(step int) int {
	n := len(m.editFields)
	if n == 0 {
		return 0
	}
	return ((m.editCursor+step)%n + n) % n
}

// closeEditor throws the draft away.
func (m Model) closeEditor() Model {
	m.editing, m.editActive, m.editID, m.editFields, m.editErr = false, false, "", nil, ""
	m.editTarget = targetServer
	return m
}

// editInput collects the form into the app's edit, sending only what changed —
// so an untouched credential is not rewritten, and a protocol that has none is
// not asked to take one.
func (m Model) editInput() app.EditServerInput {
	var in app.EditServerInput
	for _, f := range m.editFields {
		if f.kind == editFixed {
			continue
		}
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

// editorLines is the form, for whichever renderer asked. style is nil for the
// flat path.
func (m Model) editorLines(w int, rs *richStyles) []string {
	paint := func(pick func(richStyles) styleFn, s string) string {
		if rs == nil {
			return s
		}
		return pick(*rs)(s)
	}
	dim := func(s string) string {
		return paint(func(r richStyles) styleFn { return func(v string) string { return r.dim.Render(v) } }, s)
	}
	text := func(s string) string {
		return paint(func(r richStyles) styleFn { return func(v string) string { return r.text.Render(v) } }, s)
	}
	title := func(s string) string {
		return paint(func(r richStyles) styleFn { return func(v string) string { return r.title.Render(v) } }, s)
	}
	bad := func(s string) string {
		return paint(func(r richStyles) styleFn { return func(v string) string { return r.red.Render(v) } }, s)
	}

	labelW := 12
	valW := w - labelW - 6
	if valW < 10 {
		valW = 10
	}
	titleKey := "tui.edit.title"
	if m.editTarget == targetSubscription {
		titleKey = "tui.subedit.title"
	}
	out := []string{title(m.cat.T(titleKey)), ""}
	for i, f := range m.editFields {
		label := padCol(m.cat.T(f.labelKey), labelW, false)
		var value string
		switch {
		case f.kind == editFixed && f.note:
			value = dim(truncEllipsis(f.fixed, valW))
		case f.kind == editFixed:
			value = dim(truncEllipsis(f.fixed, valW) + "  " + m.cat.T("tui.edit.readonly"))
		case i == m.editCursor && m.editActive:
			value = "[" + f.value.view(valW-2, nil) + "]"
		default:
			value = text(truncEllipsis(f.value.shown(), valW))
		}
		marker := "  "
		if i == m.editCursor {
			marker = title("▸ ")
			label = title(padCol(m.cat.T(f.labelKey), labelW, false))
		}
		out = append(out, marker+label+" "+value)
	}
	if m.editErr != "" {
		out = append(out, "", bad(m.cat.T("tui.settings.rejected", "error", present.Line(m.editErr))))
	}
	return out
}

// renderEdit draws the editor for the flat path: the form, then its buttons.
func (m Model) renderEdit() string {
	lines := make([]string, 0, len(m.editFields)+4)
	for _, ln := range m.editorLines(m.width-2, nil) {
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
