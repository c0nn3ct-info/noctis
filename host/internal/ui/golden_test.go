package ui

import (
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	xansi "github.com/charmbracelet/x/ansi"

	"noctis/internal/app"
	"noctis/internal/domain"
	"noctis/internal/i18n"
	"noctis/internal/present"
	"noctis/internal/privileged"
	"noctis/internal/store"
)

// The golden grid (§10.3): a deterministic frame is a function of
// (state, viewport, capabilities, theme, locale). Each case names one point in
// that space and its rendered frame is checked byte-for-byte against a file in
// testdata/golden. A golden is never accepted on its own: run
// `go test ./internal/ui -update` and review the diff like any other change.
//
// The frame is self-contained — the styles read the profile's colour level, not
// the process's terminal — so the same test binary produces the same bytes on a
// pipe and on a TTY, and the colour axis is real without a PTY.
var update = flag.Bool("update", false, "rewrite the golden frames")

// The fixtures the whole grid is built from: a spread of the states a screen
// can show, with stable ids and ASCII names so the layout goldens stay readable
// and a single wide/emoji case (below) localises any width-library churn.
var (
	goldenServers = []app.ServerSummary{
		{ID: "aaaa1111", Name: "nl-ams-1", Protocol: "vless", Host: "nl.example.net", Port: 443,
			Cores: []string{"sing-box", "xray"}, Source: "subscription", SubscriptionID: "s-acme", Subscription: "acme", Selected: true},
		{ID: "bbbb2222", Name: "de-fra-2", Protocol: "shadowsocks", Host: "de.example.net", Port: 8388,
			Cores: []string{"sing-box"}, Source: "manual"},
		{ID: "cccc3333", Name: "jp-tyo-3", Protocol: "trojan", Host: "jp.example.net", Port: 443,
			Unsupported: []string{"no core runs this"}, Source: "subscription", SubscriptionID: "s-acme", Subscription: "acme"},
		{ID: "dddd4444", Name: "us-nyc-4", Protocol: "vmess", Host: "us.example.net", Port: 443,
			Cores: []string{"xray"}, Source: "manual"},
	}
	goldenProfiles = []app.ProfileSummary{
		{ID: "p1", Name: "default", Source: "user", Active: true, Rules: 12, Final: "proxy"},
		{ID: "p2", Name: "work", Source: "imported", Rules: 40, Subscription: "acme"},
		{ID: "p3", Name: "direct-all", Source: "system", Rules: 0, Final: "direct"},
	}
	goldenConfig = []app.ConfigEntry{
		{Group: "connection", Name: "preferredCore", Value: "auto", Choices: []string{"auto", "sing-box", "xray"}, Help: "which core to prefer when several can run a server"},
		{Group: "connection", Name: "socksPort", Value: "1080", Help: "the listener port modes 2 and 3 hold (0 picks a free one)"},
		{Group: "library", Name: "showLatency", Value: "true", Choices: []string{"true", "false"}, Help: "measure and show server latency"},
		{Group: "library", Name: "clipboard", Value: "false", Choices: []string{"true", "false"}, Help: "let y copy a share link, credentials included"},
		{Group: "interface", Name: "theme", Value: "dark", Choices: []string{"auto", "dark", "light", "mono", "high-contrast"}, Help: "interface theme; auto reads the terminal's background"},
		{Group: "interface", Name: "glyphs", Value: "unicode", Choices: []string{"unicode", "ascii"}, Help: "box-drawing and icons, or plain ASCII"},
	}
	goldenSessions = []Session{
		{ID: "5e55i0n1", Surface: "run", Core: "sing-box", Mode: 0, Lifecycle: "active", Alive: true},
		{ID: "dead5e55", Surface: "system", Core: "xray", Mode: 2, Lifecycle: "active", Alive: false},
	}
)

// seedTraffic fills the speed history with a deterministic ramp, so the traffic
// goldens capture the sparklines rather than the two-line pre-history view.
func seedTraffic(m *Model) {
	for i := 0; i < 24; i++ {
		down := int64((i%8 + 1)) * 131_072
		m.downHist.push(down)
		m.upHist.push(down / 8)
	}
}

// base seeds a model with every screen's data, so a case need only set the
// screen, the viewport and whatever state it exercises.
func base(prof present.Profile, w, h int) Model {
	return New(i18n.Default, prof).WithSize(w, h).WithMode(0).WithRouting("rules").
		WithServers(goldenServers).WithProfiles(goldenProfiles).
		WithConfig(goldenConfig).WithSessions(goldenSessions)
}

// connected attaches a live session on the first server, so the header reads
// CONNECTED and its row reads ACTIVE.
// rulesStates is the page of one profile's rules in each state it has.
func rulesStates(m Model) map[string]Model {
	profiles := append([]app.ProfileSummary(nil), goldenProfiles...)
	profiles[1].Subscription = "acme"
	m = m.WithProfiles(profiles)
	m.screen = ScreenRoutes
	open := func(id string, d app.ProfileDetail) Model {
		o, _ := m.openRules(id)
		d.ID = id
		next, _ := o.Update(profileDetailMsg{id: id, detail: d})
		return next.(Model)
	}
	home := app.ProfileDetail{ProfileSummary: app.ProfileSummary{Final: "direct"},
		ProxyDomains: []string{"youtube.com", "news.example.org"}, ProxyGeosite: []string{"netflix"},
		DirectDomains: []string{"example.org", "*.ru"}, DirectGeoIP: []string{"ru"}, BlockDomains: []string{"ads.example.net"}}
	page := open(profiles[0].ID, home)
	page.cursor = 3
	covered, rest, live := page, page, connected(page, "sing-box")
	covered.cursor = 4
	rest.cursor = 7
	live.ruleStore.dirty = true
	add, typed, bad, edit := page, page, page, page
	add.ruleForm = ruleForm{open: true, to: "proxy"}
	typed.ruleForm = ruleForm{open: true, to: "direct", input: newInput("https://www.example.com/a/page?x=1", false)}
	bad.ruleForm = ruleForm{open: true, to: "proxy", input: newInput("example.com 10.0.0.1", false)}
	edit.ruleForm = ruleForm{open: true, to: "block", from: &ruleRow{"block", "geosite", "ads"}, input: newInput("geosite:category", false)}
	return map[string]Model{
		"page": page, "covered": covered, "rest": rest, "live": live,
		"empty":        open(profiles[2].ID, app.ProfileDetail{ProfileSummary: app.ProfileSummary{Final: "direct"}}),
		"subscription": open(profiles[1].ID, home),
		"add":          add, "typed": typed, "bad": bad, "edit": edit,
	}
}

func connected(m Model, core string) Model {
	m.conn = newFakeConn("nl-ams-1")
	m.connMeta = ConnMeta{ServerID: "aaaa1111", Server: "nl-ams-1", Core: core,
		Endpoints: []string{"socks5://127.0.0.1:1080"}, Mode: 0}
	return m
}

var (
	plainASCII   = present.Profile{Plain: true, Glyphs: present.GlyphASCII}
	plainUnicode = present.Profile{Plain: true, Glyphs: present.GlyphUnicode}
	richDark     = present.Profile{Color: present.ColorTrue, Glyphs: present.GlyphUnicode, Theme: "dark"}
)

// themed is a coloured profile, so a golden captures the ANSI a theme emits.
func themedProfile(name string) present.Profile {
	return present.Profile{Color: present.Color256, Glyphs: present.GlyphUnicode, Theme: name}
}

// goldenNow is the grid's clock, and goldenSubs the subscription seen from it:
// fetched two hours ago, with most of its traffic gone and three days left.
var (
	goldenNow  = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	goldenSubs = []app.SubscriptionSummary{{
		ID: "s-acme", Name: "acme", URL: "https://panel.example/sub", Servers: 2,
		LastAttemptAt: goldenNow.Add(-2 * time.Hour).Unix(), LastSucceededAt: goldenNow.Add(-2 * time.Hour).Unix(),
		Usage: &domain.Usage{Upload: 2 << 30, Download: 93 << 30, Total: 100 << 30, Expire: goldenNow.Add(80 * time.Hour).Unix()},
	}}
)

// cardStates is every state the connection card has, over one model.
func cardStates(m Model) map[string]Model {
	m = m.WithClock(goldenNow)
	live := func(mode int) Model {
		c := connected(m, "sing-box")
		c.mode, c.connMeta.Mode, c.connectedAt = mode, mode, goldenNow.Add(-83*time.Minute)
		return c
	}
	connecting := m
	connecting.connecting, connecting.connectID, connecting.connectAt = true, "aaaa1111", goldenNow.Add(-4*time.Second)
	cancelling := connecting
	cancelling.cancelling = true
	stopping := live(0)
	stopping.stopping = true
	switching := stopping
	switching.pendingConnect = "bbbb2222"
	failed := m
	failed.fail("aaaa1111", "nl-ams-1", "the core did not answer within 10 seconds", errors.New("timeout"))
	crashed := m
	crashed.fail("aaaa1111", "nl-ams-1", "the core exited: exit status 2", nil)
	direct := live(0)
	direct.routing = "direct"
	// The test through the server: out for the first time, answered, answered with
	// no address, and not answered in each reach.
	testing := live(0)
	testing.live.out = true
	answered := live(0)
	answered.live.state, answered.live.at = checkOK, goldenNow.Add(-2*time.Minute)
	answered.live.res = app.CheckResult{Known: true, OK: true, LatencyMs: 84, Address: "203.0.113.7", Country: "NL"}
	answeredSystem := answered
	answeredSystem.mode, answeredSystem.connMeta.Mode = 2, 2
	answeredSystem.live.res = app.CheckResult{Known: true, OK: true, LatencyMs: 84}
	deaf := func(mode int) Model {
		d := live(mode)
		d.live.state, d.live.at = checkBad, goldenNow
		d.live.res = app.CheckResult{Known: true, Err: "EOF"}
		d.live.log = []string{"ERROR open connection to cp.cloudflare.com:443: reality verification failed"}
		return d
	}
	unsupported := m
	unsupported.cursor = 1
	return map[string]Model{
		"idle": m, "connecting": connecting, "cancelling": cancelling, "stopping": stopping, "switching": switching,
		"local": live(0), "system": live(2), "machine": live(3), "direct": direct,
		"failed": failed, "crashed": crashed, "unsupported": unsupported,
		"testing": testing, "answered": answered, "answered-system": answeredSystem,
		"deaf": deaf(0), "deaf-system": deaf(2), "deaf-machine": deaf(3),
	}
}

func goldenCases() map[string]Model {
	// The empty model shares no data with the seeded one.
	empty := func(prof present.Profile, w, h int) Model {
		return New(i18n.Default, prof).WithSize(w, h).WithMode(0).WithRouting("rules")
	}

	cases := map[string]Model{}

	// Geometry: the servers master-detail across the width ladder and the ±1
	// around its split. The split turns on when the subscriptions pane and a
	// full server table both fit (here subsW 16 + a 3-column separator +
	// minServerTable 52 = 71), so below it the screen is one full-width table.
	// 60x14 is the reference frame — the smallest full draw (§0, §5.9).
	cases["servers.60x14"] = base(plainASCII, 60, 14)
	cases["servers.70x24-single"] = base(plainASCII, 70, 24) // one below the split
	cases["servers.71x24-split"] = base(plainASCII, 71, 24)  // split turns on
	cases["servers.80x24"] = base(plainASCII, 80, 24)
	cases["servers.100x40"] = base(plainASCII, 100, 40)
	cases["servers.140x40"] = base(plainASCII, 140, 40)

	// The height ladder (§5.9): at 24 rows the status line and the footer are
	// separate zones; below it they collapse to one line that leads with the
	// state and drops hints from the tail. The pair is one height apart, so the
	// rung itself is what the goldens capture.
	cases["servers.80x24-tall"] = base(plainASCII, 80, 24)
	cases["servers.80x23-short"] = base(plainASCII, 80, 23)

	routesShort := base(plainASCII, 80, 23)
	routesShort.screen = ScreenRoutes
	cases["routes.80x23-short"] = routesShort // the routing rides the lead

	// Degradation: below the floor on width, on height, and the initial zero
	// size, each falling to the replacement line.
	cases["toosmall.59x14"] = base(plainASCII, 59, 14)
	cases["toosmall.60x13"] = base(plainASCII, 60, 13)
	cases["toosmall.40x12"] = base(plainASCII, 40, 12)
	cases["toosmall.0x0"] = base(plainASCII, 0, 0)

	// Each screen, populated, at ASCII and at Unicode so the glyph axis (rules,
	// carets, bullets) is locked.
	for _, g := range []struct {
		tag  string
		prof present.Profile
	}{{"ascii", plainASCII}, {"unicode", plainUnicode}} {
		for _, s := range []struct {
			name   string
			screen Screen
		}{
			{"servers", ScreenServers}, {"routes", ScreenRoutes}, {"traffic", ScreenTraffic},
			{"log", ScreenLog}, {"tunnels", ScreenTunnels}, {"settings", ScreenSettings},
		} {
			m := base(g.prof, 80, 24)
			m.screen = s.screen
			cases[s.name+"."+g.tag] = m
		}
	}

	// The split detail panel on each list screen: the focused profile and
	// session, alongside the focused server already covered by servers.100x40.
	routesWide := base(plainASCII, 100, 24)
	routesWide.screen = ScreenRoutes
	cases["routes.100-split"] = routesWide

	tunnelsWide := base(plainASCII, 100, 24)
	tunnelsWide.screen = ScreenTunnels
	cases["tunnels.100-split"] = tunnelsWide

	// Empty stores: each list screen with nothing to show.
	for _, s := range []struct {
		name   string
		screen Screen
	}{{"servers", ScreenServers}, {"routes", ScreenRoutes}, {"tunnels", ScreenTunnels}, {"settings", ScreenSettings}} {
		m := empty(plainASCII, 80, 24)
		m.screen = s.screen
		cases["empty."+s.name] = m
	}

	// Connected: the header, the ACTIVE row, the log and both traffic outcomes.
	conn := connected(base(plainASCII, 80, 24), "sing-box")
	cases["connected.servers"] = conn

	logM := connected(base(plainASCII, 80, 24), "sing-box")
	logM.screen = ScreenLog
	logM.connLog = []string{"sing-box started", "inbound/mixed[mixed-in]: listening at 127.0.0.1:1080", "outbound ready"}
	cases["connected.log"] = logM

	logWait := connected(base(plainASCII, 80, 24), "sing-box")
	logWait.screen = ScreenLog
	cases["connected.log-waiting"] = logWait

	trafM := connected(base(plainASCII, 80, 24), "sing-box")
	trafM.screen = ScreenTraffic
	trafM.trafOK = true
	trafM.trafDown, trafM.trafDownSpeed = 15_728_640, 1_048_576
	trafM.trafUp, trafM.trafUpSpeed = 524_288, 65_536
	seedTraffic(&trafM)
	cases["connected.traffic"] = trafM

	trafWait := connected(base(plainASCII, 80, 24), "sing-box")
	trafWait.screen = ScreenTraffic
	cases["connected.traffic-waiting"] = trafWait

	trafXray := connected(base(plainASCII, 80, 24), "xray")
	trafXray.screen = ScreenTraffic
	cases["connected.traffic-xray"] = trafXray

	// The Log screen's own view (§5.4): held rather than following, filtered to
	// a level, and reporting what the ring dropped.
	logFiltered := connected(base(plainASCII, 80, 24), "sing-box")
	logFiltered.screen = ScreenLog
	logFiltered.connLog = []string{
		"INFO[0000] sing-box started",
		"DEBUG[0000] inbound/mixed[mixed-in]: listening at 127.0.0.1:1080",
		"WARN[0001] outbound/direct: slow resolve for example.net",
		"ERROR[0002] outbound/proxy: connection refused",
	}
	logFiltered.logLevel, logFiltered.logDropped = logLevelWarn, 12
	cases["log.filtered"] = logFiltered

	logHeld := logFiltered
	logHeld.logLevel, logHeld.logFollow, logHeld.logTop = logLevelAll, false, 1
	cases["log.held"] = logHeld

	// The connect error the Log screen surfaces when a start fails.
	failM := base(plainASCII, 80, 24)
	failM.screen = ScreenLog
	failM.connErr = "no core can run this server"
	cases["connect.error"] = failM

	// Filter: typing, held, and no match.
	filtering := base(plainASCII, 80, 24)
	filtering.openSearch()
	filtering.filterInput = newInput("fra", false)
	filtering.search()
	cases["filter.typing"] = filtering

	held := base(plainASCII, 80, 24)
	held.filter, held.subCursor = "fra", 1
	cases["filter.held"] = held

	// One list on a narrow screen: the other's matches have no column to be in.
	narrow := base(plainASCII, 60, 24)
	narrow.filter = "v"
	cases["filter.narrow"] = narrow
	elsewhere := base(plainASCII, 80, 24)
	elsewhere.filter = "germany"
	cases["filter.elsewhere"] = elsewhere

	nomatch := base(plainASCII, 80, 24)
	nomatch.filter = "zzzz"
	cases["filter.nomatch"] = nomatch

	// Overlays: one layer over the servers screen.
	help := base(plainASCII, 80, 24)
	help.showHelp = true
	cases["overlay.help"] = help

	add := base(plainASCII, 80, 24)
	add.adding, add.addInput = true, newInput("vless://demo", false)
	cases["overlay.add"] = add

	exportField := base(plainASCII, 80, 24)
	exportField.screen = ScreenLog
	exportField.renaming, exportField.renameKind, exportField.renameInput = true, renameLogPath, newInput("noctis-log-20260907-120000.txt", false)
	cases["overlay.export"] = exportField

	confirm := base(plainASCII, 80, 24)
	confirm.confirm, confirm.confirmID, confirm.confirmName = confirmRemove, "bbbb2222", "de-fra-2"
	cases["overlay.confirm"] = confirm

	// Quitting with a session that changed the machine asks first, and the
	// question names the rollback (§5.4, §5.8).
	quitConfirm := connected(base(plainASCII, 80, 24), "sing-box")
	quitConfirm.connMeta.Mode = 2
	quitConfirm.confirm, quitConfirm.confirmName = confirmQuit, "nl-ams-1"
	cases["overlay.confirm-quit"] = quitConfirm

	// The same question below the minimum size: a linear prompt, because a
	// modal nobody can see would still be holding the keyboard (§5.9).
	quitTiny := quitConfirm
	quitTiny.width, quitTiny.height = 50, 10
	cases["toosmall.confirm-quit"] = quitTiny

	pal := base(plainASCII, 80, 24)
	pal.palette = true
	cases["overlay.palette"] = pal

	detail := base(plainASCII, 80, 24)
	detail.showDetail = true
	cases["overlay.detail"] = detail

	sessDetail := base(plainASCII, 80, 24)
	sessDetail.screen = ScreenTunnels
	sessDetail.cursor = 0
	sessDetail.showDetail = true
	cases["overlay.session-detail"] = sessDetail

	// Mode and routing on the status line.
	mode2 := base(plainASCII, 80, 24).WithMode(2)
	cases["status.mode2"] = mode2

	routesGlobal := base(plainASCII, 80, 24).WithRouting("global")
	routesGlobal.screen = ScreenRoutes
	cases["status.routing-global"] = routesGlobal

	// The connection card in every state it has, on the full-height frame, and the
	// ladder it goes down: two lines below 24 rows, none below 18.
	for name, m := range cardStates(base(plainASCII, 80, 24)) {
		cases["card."+name] = m
	}
	cases["card.short-connected"] = cardStates(base(plainASCII, 80, 18))["system"]
	cases["card.short-failed"] = cardStates(base(plainASCII, 80, 18))["failed"]
	cases["card.none-connected"] = cardStates(base(plainASCII, 80, 17))["system"]
	cases["card.none-failed"] = cardStates(base(plainASCII, 80, 17))["failed"]
	cases["card.narrow"] = cardStates(base(plainASCII, 60, 24))["local"]
	cases["card.narrow-answered"] = cardStates(base(plainASCII, 60, 24))["answered"]
	cases["card.narrow-deaf"] = cardStates(base(plainASCII, 60, 24))["deaf-system"]
	cases["card.short-deaf"] = cardStates(base(plainASCII, 80, 18))["deaf"]
	cases["card.none-deaf"] = cardStates(base(plainASCII, 80, 17))["deaf"]
	for _, state := range []string{"answered", "deaf"} {
		m := cardStates(base(plainASCII, 80, 24))[state]
		m.screen = ScreenTraffic
		cases["traffic."+state] = m
	}

	// A subscription's own line: what is left of it, in full beside the left pane
	// and led by its name where there is none; and a fetch that failed.
	cases["group.split"] = base(plainASCII, 100, 24).WithClock(goldenNow).WithSubscriptions(goldenSubs)
	cases["group.narrow"] = base(plainASCII, 60, 24).WithClock(goldenNow).WithSubscriptions(goldenSubs)
	failedSub := goldenSubs[0]
	failedSub.LastError = &store.SubscriptionError{Message: "the panel answered 503"}
	failedSub.LastAttemptAt = goldenNow.Unix()
	cases["group.failed"] = base(plainASCII, 100, 24).WithClock(goldenNow).WithSubscriptions([]app.SubscriptionSummary{failedSub})

	// The choice of how far a connection reaches: with the whole machine on
	// offer, without it, and with a session the choice would restart.
	reach := base(plainASCII, 80, 24).WithTUN(true, "")
	reach.picking, reach.pickCursor = true, 1
	cases["overlay.reach"] = reach
	reachOff := base(plainASCII, 80, 24).WithTUN(false, "The privileged service is not installed: noctis tun install.")
	reachOff.picking, reachOff.pickCursor = true, 2
	cases["overlay.reach-off"] = reachOff
	reachFirst := base(plainASCII, 80, 24).WithTUN(true, "").WithFirstConnection(true)
	reachFirst.picking, reachFirst.pickCursor, reachFirst.pickFor, reachFirst.pickKeep = true, 1, "aaaa1111", true
	cases["overlay.reach-first"] = reachFirst
	reachLive := cardStates(base(plainASCII, 80, 24).WithTUN(true, ""))["local"]
	reachLive.picking = true
	cases["overlay.reach-connected"] = reachLive

	// Theme: the servers list in each theme, coloured, so the ANSI is captured.
	// `auto` draws nothing until the terminal has said what its background is
	// (theme_test.go), and then one of these.
	for _, name := range []string{"dark", "light", "high-contrast", "mono"} {
		cases["theme."+name] = base(themedProfile(name), 80, 24)
	}

	// The rich renderer — the full Tokyo Night chrome modelled on aria2t. These
	// carry ANSI by design; the soundness test still checks every line fills the
	// width.
	richBase := func(w, h int) Model {
		return New(i18n.Default, richDark).WithSize(w, h).WithMode(0).WithRouting("rules").
			WithServers(goldenServers).WithProfiles(goldenProfiles).
			WithConfig(goldenConfig).WithSessions(goldenSessions)
	}
	cases["rich.servers"] = richBase(80, 24)

	// Emoji-named servers: the frame reserves right-margin room so a terminal
	// that draws the emoji wide cannot wrap a row; the emoji are kept. The
	// subscription and the last server carry a ZWJ-composed emoji, the sequence
	// a terminal without the composed glyph draws two columns wider than the
	// width tables report — present.Line unjoins it, so the columns hold.
	richEmoji := New(i18n.Default, richDark).WithSize(90, 20).WithMode(0).WithRouting("rules").
		WithServers([]app.ServerSummary{
			{ID: "e1", Name: "🇮🇹 🎮 ⚡️ ⭐️ LTE Авто — Италия", Protocol: "vless", Cores: []string{"sing-box"},
				Source: "subscription", SubscriptionID: "s-jolly", Subscription: "🏴\u200d☠\ufe0f c0nn3ct.xyz"},
			{ID: "e2", Name: "🇳🇱 ⚡ Нидерланды | Torrent ✅", Protocol: "vless", Cores: []string{"sing-box"},
				Source: "subscription", SubscriptionID: "s-jolly", Subscription: "🏴\u200d☠\ufe0f c0nn3ct.xyz"},
			{ID: "e3", Name: "Россия, Москва", Protocol: "vless", Cores: []string{"sing-box"}},
			{ID: "e4", Name: "🏴\u200d☠\ufe0f jolly-roger", Protocol: "vless", Cores: []string{"sing-box"}},
		})
	cases["rich.emoji"] = richEmoji
	cases["rich.servers-wide"] = richBase(100, 24) // split with the detail panel

	richConn := richBase(80, 24)
	richConn = connected(richConn, "sing-box")
	richConn.trafOK = true
	richConn.trafDown, richConn.trafDownSpeed = 15_728_640, 1_048_576
	richConn.trafUp, richConn.trafUpSpeed = 524_288, 65_536
	seedTraffic(&richConn)
	cases["rich.connected"] = richConn // header pill + speeds + ACTIVE row

	for name, m := range cardStates(richBase(80, 24)) {
		cases["rich.card-"+name] = m
	}
	richReach := richBase(80, 24).WithTUN(true, "")
	richReach.picking = true
	cases["rich.reach"] = richReach
	richGroup := richBase(110, 24).WithClock(goldenNow).WithSubscriptions(goldenSubs)
	richGroup.sortLatency = true
	richGroup.latency = map[string]app.PingResult{
		"aaaa1111": {ID: "aaaa1111", OK: true, LatencyMs: 412},
		"cccc3333": {ID: "cccc3333", Error: "timeout"},
	}
	cases["rich.group"] = richGroup
	richLight := cardStates(New(i18n.Default, present.Profile{Color: present.ColorTrue, Glyphs: present.GlyphUnicode, Theme: "light"}).
		WithSize(80, 24).WithRouting("rules").WithServers(goldenServers).WithProfiles(goldenProfiles))["local"]
	cases["rich.light"] = richLight
	cases["rich.welcome"] = New(i18n.Default, richDark).WithSize(80, 24)

	richTraf := richConn
	richTraf.screen = ScreenTraffic
	cases["rich.traffic"] = richTraf

	richRoutes := richBase(100, 24)
	richRoutes.screen = ScreenRoutes
	cases["rich.routes"] = richRoutes
	for name, m := range rulesStates(richBase(100, 24)) {
		cases["rich.rules-"+name] = m
	}
	for name, m := range rulesStates(base(plainASCII, 80, 24)) {
		cases["rules."+name] = m
	}
	cases["rules.narrow"] = rulesStates(base(plainASCII, 60, 20))["page"]
	cases["rules.narrow-add"] = rulesStates(base(plainASCII, 60, 20))["add"]

	richTunnels := richBase(100, 24)
	richTunnels.screen = ScreenTunnels
	cases["rich.tunnels"] = richTunnels

	richSettings := richBase(90, 24)
	richSettings.screen = ScreenSettings
	cases["rich.settings"] = richSettings

	// The form with the fields focused, one value drafted and one being typed —
	// the three states §5.7 asks the screen to be able to show at once.
	setFocus := richBase(90, 24)
	setFocus.screen, setFocus.setPane, setFocus.setSection, setFocus.setField = ScreenSettings, paneFields, 1, 1
	setFocus.setEdits = map[string]string{"clipboard": "true"}
	cases["rich.settings-focus"] = setFocus

	setEdit := richBase(90, 24)
	setEdit.screen, setEdit.setPane, setEdit.setField = ScreenSettings, paneFields, 1
	setEdit.setEditing, setEdit.setInput = true, newInput("1080", false)
	setEdit.setErr, setEdit.setErrName = "must be a port from 0 to 65535", "socksPort"
	cases["rich.settings-edit"] = setEdit

	setFlat := base(plainASCII, 90, 24)
	setFlat.screen, setFlat.setPane, setFlat.setField = ScreenSettings, paneFields, 0
	cases["settings.form"] = setFlat

	setNarrow := base(plainASCII, 60, 20)
	setNarrow.screen, setNarrow.setPane = ScreenSettings, paneFields
	cases["settings.narrow"] = setNarrow

	richConfirm := richBase(80, 24)
	richConfirm.confirm, richConfirm.confirmID, richConfirm.confirmName = confirmRemove, "bbbb2222", "de-fra-2"
	cases["rich.confirm"] = richConfirm // modal over dimmed backdrop

	richQuit := connected(richBase(80, 24), "sing-box")
	richQuit.connMeta.Mode = 2
	richQuit.confirm, richQuit.confirmName = confirmQuit, "nl-ams-1"
	cases["rich.confirm-quit"] = richQuit

	richLog := connected(richBase(80, 24), "sing-box")
	richLog.screen = ScreenLog
	richLog.connLog = []string{"INFO[0000] sing-box started", "WARN[0001] slow resolve", "ERROR[0002] connection refused"}
	richLog.logDropped = 3
	cases["rich.log"] = richLog

	// The server editor: the form, a masked credential, a read-only row and a
	// refusal at the field it belongs to (§5.7).
	editor := base(plainASCII, 90, 24)
	editor = editor.buildEditor(&domain.Server{
		ID: "aaaa1111", Name: "nl-ams-1", Protocol: "vless", Host: "nl.example.net", Port: 443,
		UUID:      "d342d11e-d424-4583-b36e-524ab1f0afa4",
		Transport: &domain.Transport{Kind: "ws"},
		Security:  &domain.Security{Kind: "tls"},
	})
	cases["overlay.edit"] = editor

	editorErr := editor
	editorErr.editCursor, editorErr.editErr = 3, "a port is 1 to 65535"
	cases["overlay.edit-error"] = editorErr

	richEditor := richBase(90, 24)
	richEditor = richEditor.buildEditor(&domain.Server{
		ID: "aaaa1111", Name: "nl-ams-1", Protocol: "trojan", Host: "nl.example.net", Port: 443,
		Password:    "hunter2",
		Transport:   &domain.Transport{Type: "quic-ish"},
		Unsupported: []string{"no core runs this"},
	})
	richEditor.editCursor = 2
	cases["rich.edit"] = richEditor

	richHelp := richBase(80, 24)
	richHelp.showHelp = true
	cases["rich.help"] = richHelp

	richPal := richBase(80, 24)
	richPal.palette = true
	cases["rich.palette"] = richPal

	richAdd := richBase(80, 24)
	richAdd.adding, richAdd.addInput = true, newInput("vless://demo", false)
	cases["rich.add"] = richAdd

	richDetail := richBase(80, 24)
	richDetail.showDetail = true
	cases["rich.detail"] = richDetail

	// Mode 3 with its capture faulted (tun.go): the block over the screen, a
	// restore that failed, the confirmation a restore asks, and the calm line a
	// broker restart gets — flat and rich.
	tunBlocked := func(m Model) Model {
		m = connected(m, "sing-box")
		m.connMeta.Mode, m.connMeta.Endpoints, m.connMeta.ID = 3, nil, "sess-3"
		m.tunWatchID, m.tunPhase, m.tunGen = "sess-3", privileged.PhaseBlocked, 2
		return m
	}
	cases["overlay.tun-blocked"] = tunBlocked(base(plainASCII, 80, 24))
	tunFailed := tunBlocked(base(plainASCII, 80, 24))
	tunFailed.tunRestoreFailed, tunFailed.tunDetail = true, "the anchor would not flush"
	cases["overlay.tun-restore-failed"] = tunFailed
	tunConfirm := tunBlocked(base(plainASCII, 80, 24))
	tunConfirm.confirm = confirmRestoreTUN
	cases["overlay.tun-confirm-restore"] = tunConfirm
	tunRecovering := tunBlocked(base(plainASCII, 80, 24))
	tunRecovering.tunPhase = privileged.PhaseRecovering
	cases["servers.tun-recovering"] = tunRecovering
	// A network the service holds closed for a session that is not here.
	graceHeld := base(plainUnicode, 100, 30)
	graceHeld.held = heldGrace
	cases["servers.held"] = graceHeld
	stuck := base(plainASCII, 80, 24)
	stuck.held = heldStuck
	cases["servers.held-stuck"] = stuck
	cases["rich.tun-blocked"] = tunBlocked(richBase(80, 24))
	richTunFailed := tunBlocked(richBase(80, 24))
	richTunFailed.tunRestoreFailed, richTunFailed.tunDetail = true, "the anchor would not flush"
	cases["rich.tun-restore-failed"] = richTunFailed
	richTunConfirm := tunBlocked(richBase(80, 24))
	richTunConfirm.confirm = confirmRestoreTUN
	cases["rich.tun-confirm-restore"] = richTunConfirm
	tunEnded := tunBlocked(base(plainASCII, 80, 24))
	tunEnded.tunPhase = privileged.PhaseOff
	cases["overlay.tun-ended"] = tunEnded
	richTunEnded := tunBlocked(richBase(80, 24))
	richTunEnded.tunPhase = privileged.PhaseOff
	cases["rich.tun-ended"] = richTunEnded
	richTunQuit := tunBlocked(richBase(80, 24))
	richTunQuit.confirm = confirmQuitRestore
	cases["rich.tun-confirm-quit"] = richTunQuit
	cases["toosmall.tun-blocked-59x14"] = tunBlocked(base(plainASCII, 59, 14))

	// A wide/emoji name and a busy latency map, isolated so width-library churn
	// touches one golden, not the grid.
	wide := New(i18n.Default, plainUnicode).WithSize(80, 24).WithMode(0).WithRouting("rules").
		WithServers([]app.ServerSummary{
			{ID: "w1", Name: "\U0001F1EF\U0001F1F5 東京 tokyo-01", Protocol: "vless", Host: "jp.example.net", Port: 443, Cores: []string{"sing-box"}},
			{ID: "w2", Name: "ascii-plain", Protocol: "vless", Host: "x.example.net", Port: 443, Cores: []string{"sing-box"}},
		})
	wide.latency = map[string]app.PingResult{
		"w1": {ID: "w1", LatencyMs: 42, OK: true},
		"w2": {ID: "w2", Error: "timeout"},
	}
	cases["wide.emoji-latency"] = wide

	return cases
}

func TestGoldenFrames(t *testing.T) {
	dir := filepath.Join("testdata", "golden")
	if *update {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, m := range goldenCases() {
		name, m := name, m
		t.Run(name, func(t *testing.T) {
			got := m.render()
			path := filepath.Join(dir, name+".txt")
			if *update {
				if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("%s: %v (run with -update to create it)", path, err)
			}
			if string(want) != got {
				t.Errorf("%s differs from the golden; run with -update and review the diff\n--- got\n%s\n--- want\n%s", path, got, want)
			}
		})
	}
}

// TestGoldenFramesAreSound holds the properties every frame must have,
// independent of the golden bytes: the plain frames carry no escape sequence,
// and every frame that is not the zero-size or too-small case fills its
// viewport exactly — height rows, each the full width.
func TestGoldenFramesAreSound(t *testing.T) {
	for name, m := range goldenCases() {
		got := m.render()
		// The rich renderer (the coloured themes and the rich.* cases) emits ANSI
		// by design; every other case is a flat frame and must not.
		if !strings.HasPrefix(name, "theme.") && !strings.HasPrefix(name, "rich.") {
			if strings.Contains(got, "\x1b[") {
				t.Errorf("%s: a plain frame emitted ANSI", name)
			}
		}
		if strings.HasPrefix(name, "toosmall.") {
			continue // the replacement screen is one line, not a full frame
		}
		lines := strings.Split(got, "\n")
		if len(lines) != m.height {
			t.Errorf("%s: %d lines, want %d", name, len(lines), m.height)
			continue
		}
		// The rich frame narrows by the emoji reserve (blank columns kept on the
		// right so wide-drawn emoji cannot wrap a row); rw() is the width then,
		// and equals m.width for every flat or emoji-free case.
		want := m.rw()
		for i, ln := range lines {
			if w := present.Width(xansi.Strip(ln)); w != want {
				t.Errorf("%s: line %d width %d, want %d", name, i, w, want)
			}
		}
	}
}
