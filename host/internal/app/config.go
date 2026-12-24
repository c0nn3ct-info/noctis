package app

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"noctis/internal/store"
)

// The durable preferences, read and written by name. One table drives get, set
// and the effective view, so a setting cannot be settable but unreadable, or
// listed with one name and set with another.

// Setting is one preference: how to read it, how to write it, and what values
// it takes.
type setting struct {
	// Get renders the current value as the string a user sees and sets.
	get func(*store.Preferences) string
	// Set parses and stores a value, or says why it will not.
	set func(*store.Preferences, string) error
	// Choices lists the accepted values, empty for a free-form one.
	choices []string
	// Help is one line on what it does.
	help string
	// Group is the form section it belongs to. Grouping is a presentation
	// concern the CLI never reads, but it belongs here beside the definition:
	// a setting added without a section would otherwise fall out of the form
	// silently.
	group string
}

// oneOf makes a setter that accepts only the listed values.
func oneOf(help string, choices []string, put func(*store.Preferences, string)) setting {
	return setting{
		get:     nil, // set below per field
		choices: choices,
		help:    help,
		set: func(p *store.Preferences, v string) error {
			for _, c := range choices {
				if v == c {
					put(p, v)
					return nil
				}
			}
			return fmt.Errorf("must be one of %s", strings.Join(choices, ", "))
		},
	}
}

func boolSetting(help string, put func(*store.Preferences, bool)) setting {
	return setting{
		choices: []string{"true", "false"},
		help:    help,
		set: func(p *store.Preferences, v string) error {
			b, err := strconv.ParseBool(v)
			if err != nil {
				return errors.New("must be true or false")
			}
			put(p, b)
			return nil
		},
	}
}

func portSetting(help string, put func(*store.Preferences, int), cur func(*store.Preferences) int) setting {
	return setting{
		help: help,
		get:  func(p *store.Preferences) string { return strconv.Itoa(cur(p)) },
		set: func(p *store.Preferences, v string) error {
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 || n > 65535 {
				return errors.New("must be a port from 0 to 65535 (0 is the one noctis picked)")
			}
			put(p, n)
			return nil
		},
	}
}

// settings is the whole table, the one place a preference is defined.
var settings = map[string]setting{}

func init() {
	reg := func(group, name string, s setting, get func(*store.Preferences) string) {
		if s.get == nil {
			s.get = get
		}
		s.group = group
		settings[name] = s
	}
	reg("connection", "preferredCore", oneOf("which core to prefer when several can run a server", []string{"auto", "sing-box", "xray", "mihomo"},
		func(p *store.Preferences, v string) { p.PreferredCore = v }), func(p *store.Preferences) string { return p.PreferredCore })
	reg("connection", "bindInterface", setting{help: "adapter to bind outbounds to: auto, none, or a name", set: func(p *store.Preferences, v string) error {
		p.BindInterface = v
		return nil
	}}, func(p *store.Preferences) string { return p.BindInterface })
	reg("library", "keepServerOnSubscriptionDrop", boolSetting("keep the connected server as a manual entry when a refresh drops it",
		func(p *store.Preferences, b bool) { p.KeepServerOnSubscriptionDrop = b }), func(p *store.Preferences) string { return boolStr(p.KeepServerOnSubscriptionDrop) })
	reg("library", "showLatency", boolSetting("measure and show server latency", func(p *store.Preferences, b bool) { p.ShowLatency = b }),
		func(p *store.Preferences) string { return boolStr(p.ShowLatency) })
	reg("interface", "speedUnit", oneOf("throughput unit for the traffic view", []string{"bytes", "bits"}, func(p *store.Preferences, v string) { p.SpeedUnit = v }),
		func(p *store.Preferences) string { return p.SpeedUnit })
	reg("interface", "language", setting{help: "interface language, or auto", set: func(p *store.Preferences, v string) error {
		p.Language = v
		return nil
	}}, func(p *store.Preferences) string { return orAutoStr(p.Language) })
	reg("interface", "theme", oneOf("interface theme; auto reads the terminal's background", []string{"auto", "dark", "light", "mono", "high-contrast"}, func(p *store.Preferences, v string) { p.Theme = v }),
		func(p *store.Preferences) string { return p.Theme })
	reg("interface", "color", oneOf("when to use colour", []string{"auto", "always", "never"}, func(p *store.Preferences, v string) { p.Color = v }),
		func(p *store.Preferences) string { return orAutoStr(p.Color) })
	reg("interface", "glyphs", oneOf("box-drawing and icons, or plain ASCII", []string{"unicode", "ascii"}, func(p *store.Preferences, v string) { p.Glyphs = v }),
		func(p *store.Preferences) string { return p.Glyphs })
	reg("interface", "mouse", boolSetting("respond to the mouse in the interface", func(p *store.Preferences, b bool) { p.Mouse = b }),
		func(p *store.Preferences) string { return boolStr(p.Mouse) })
	reg("interface", "motion", boolSetting("show progress animation", func(p *store.Preferences, b bool) { p.Motion = b }),
		func(p *store.Preferences) string { return boolStr(p.Motion) })
	reg("library", "clipboard", boolSetting("let the interface's y copy a server's share link, credentials included, to the clipboard", func(p *store.Preferences, b bool) { p.Clipboard = b }),
		func(p *store.Preferences) string { return boolStr(p.Clipboard) })
	reg("library", "fetchRoute", oneOf("how a subscription request leaves the machine: directly, through the running connection (refused when there is none), or auto: directly, and through the connection when the panel does not answer", []string{"auto", "direct", "tunnel"}, func(p *store.Preferences, v string) { p.FetchRoute = v }),
		func(p *store.Preferences) string { return orAutoStr(p.FetchRoute) })
	reg("connection", "defaultMode", oneOf("the system mode `up` and the interface start with: 0 (a listener only), 2 (the system proxy) or 3 (TUN)", []string{"0", "2", "3"}, func(p *store.Preferences, v string) { n, _ := strconv.Atoi(v); p.DefaultMode = n }),
		func(p *store.Preferences) string { return strconv.Itoa(p.DefaultMode) })
	reg("connection", "testConnection", boolSetting("ask for one page through the server after connecting, and every few minutes, to say whether it answers and which address sites see",
		func(p *store.Preferences, b bool) { p.NoConnectionCheck = !b }), func(p *store.Preferences) string { return boolStr(!p.NoConnectionCheck) })
	reg("connection", "tun.ipv6Policy", oneOf("how mode 3 (TUN) handles IPv6: carry it through the tunnel or block it", []string{"proxy", "block"}, func(p *store.Preferences, v string) { p.TUN.IPv6Policy = v }),
		func(p *store.Preferences) string { return orDefaultStr(p.TUN.IPv6Policy, "proxy") })
	reg("connection", "tun.lanPolicy", oneOf("how mode 3 (TUN) handles local addresses: follow the routing rules or bypass the tunnel", []string{"respect-rules", "bypass"}, func(p *store.Preferences, v string) { p.TUN.LANPolicy = v }),
		func(p *store.Preferences) string { return orDefaultStr(p.TUN.LANPolicy, "respect-rules") })
	reg("connection", "socksPort", portSetting("the port the local proxy listens on (0 is the one noctis picked the first time and uses since)",
		func(p *store.Preferences, n int) { p.Ports.SOCKS = n }, func(p *store.Preferences) int { return p.Ports.SOCKS }), nil)
	reg("connection", "httpPort", portSetting("xray's http listener port (0 is the one noctis picked the first time and uses since)",
		func(p *store.Preferences, n int) { p.Ports.HTTP = n }, func(p *store.Preferences) int { return p.Ports.HTTP }), nil)
}

func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

func orAutoStr(v string) string {
	if v == "" {
		return "auto"
	}
	return v
}

// orDefaultStr shows a named default for a preference stored empty.
func orDefaultStr(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

// SettingNames lists every configurable name, sorted.
func SettingNames() []string {
	out := make([]string, 0, len(settings))
	for name := range settings {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// ConfigEntry is one setting for the effective view.
type ConfigEntry struct {
	Name    string   `json:"name"`
	Value   string   `json:"value"`
	Choices []string `json:"choices,omitempty"`
	Help    string   `json:"help"`
	// Group is the section a form puts this setting in. The CLI ignores it; the
	// interface uses it to lay the preferences out as a form rather than one
	// long list, which is the difference between a table of names and a page a
	// reader can find something on.
	Group string `json:"group,omitempty"`
}

// ErrUnknownSetting names a setting that does not exist.
var ErrUnknownSetting = errors.New("no such setting")

// ErrBadValue marks a value a setting will not take, so a caller can tell a
// user's mistake (a usage error) from a store failure.
var ErrBadValue = errors.New("bad value")

// GetConfig reads one setting.
func (a *App) GetConfig(name string) (string, error) {
	s, ok := settings[name]
	if !ok {
		return "", fmt.Errorf("%w: %q (try `noctis config`)", ErrUnknownSetting, name)
	}
	st, err := a.Store.Read()
	if err != nil {
		return "", err
	}
	return s.get(&st.Preferences), nil
}

// SetConfig writes one setting, validating the value.
func (a *App) SetConfig(name, value string) (string, error) {
	s, ok := settings[name]
	if !ok {
		return "", fmt.Errorf("%w: %q (try `noctis config`)", ErrUnknownSetting, name)
	}
	var out string
	_, err := a.Store.Update(0, func(st *store.State) error {
		if err := s.set(&st.Preferences, value); err != nil {
			return fmt.Errorf("%w: %s %s", ErrBadValue, name, err)
		}
		out = s.get(&st.Preferences)
		return nil
	})
	if err != nil {
		return "", err
	}
	return out, nil
}

// EffectiveConfig is every setting with its current value, sorted.
func (a *App) EffectiveConfig() ([]ConfigEntry, error) {
	st, err := a.Store.Read()
	if err != nil {
		return nil, err
	}
	out := make([]ConfigEntry, 0, len(settings))
	for _, name := range SettingNames() {
		s := settings[name]
		out = append(out, ConfigEntry{Name: name, Value: s.get(&st.Preferences), Choices: s.choices, Help: s.help, Group: s.group})
	}
	return out, nil
}
