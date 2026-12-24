package service

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestParseBrokerArgvRefuses(t *testing.T) {
	if _, err := parseBrokerArgv(nil); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Errorf("an empty command line: %v", err)
	}
	// A flag nobody wrote into the definition is not guessed at.
	if _, err := parseBrokerArgv([]string{"/x/noctis-broker", "--sudo", "1"}); err == nil || !strings.Contains(err.Error(), `unexpected argument "--sudo"`) {
		t.Errorf("an unknown flag: %v", err)
	}
}

// The drop-in is only reported written when it was: each step that fails
// names the path and leaves networkd unrestarted.
func TestEnsureNetworkdFailures(t *testing.T) {
	t.Run("the directory is not root's", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("networkd is linux's")
		}
		lay, f := networkdLayout(t), networkdFake(true)
		lay.SkipOwnerCheck = false
		got := EnsureNetworkd(f, lay, true)
		if got.Err == nil || !strings.HasPrefix(got.Err.Error(), "writing "+lay.NetworkdDropIn+": ") || got.State != "" {
			t.Fatalf("result = %+v", got)
		}
		if exists(lay.NetworkdDropIn) || f.ranPrefix("systemctl", "restart") {
			t.Error("a drop-in went under a directory root does not own")
		}
	})
	t.Run("the directory cannot be made", func(t *testing.T) {
		lay, f := networkdLayout(t), networkdFake(true)
		// A file where the directory should be.
		_ = os.WriteFile(filepath.Dir(lay.NetworkdDropIn), nil, 0o644)
		got := EnsureNetworkd(f, lay, true)
		if got.Err == nil || got.State != "" || f.ranPrefix("systemctl", "restart") {
			t.Fatalf("result = %+v", got)
		}
	})
	t.Run("the file cannot be written", func(t *testing.T) {
		lay, f := networkdLayout(t), networkdFake(true)
		// A directory with something in it holds the file's name.
		_ = os.MkdirAll(filepath.Join(lay.NetworkdDropIn, "keep"), 0o755)
		got := EnsureNetworkd(f, lay, true)
		if got.Err == nil || got.State != "" || f.ranPrefix("systemctl", "restart") {
			t.Fatalf("result = %+v", got)
		}
	})
}

func TestLinuxEnsureAccountFailures(t *testing.T) {
	boom := errors.New("useradd: cannot lock /etc/passwd")
	f := newFake()
	f.on("getent passwd noctis-gw", "", errors.New("exit status 2"))
	f.on(strings.Join(useraddArgv, " "), "", boom)
	if _, err := (LinuxPlatform{}).EnsureAccount(f); !errors.Is(err, boom) {
		t.Errorf("a user that could not be made: %v", err)
	}
	// Made, but the user database does not show it afterwards.
	lost := errors.New("exit status 2")
	f = newFake()
	f.on("getent passwd noctis-gw", "", lost)
	f.on(strings.Join(useraddArgv, " "), "", nil)
	if _, err := (LinuxPlatform{}).EnsureAccount(f); !errors.Is(err, lost) {
		t.Errorf("a user that could not be read back: %v", err)
	}
	// A passwd entry with too few fields is no account.
	f = newFake()
	f.on("getent passwd noctis-gw", "noctis-gw:x:960\n", nil)
	if _, err := (LinuxPlatform{}).EnsureAccount(f); err == nil || !strings.Contains(err.Error(), "unexpected passwd entry") {
		t.Errorf("a short entry: %v", err)
	}
}

// A unit file that systemd has not read must not be enabled.
func TestLinuxStartStopsAtAFailedReload(t *testing.T) {
	f := newFake()
	f.on("systemctl daemon-reload", "", errors.New("Failed to connect to bus"))
	if err := (LinuxPlatform{}).Start(f, Layout{}); err == nil || !strings.Contains(err.Error(), "bus") {
		t.Fatalf("err = %v", err)
	}
	if f.ranPrefix("systemctl", "enable") {
		t.Errorf("enabled after a failed reload: %q", f.calls)
	}
}

func TestLinuxReadArgsFailures(t *testing.T) {
	lay := Layout{Plist: filepath.Join(t.TempDir(), "unit.service")}
	if _, err := (LinuxPlatform{}).ReadArgs(nil, lay); err == nil {
		t.Error("a unit that is not there was read")
	}
	_ = os.WriteFile(lay.Plist, []byte("[Service]\nExecStart=/x/noctis-broker --state \"/unterminated\n"), 0o644)
	if _, err := (LinuxPlatform{}).ReadArgs(nil, lay); err == nil || !strings.Contains(err.Error(), "unterminated quote") {
		t.Errorf("an unterminated quote: %v", err)
	}
}

// errSCM is an SCM that fails where it is told to, to see what the platform
// reports and what it leaves undone.
type errSCM struct {
	openErr, createErr error
	svc                *errService
	created            int
}

type errService struct {
	cfg                          winServiceConfig
	cfgErr, updateErr, recErr    error
	stopErr, deleteErr, startErr error
	updated, deleted             bool
}

func (m *errSCM) connect() (scmConn, error) { return m, nil }
func (m *errSCM) Close() error              { return nil }
func (m *errSCM) Open(string) (scmService, error) {
	if m.openErr != nil {
		return nil, m.openErr
	}
	return m.svc, nil
}
func (m *errSCM) Create(string, winServiceConfig) (scmService, error) {
	if m.createErr != nil {
		return nil, m.createErr
	}
	m.created++
	return m.svc, nil
}

func (s *errService) Close() error                      { return nil }
func (s *errService) Config() (winServiceConfig, error) { return s.cfg, s.cfgErr }
func (s *errService) Update(winServiceConfig) error     { s.updated = true; return s.updateErr }
func (s *errService) SetRecovery(winRecovery) error     { return s.recErr }
func (s *errService) Start() error                      { return s.startErr }
func (s *errService) Stop() error                       { return s.stopErr }
func (s *errService) Status() (uint32, uint32, error)   { return stateStopped, 0, nil }
func (s *errService) Delete() error                     { s.deleted = true; return s.deleteErr }

func TestWindowsPlatformReportsWhatTheSCMRefuses(t *testing.T) {
	boom := errors.New("access denied")
	plat := func(m *errSCM) WindowsPlatform { return WindowsPlatform{connect: m.connect} }
	t.Run("create", func(t *testing.T) {
		m := &errSCM{openErr: errServiceMissing, createErr: boom}
		if err := plat(m).PlaceDefinition(nil, Layout{}, testLine); !errors.Is(err, boom) || !strings.Contains(err.Error(), "creating the service") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("open", func(t *testing.T) {
		m := &errSCM{openErr: boom}
		if err := plat(m).PlaceDefinition(nil, Layout{}, testLine); !errors.Is(err, boom) || m.created != 0 {
			t.Fatalf("err = %v, created %d", err, m.created)
		}
	})
	t.Run("update", func(t *testing.T) {
		m := &errSCM{svc: &errService{updateErr: boom}}
		if err := plat(m).PlaceDefinition(nil, Layout{}, testLine); !errors.Is(err, boom) || !strings.Contains(err.Error(), "updating the service") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("recovery", func(t *testing.T) {
		m := &errSCM{svc: &errService{recErr: boom}}
		if err := plat(m).PlaceDefinition(nil, Layout{}, testLine); !errors.Is(err, boom) || !strings.Contains(err.Error(), "recovery actions") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("an unreadable command line is never stored", func(t *testing.T) {
		m := &errSCM{svc: &errService{}}
		if err := plat(m).PlaceDefinition(nil, Layout{}, `"C:\unterminated`); err == nil || m.svc.updated || m.created != 0 {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("delete", func(t *testing.T) {
		m := &errSCM{svc: &errService{deleteErr: boom}}
		what, err := plat(m).RemoveDefinition(nil)
		if what != "" || !errors.Is(err, boom) || !strings.Contains(err.Error(), "deleting the service") {
			t.Fatalf("%q %v", what, err)
		}
	})
	t.Run("restart does not start a service that would not stop", func(t *testing.T) {
		m := &errSCM{svc: &errService{stopErr: boom}}
		if err := plat(m).Restart(nil); !errors.Is(err, boom) || !strings.Contains(err.Error(), "stopping the service") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("read args: the config", func(t *testing.T) {
		m := &errSCM{svc: &errService{cfgErr: boom}}
		if _, err := plat(m).ReadArgs(nil, Layout{}); !errors.Is(err, boom) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("read args: the command line", func(t *testing.T) {
		m := &errSCM{svc: &errService{cfg: winServiceConfig{CommandLine: `"C:\unterminated`}}}
		if _, err := plat(m).ReadArgs(nil, Layout{}); err == nil || !strings.Contains(err.Error(), "unterminated quote") {
			t.Fatalf("err = %v", err)
		}
	})
}

// An SCM that cannot be reached is reported as it is, not read as "no service".
func TestWindowsPlatformSCMUnreachable(t *testing.T) {
	boom := errors.New("access denied")
	plat := winPlatform(&fakeSCM{connectErr: boom})
	if _, err := plat.ReadArgs(nil, Layout{}); !errors.Is(err, boom) {
		t.Errorf("ReadArgs: %v", err)
	}
	if _, err := plat.Running(nil); !errors.Is(err, boom) {
		t.Errorf("Running: %v", err)
	}
	if plat.Defined(nil) {
		t.Error("an unreachable SCM has a service")
	}
}
