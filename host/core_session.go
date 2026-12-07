package main

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"time"

	"noctis/internal/observe"
	"noctis/internal/runtimefs"
	"noctis/internal/uuid"
)

// A core session is one `start` from the extension, for as long as the core it
// asked for is meant to run: across the restarts the watch makes when the
// capture changes, and through a stretch held stopped under a fail-closed
// machine. It ends on `stop`, on a reload, or when its core exits by itself.

// coreSession is the core the extension asked for, kept so the watch can bring
// it back on the same port: the browser's proxy settings name that port, and a
// restart that moved it would cut the browser off.
type coreSession struct {
	core Core
	bin  string
	raw  json.RawMessage
	port int
	// The registry record that says this helper follows mode 3 (§4, "Legacy").
	id         string
	reg        *observe.Registry
	started    int64
	generation int
}

// openRegistry finds the session registry the CLI reads. A seam: the tests
// keep their records out of the real one.
var openRegistry = func() (*observe.Registry, error) { return registryIn(runtimefs.OSEnv()) }

// errNoCLI is a machine the noctis CLI has never run on.
var errNoCLI = errors.New("the noctis CLI has not run on this machine")

// registryIn is the registry under the runtime root env resolves to, once the
// CLI has run here. Only the CLI makes its state root, at its first run, and
// with no CLI nobody reads the registry. Many install the helper for the
// extension alone; on their machines it makes none of the CLI's directories.
// The data root cannot tell: on linux and Windows it is the folder the helper
// itself is installed in. A CLI that starts after a browser core did sees no
// record of that core until its next start, which is the "no browser" the CLI
// already allows for.
func registryIn(env runtimefs.Env) (*observe.Registry, error) {
	roots, err := runtimefs.Resolve(env)
	if err != nil {
		return nil, err
	}
	if _, err := env.Stat(roots.State); errors.Is(err, fs.ErrNotExist) {
		return nil, errNoCLI
	}
	dirs, err := runtimefs.Open(env)
	if err != nil {
		return nil, err
	}
	return observe.Open(dirs.Run), nil
}

// helperStarted stamps the record's owner: with the pid, it tells this helper
// from a later process that happens to reuse its pid.
var helperStarted = time.Now()

func (s *supervisor) newSession(core Core, bin string, raw json.RawMessage, port int) *coreSession {
	sess := &coreSession{core: core, bin: bin, raw: raw, port: port, id: uuid.New(), started: observe.Now().Unix()}
	reg, err := openRegistry()
	if errors.Is(err, errNoCLI) {
		return sess
	}
	if err != nil {
		// The record is how the CLI tells this helper from one too old for
		// mode 3, so its absence is worth a line; the browser core runs
		// either way.
		s.helperLog("session registry unavailable, no record written: %v", err)
		return sess
	}
	sess.reg = reg
	return sess
}

// publish writes the session's record for the core now running: the browser
// surface, TUN-aware, and who owns which process. It carries no port, no
// credentials and nothing about the server.
//
// The write happens under the lock endSession clears the session with, and
// only while the session is still the current one: endSession withdraws the
// record after it lets go of the lock, so a record it withdrew is never
// written back by a launch that finished in the meantime.
func (s *supervisor) publish(sess *coreSession, pid int, started time.Time) {
	if sess.reg == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.want != sess {
		return
	}
	sess.generation++
	rec := &observe.Record{
		SessionID: sess.id, Generation: sess.generation, Surface: observe.SurfaceBrowser, TUNAware: true,
		Owner:     observe.Owner{PID: os.Getpid(), StartedAt: helperStarted.Unix(), UID: os.Getuid()},
		Child:     observe.Child{PID: pid, StartedAt: started.Unix()},
		Core:      observe.CoreRef{ID: sess.core.ID(), Version: versionAsync(sess.core).value()},
		Lifecycle: observe.Active, StartedAt: sess.started, UpdatedAt: observe.Now().Unix(),
		Label: observe.Label{Source: "none"},
		Stats: observe.Stats{State: "unsupported", Reason: "the browser helper's traffic is the extension's to show"},
	}
	if err := sess.reg.Write(rec); err != nil {
		s.helperLog("session record not written: %v", err)
	}
}

// unpublish withdraws the record: no core of this session runs any more.
func (sess *coreSession) unpublish() {
	if sess.reg != nil {
		_ = sess.reg.Remove(sess.id)
	}
}

// endSession ends the current core session -- or, given one, only that one,
// so a late word about a session already replaced cannot end its successor.
// Its watch stops and its record goes; the core itself is the caller's.
func (s *supervisor) endSession(only *coreSession) {
	s.mu.Lock()
	sess, f := s.want, s.follow
	if sess == nil || (only != nil && sess != only) {
		s.mu.Unlock()
		return
	}
	s.want, s.follow, s.applied = nil, nil, tunState{}
	s.mu.Unlock()
	f.stop()
	sess.unpublish()
}

// bindPreference is the extension's adapter preference as last sent.
func (s *supervisor) bindPreference() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bindPref
}

// describe words a capture state for the helper's log. Never the gateway's
// credentials: the log travels to the extension.
func (st tunState) describe() string {
	switch st.mode {
	case tunThrough:
		return "the capture is active"
	case tunHeld:
		return "the capture holds the machine fail-closed"
	}
	return "no capture is up"
}

// retune brings a session's core in step with the capture: restarted through
// the gateway, restarted as it always ran, or stopped while the machine is
// held fail-closed. Called from the session's watch; a watch whose session has
// ended changes nothing.
func (s *supervisor) retune(f *tunFollower, st tunState) {
	s.life.Lock()
	defer s.life.Unlock()
	s.mu.Lock()
	sess, applied, mine := s.want, s.applied, s.follow == f
	s.mu.Unlock()
	if !mine || sess == nil || applied.sameCore(st) {
		return
	}
	s.helperLog("mode 3: %s; restarting the core on port %d", st.describe(), sess.port)
	s.setRetuning(true)
	defer s.setRetuning(false)
	s.quietStop()
	sess.unpublish()
	s.mu.Lock()
	if s.want == sess {
		// A stop that landed meanwhile has already reset this.
		s.applied = st
	}
	s.mu.Unlock()
	if st.mode == tunHeld {
		s.helperLog("mode 3: the core stays stopped until the capture recovers")
		return
	}
	err := s.launch(sess, st, true)
	if err == nil || err == errSessionOver {
		return
	}
	s.helperLog("mode 3: the core did not come back: %v", err)
	// The browser still points at this port. Say the core is gone, as a crash
	// would, so the extension stops sending traffic into nothing.
	s.endSession(sess)
	if s.notify != nil {
		s.notify("child_exit", map[string]any{"port": sess.port, "error": err.Error(), "exited": false})
	}
}

func (s *supervisor) setRetuning(on bool) {
	s.mu.Lock()
	s.retuning = on
	s.mu.Unlock()
}

// sessionPort is what `ping` reports: the port of the core session, whether or
// not its core is up at this moment. While mode 3 holds the core stopped, or
// the watch is restarting it, the browser's proxy still names this port and
// the session still means to serve it; reporting 0 there read as a dead core,
// and the extension's reload then ended the very session that was about to
// come back. held and restarting say why nothing answers on it. With no
// session it is the running core's port, which is 0 when none runs.
func (s *supervisor) sessionPort() (port int, held, restarting bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.want == nil {
		if s.cmd == nil {
			return 0, false, false
		}
		return s.port, false, false
	}
	return s.want.port, s.applied.mode == tunHeld && s.cmd == nil, s.retuning
}

// quietStop stops the running core for a restart, without the exit reaching
// the extension, and returns once the core is gone and its port free.
func (s *supervisor) quietStop() {
	s.mu.Lock()
	cmd, done := s.cmd, s.childDone
	s.silenced = cmd
	s.mu.Unlock()
	if cmd == nil {
		return
	}
	s.stopChild()
	// stopChild kills a core that ignores SIGTERM once stopGrace is out, so
	// this wait ends.
	<-done
}
