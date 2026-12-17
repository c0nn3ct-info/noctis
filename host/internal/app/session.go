package app

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"noctis/internal/compile"
	"noctis/internal/control"
	"noctis/internal/core"
	"noctis/internal/domain"
	"noctis/internal/engine"
	"noctis/internal/observe"
	"noctis/internal/runtimefs"
	"noctis/internal/store"
	"noctis/internal/systemproxy"
	"noctis/internal/uuid"
)

// A session in mode 0: one core, its listeners on loopback, nothing changed in
// the system (§4.1). The owner is the process that called Up and stays in the
// foreground; when it goes, the core goes.

// UpInput is what `noctis up` takes.
type UpInput struct {
	// Ref names the server; empty means the selected one.
	Ref  string
	Core domain.Core
	// Port and HTTPPort override the preferences' ports; zero picks a free
	// one. sing-box and mihomo listen mixed on Port; xray gets socks on
	// Port and http on HTTPPort.
	Port     int
	HTTPPort int
	Mode     domain.RoutingMode
	Profile  string
	// SystemMode is 0 (a listener only), 2 (point the machine's proxy settings at
	// it), or 3 (TUN: the privileged component captures the machine and hands
	// it to this session's core, which dials out through its gateway); see
	// tun.go.
	SystemMode int
}

// Errors a caller tells apart, and maps to exit codes.
var (
	// ErrNoServer: nothing selected and nothing named.
	ErrNoServer = errors.New("no server: pass one, or pick one with `noctis use`")
	// ErrNoInstalledCore: a core could run the server, but none of those is
	// installed. Different from ErrNoCore, which is "nothing could".
	ErrNoInstalledCore = errors.New("no installed core can run this server")
	// ErrCoreVersion: the core is there but did not say which version it is.
	ErrCoreVersion = errors.New("the core's version could not be read")
	// ErrNaiveNoCronet: the sing-box found cannot start a NaïveProxy outbound
	// because the cronet library is not beside it. Exit code 3 like any server
	// the installed cores cannot run. The extension says "the helper"; here it
	// is noctis, whose own sing-box and library are found first, before the
	// helper's.
	ErrNaiveNoCronet error = refusal("NaïveProxy needs the cronet library next to sing-box. Reinstall noctis to get it.")
	// ErrNaiveOldSingBox: the outbound arrived in sing-box 1.13.
	ErrNaiveOldSingBox error = refusal("NaïveProxy needs sing-box 1.13 or newer")
	// ErrNaiveSystemMode: mode 3 does not carry NaïveProxy; see modeThreeRefusal.
	ErrNaiveSystemMode error = refusal("NaïveProxy does not run in system mode yet: the system install carries sing-box without the cronet library")
)

// refusal is an unsupported-server error whose text is the whole message, with
// no "this core cannot run the server" in front of it.
type refusal string

func (r refusal) Error() string { return string(r) }
func (refusal) Unwrap() error   { return compile.ErrUnsupported }

// Running is a session the caller owns.
type Running struct {
	ID        string             `json:"id"`
	Server    string             `json:"server"`
	Core      domain.Core        `json:"core"`
	Version   string             `json:"version"`
	Variant   compile.Variant    `json:"variant"`
	Endpoints []compile.Endpoint `json:"endpoints"`
	Warnings  []string           `json:"warnings,omitempty"`
	Mode      domain.RoutingMode `json:"mode"`
	Profile   string             `json:"profile,omitempty"`
	Digest    string             `json:"digest"`
	PID       int                `json:"pid"`
	// System is the system mode the session runs in: 0, 2 or 3. In mode 3 the
	// machine is captured and Endpoints is empty: the only listener is the
	// capture's upstream, not a proxy an app can be pointed at.
	System int `json:"system"`

	// Events carries the core's log lines and its exit. Closed after the exit.
	Events <-chan engine.Event `json:"-"`
	// StopRequests delivers a stop another process asked for through the
	// mailbox (§3.4). The owner acts on it the way it acts on Ctrl+C.
	StopRequests <-chan control.Request `json:"-"`

	sess    *engine.Session
	reg     *observe.Registry
	record  *observe.Record
	events  chan engine.Event
	mailbox *control.Mailbox
	// cancelWatch ends the mailbox watcher.
	cancelWatch context.CancelFunc
	// txn holds a mode-2 transaction, restored on Stop.
	txn *systemTxn
	// tun holds a mode-3 session's lease on the privileged component, released
	// on Stop.
	tun *tunLease
	app *App
	// clashAddr and clashSecret address the core's stats controller, when it
	// has one (sing-box, mihomo); empty for xray.
	clashAddr   string
	clashSecret string
}

// ClashAPI is the core's stats controller — its loopback address and secret —
// for the traffic view, empty when the core has none.
func (r *Running) ClashAPI() (addr, secret string) { return r.clashAddr, r.clashSecret }

func clashAddrOf(c *compile.ClashAPI) string {
	if c == nil {
		return ""
	}
	return c.Addr
}

func clashSecretOf(c *compile.ClashAPI) string {
	if c == nil {
		return ""
	}
	return c.Secret
}

// SystemProxied reports whether the session changed the machine's proxy
// settings (mode 2).
func (r *Running) SystemProxied() bool { return r.txn != nil }

// Seams: freePort so a test can plant a port or a failure; listenTCP because
// a machine with no loopback is not one a test can arrange; newSessionID so a
// test can know the id before the session exists.
var (
	listenTCP    = net.Listen
	newSessionID = uuid.New
	freePort     = func() (int, error) {
		l, err := listenTCP("tcp", "127.0.0.1:0")
		if err != nil {
			return 0, err
		}
		defer l.Close()
		return l.Addr().(*net.TCPAddr).Port, nil
	}
)

// Up resolves, compiles, starts and publishes a mode-0 session. It returns once
// the listeners answer; the caller waits and stops.
func (a *App) Up(ctx context.Context, in UpInput) (*Running, error) {
	st, err := a.Store.Read()
	if err != nil {
		return nil, err
	}
	ref := in.Ref
	if ref == "" {
		ref = st.Selection.SelectedServerID
		if ref == "" {
			return nil, ErrNoServer
		}
	}
	s, err := resolve(st, ref)
	if err != nil {
		return nil, err
	}
	installed := core.Installed(ctx, a.Cores)
	if ctx.Err() != nil {
		// An interrupt during the version probes is a cancel, not a core
		// whose version could not be read.
		return nil, ctx.Err()
	}
	coreID, info, err := pickCore(s, in.Core, domain.Core(st.Preferences.PreferredCore), installed)
	if err != nil {
		return nil, err
	}
	if info.Version == "" && coreID == domain.CoreSingBox {
		return nil, fmt.Errorf("%w: %s", ErrCoreVersion, info.Error)
	}
	// sing-box starts a naive outbound only with the cronet library beside it,
	// and otherwise dies at launch with a line about a missing library. Mode 3
	// has its own, earlier answer for naive (modeThreeRefusal).
	// The version is judged first, as the extension does: a 1.12 has no library
	// to find, and reinstalling the same build would not help.
	if s.Protocol == domain.Naive && coreID == domain.CoreSingBox && in.SystemMode != 3 {
		if major, minor, _ := domain.Semver2(info.Version); major < 1 || (major == 1 && minor < 13) {
			return nil, ErrNaiveOldSingBox
		}
		if !core.CronetReady(info.Path, a.Cores.GOOS, a.Cores.Stat) {
			return nil, ErrNaiveNoCronet
		}
	}

	// Mode 3 (TUN) is settled before anything is built or launched: the core may
	// not be qualified for it, the privileged component may not be installed or
	// trustworthy, and it may refuse. Fail-closed — a core must never run
	// believing it has an interface it has not got (§4.4).
	//
	// The lease is held in a local until the session exists to own it, and the
	// deferred release puts the interface back on any path out of here that does
	// not hand it over — a core that fails to bind the upstream among them.
	//
	// The id is minted first because the broker files the capture under it, and
	// its recovery finds a returning owner's capture by the id the registry
	// record carries.
	//
	// Every refusal that needs no broker comes first, so a start that is doomed
	// anyway never flips the machine into fail-closed on its way out.
	mode, routing, profileName, err := a.routingFor(st, in.Mode, in.Profile)
	if err != nil {
		return nil, err
	}
	id := newSessionID()
	var tun *tunLease
	if in.SystemMode == 3 {
		if err := modeThreeRefusal(a, s, coreID, info.Version, in); err != nil {
			return nil, err
		}
		if tun, err = a.raiseTUN(st.Preferences.TUN, id); err != nil {
			return nil, err
		}
		defer func() { tun.release() }()
	}

	// In mode 3 the core listens only where the capture hands it the machine's
	// traffic (§2).
	var endpoints []compile.Endpoint
	if tun != nil {
		endpoints = []compile.Endpoint{tun.upstreamEndpoint()}
	} else if endpoints, err = endpointsFor(coreID, in, st.Preferences.Ports); err != nil {
		return nil, err
	}
	bind := st.Preferences.BindInterface
	if bind == "auto" || bind == "none" {
		// Automatic adapter selection is the browser helper's; until it is
		// shared, auto means the OS routes.
		bind = ""
	}
	// Give the clash-capable cores a stats controller on a free loopback port,
	// so the interface can show live traffic; xray has none. The address and
	// secret stay in this process (§«Статистика»).
	var clash *compile.ClashAPI
	if coreID == domain.CoreSingBox || coreID == domain.CoreMihomo {
		if p, perr := freePort(); perr == nil {
			clash = &compile.ClashAPI{Addr: fmt.Sprintf("127.0.0.1:%d", p), Secret: uuid.New()}
		}
	}
	compiled, err := compile.Build(s, compile.Options{
		Core: coreID, CoreVersion: info.Version, Endpoints: endpoints, Mode: mode, Routing: routing, BindInterface: bind,
		ClashAPI: clash, Gateway: tun.gateway(),
	})
	if err != nil {
		return nil, err
	}

	reg := observe.Open(a.Dirs.Run)
	dataDir := filepath.Join(a.Dirs.Data, "cores", string(coreID))
	if err := provisionGeo(filepath.Dir(info.Path), dataDir); err != nil {
		return nil, err
	}
	events := make(chan engine.Event, 256)
	sink := func(ev engine.Event) {
		// Never blocks: the core's output must not wait on a reader. Log
		// lines stop one short of the buffer, so the exit always has a slot
		// - a reader that is not keeping up loses lines, never the exit.
		if ev.Kind != engine.EventExit && len(events) >= cap(events)-1 {
			return
		}
		events <- ev
		if ev.Kind == engine.EventExit {
			close(events)
		}
	}
	spec := engine.LaunchSpec{
		SessionID: id, Generation: 1, Core: coreID, Binary: info.Path, Version: info.Version,
		Config: compiled.Config, ConfigExt: core.ConfigExt(coreID), Endpoints: compiled.Endpoints,
		Dir: reg.SessionDir(id), DataDir: dataDir,
	}
	sess, err := engine.Start(ctx, spec, sink)
	if err != nil {
		_ = reg.Remove(id)
		return nil, err
	}
	now := observe.Now().Unix()
	// A mode-3 session is published as one from the start: the capture is
	// already up, and a record that said mode 0 would hide it from recovery.
	systemMode := 0
	if tun != nil {
		systemMode = 3
	}
	rec := &observe.Record{
		SessionID: id, Generation: 1, Surface: "system",
		Owner: observe.Owner{PID: os.Getpid(), StartedAt: now, UID: os.Getuid()},
		Child: observe.Child{PID: sess.PID, StartedAt: sess.StartedAt.Unix()},
		Core:  observe.CoreRef{ID: string(coreID), Version: info.Version}, Endpoints: compiled.Endpoints, Mode: systemMode,
		Lifecycle: observe.Active, DesiredRevision: st.Revision, AppliedRevision: st.Revision, AppliedConfigDigest: compiled.Digest,
		StartedAt: now, UpdatedAt: now, Label: observe.Label{Source: "none"},
		Stats:  observe.Stats{State: "unsupported", Reason: "live stats are not read yet"},
		Server: s.Name,
	}
	if err := reg.Write(rec); err != nil {
		sess.Stop(context.Background())
		_ = reg.Remove(id)
		return nil, fmt.Errorf("publish the session: %w", err)
	}
	mailbox := control.Open(a.Dirs.Run, id)
	stops := make(chan control.Request, 1)
	watchCtx, cancelWatch := context.WithCancel(context.Background())
	go mailbox.Watch(watchCtx, os.Getpid(), func(req control.Request) {
		select {
		case stops <- req:
		default:
		}
	})
	r := &Running{
		ID: id, Server: s.Name, Core: coreID, Version: info.Version, Variant: compiled.Variant, Endpoints: compiled.Endpoints,
		Warnings: compiled.Warnings, Mode: mode, Profile: profileName, Digest: compiled.Digest, PID: sess.PID,
		Events: events, StopRequests: stops, sess: sess, reg: reg, record: rec, events: events, mailbox: mailbox, cancelWatch: cancelWatch, app: a,
		clashAddr: clashAddrOf(clash), clashSecret: clashSecretOf(clash), System: systemMode,
	}
	// The session takes the lease over; tun goes nil so the deferred release
	// above leaves it alone, and Stop is what puts the interface back.
	if tun != nil {
		a.tunMu.Lock()
		// The watcher is the session's from here, whatever surface runs it:
		// it is set on the lease before anyone can read the session.
		a.startWatch(r, tun)
		r.tun, tun = tun, nil
		a.tunRun = r
		a.tunMu.Unlock()
		// The upstream is the capture's way in, not a proxy for apps: what the
		// session publishes to the CLI and the TUI lists no listener at all. The
		// engine's readiness and the registry record keep the real endpoint.
		r.Endpoints = []compile.Endpoint{}
	}
	if in.SystemMode == 2 {
		if err := r.applySystem(ctx); err != nil {
			r.Stop(context.Background())
			return nil, err
		}
	}
	return r, nil
}

// applySystem points the machine's proxy settings at this session's HTTP
// listener and records it on the session for Stop to put back. A mode-2 apply
// that fails takes the whole session down: a listener with the settings half
// changed is worse than no session.
func (r *Running) applySystem(ctx context.Context) error {
	eps := SessionEndpoints(r.Endpoints)
	if eps.HTTP == "" {
		return fmt.Errorf("%w: the session has no http listener for mode 2", systemproxy.ErrUnsupported)
	}
	host, port := splitHostPort(eps.HTTP)
	txn, applied, err := r.app.applySystemProxy(ctx, r.ID, r.record.Generation, r.Digest, systemproxy.Intent{HTTPHost: host, HTTPPort: port})
	if err != nil {
		return err
	}
	r.txn = txn
	_ = applied
	r.record.Mode, r.System = 2, 2
	r.record.UpdatedAt = observe.Now().Unix()
	_ = r.reg.Write(r.record)
	return nil
}

// splitHostPort splits "host:port" into its parts; port 0 on anything odd.
func splitHostPort(addr string) (string, int) {
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return addr, 0
	}
	port, _ := strconv.Atoi(portStr)
	return host, port
}

// pickCore chooses the core: the one asked for, if installed and able, else
// what the preference and the priority order say among the installed ones.
func pickCore(s *domain.Server, asked, preferred domain.Core, installed []core.Info) (domain.Core, core.Info, error) {
	byID := map[domain.Core]core.Info{}
	var available []domain.Core
	for _, c := range installed {
		byID[c.ID] = c
		if c.Available {
			available = append(available, c.ID)
		}
	}
	if len(domain.SupportedBy(s)) == 0 {
		return "", core.Info{}, fmt.Errorf("%w: %s", ErrNoCore, strings.Join(s.Unsupported, "; "))
	}
	if asked != "" {
		info, ok := byID[asked]
		if !ok {
			return "", core.Info{}, fmt.Errorf("unknown core %q", asked)
		}
		if !info.Available {
			return "", core.Info{}, fmt.Errorf("%w: %s", ErrNoInstalledCore, info.Error)
		}
		picked, ok := domain.SelectCore(s, asked, []domain.Core{asked})
		if !ok {
			if reasons := domain.UnsupportedReasons(s, asked); len(reasons) > 0 {
				return "", core.Info{}, fmt.Errorf("%w: %s cannot run this server: %s", compile.ErrUnsupported, asked, strings.Join(reasons, "; "))
			}
			return "", core.Info{}, fmt.Errorf("%w: %s cannot run this server", compile.ErrUnsupported, asked)
		}
		return picked, info, nil
	}
	picked, ok := domain.SelectCore(s, preferred, available)
	if !ok {
		able := make([]string, 0, 3)
		for _, c := range domain.SupportedBy(s) {
			able = append(able, string(c))
		}
		return "", core.Info{}, fmt.Errorf("%w; %s could (see `noctis doctor`)", ErrNoInstalledCore, strings.Join(able, ", "))
	}
	return picked, byID[picked], nil
}

// routingFor is the mode and rule set a session runs with: the store's pick,
// overridden by what the command said.
func (a *App) routingFor(st *store.State, mode domain.RoutingMode, profile string) (domain.RoutingMode, *domain.Routing, string, error) {
	if mode == "" {
		mode = st.Routing.Mode
	}
	switch {
	case profile != "":
		p, err := resolveProfile(st, profile)
		if err != nil {
			return "", nil, "", err
		}
		return domain.RoutingRules, &p.Routing, p.Name, nil
	case st.Routing.ActiveProfileID != "":
		if p := st.RoutingProfileByID(st.Routing.ActiveProfileID); p != nil {
			return mode, &p.Routing, p.Name, nil
		}
	}
	return mode, nil, "", nil
}

// endpointsFor decides the listeners. A configured port is used as given; an
// absent one is picked free here, so the compiled config names a real port
// and readiness can check it.
func endpointsFor(coreID domain.Core, in UpInput, ports store.Ports) ([]compile.Endpoint, error) {
	socks := in.Port
	if socks == 0 {
		socks = ports.SOCKS
	}
	if socks == 0 {
		p, err := freePort()
		if err != nil {
			return nil, err
		}
		socks = p
	}
	if coreID != domain.CoreXray {
		return []compile.Endpoint{{Tag: "mixed-in", Kind: compile.EndpointMixed, Listen: compile.DefaultListen, Port: socks}}, nil
	}
	http := in.HTTPPort
	if http == 0 {
		http = ports.HTTP
	}
	if http == 0 {
		p, err := freePort()
		if err != nil {
			return nil, err
		}
		http = p
	}
	return []compile.Endpoint{
		{Tag: "socks-in", Kind: compile.EndpointSOCKS, Listen: compile.DefaultListen, Port: socks},
		{Tag: "http-in", Kind: compile.EndpointHTTP, Listen: compile.DefaultListen, Port: http},
	}, nil
}

// geoAssets are the routing databases mihomo reads out of its data directory.
// The installers put them beside the core; a mihomo that cannot find them
// downloads them at startup, over the connection being established.
var geoAssets = []string{"geoip.dat", "geosite.dat"}

// provisionGeo copies the geo databases beside a core into its data directory
// when they are missing or differ in size. Best effort per file: a core with
// no geo rules never opens them.
func provisionGeo(from, dataDir string) error {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return err
	}
	for _, name := range geoAssets {
		src := filepath.Join(from, name)
		fi, err := os.Stat(src)
		if err != nil || fi.IsDir() {
			continue
		}
		dst := filepath.Join(dataDir, name)
		if di, err := os.Stat(dst); err == nil && di.Size() == fi.Size() {
			continue
		}
		if err := copyFile(src, dst); err != nil {
			return err
		}
	}
	return nil
}

// copyFile replaces dst with src atomically. A geo database runs to tens of
// megabytes, which is fine to hold once.
func copyFile(src, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return runtimefs.WriteAtomic(dst, data, 0o600)
}

// Done closes when the core has exited, wanted or not.
func (r *Running) Done() <-chan struct{} { return r.sess.Done() }

// Exited reports the core's exit error once it is gone.
func (r *Running) Exited() error { return r.sess.Err() }

// Stop ends the core and withdraws the record and the mailbox. Idempotent.
func (r *Running) Stop(ctx context.Context) engine.StopResult {
	r.record.Lifecycle, r.record.UpdatedAt = observe.Stopping, observe.Now().Unix()
	_ = r.reg.Write(r.record)
	// The machine goes back before the core does, so a session never outlives
	// its own settings.
	if r.txn != nil {
		restoreCtx, cancel := context.WithTimeout(context.Background(), SystemProxyGrace)
		r.txn.restore(restoreCtx)
		cancel()
		r.txn = nil
	}
	// The interface goes down with the same rule, and before the core: a device
	// whose core has gone would black-hole everything on the machine.
	if lease := r.takeTUN(); lease != nil {
		// The watcher goes first: from here the capture's end is this stop's,
		// and nothing must take the session back while it is let go.
		lease.watch.stop()
		r.app.noteRelease(r.app.releaseLease(r.ID, lease))
		// The watch was this session's; a next session's first watch must not
		// queue behind a wait on a capture that is gone.
		r.app.dropWatch()
	}
	res := r.sess.Stop(ctx)
	r.Withdraw()
	return res
}

// Withdraw removes the record after the core is gone. The mailbox stays: the
// ack in it is what the asker is waiting to read, and the asker removes the
// mailbox once it has seen the session go.
func (r *Running) Withdraw() {
	if r.cancelWatch != nil {
		r.cancelWatch()
	}
	if r.reg != nil {
		_ = r.reg.Remove(r.ID)
	}
}

// StopOutcome is what asking another owner to stop came to.
type StopOutcome struct {
	SessionID string `json:"sessionID"`
	// Outcome: stopped (the record is gone), accepted (the owner agreed and
	// is still stopping), unknown (no answer in time).
	Outcome  string `json:"outcome"`
	OwnerPID int    `json:"ownerPid,omitempty"`
}

// StopSession asks a live session's owner to stop, through its mailbox, and
// waits for the record to go. The owner does the stopping; a session whose
// owner does not answer is reported unknown, never killed by PID.
func (a *App) StopSession(ctx context.Context, ref string, deadline time.Duration) (*StopOutcome, error) {
	rec, err := a.LiveSession(ref)
	if err != nil {
		return nil, err
	}
	if deadline <= 0 {
		deadline = control.DefaultDeadline
	}
	mailbox := control.Open(a.Dirs.Run, rec.SessionID)
	ack, err := mailbox.Ask(ctx, os.Getpid(), deadline)
	if err != nil {
		return nil, err
	}
	out := &StopOutcome{SessionID: rec.SessionID, Outcome: "accepted", OwnerPID: ack.OwnerPID}
	reg := observe.Open(a.Dirs.Run)
	until := time.Now().Add(deadline)
	for time.Now().Before(until) {
		listing, err := reg.List()
		if err != nil {
			return out, err
		}
		gone := true
		for _, e := range listing.Entries {
			if e.Record.SessionID == rec.SessionID && e.Alive {
				gone = false
			}
		}
		if gone {
			out.Outcome = "stopped"
			// The session is over; its mailbox has served its purpose.
			_ = mailbox.Remove()
			return out, nil
		}
		select {
		case <-ctx.Done():
			return out, ctx.Err()
		case <-time.After(control.PollInterval):
		}
	}
	return out, nil
}

// Status reads the registry.
func (a *App) Status() (*observe.Listing, error) {
	return observe.Open(a.Dirs.Run).List()
}

// StopTimeout is how long a stop waits for the whole escalation.
const StopTimeout = 10 * time.Second

// SetRoutingMode sets the store's routing mode — global (all through the
// tunnel), rules (by the active profile), or direct (all direct). It is the one
// setting the interface's routing selector writes; a session started afterward
// compiles for it. An unknown value is rejected.
func (a *App) SetRoutingMode(mode string) error {
	switch domain.RoutingMode(mode) {
	case domain.RoutingGlobal, domain.RoutingRules, domain.RoutingDirect:
	default:
		return fmt.Errorf("%w: unknown routing mode %q", ErrBadValue, mode)
	}
	_, err := a.Store.Update(0, func(st *store.State) error {
		st.Routing.Mode = domain.RoutingMode(mode)
		return nil
	})
	return err
}
