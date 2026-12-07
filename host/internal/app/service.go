package app

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"noctis/internal/privileged"
	"noctis/internal/service"
)

// ServiceState is where the installed privileged component stands, from the
// point of view of the user asking.
type ServiceState string

const (
	ServiceAbsent   ServiceState = "absent"    // nothing installed and nothing listening
	ServiceRunning  ServiceState = "running"   // answering, and the one this CLI ships with
	ServiceStopped  ServiceState = "stopped"   // installed, but not answering
	ServiceDisabled ServiceState = "disabled"  // installed, and switched off (Login Items, systemd, the SCM start type)
	ServiceOutdated ServiceState = "outdated"  // answering, but another build than this CLI's
	ServiceNotOwner ServiceState = "not-owner" // answering, and refusing this user
)

// ServiceStatus is the installed service as status, doctor and the report see it.
type ServiceStatus struct {
	State   ServiceState     `json:"state"`
	Version string           `json:"version,omitempty"`
	Build   string           `json:"build,omitempty"`
	Receipt *service.Receipt `json:"receipt,omitempty"`
	Reason  string           `json:"reason,omitempty"`
	// BootNotice is the running service's word that the network was already
	// up when it started at boot (privileged.StatusInfo.BootNotice).
	BootNotice string `json:"bootNotice,omitempty"`
}

// ServiceProbe is what ServiceStatus reads besides the socket: where the
// service lives, whether its definition is in place, whether launchd has it
// switched off, and which build sits beside this CLI.
type ServiceProbe interface {
	Layout() service.Layout
	// Installed is whether the service's definition is in place: the plist or
	// the unit file, or on Windows the service in the SCM.
	Installed() bool
	Disabled() bool
	SiblingBuild() string
}

// probeGOOS is the OS the system probe reads the service for; a variable so
// tests can model the other one.
var probeGOOS = runtime.GOOS

// systemServiceProbe is this machine. Whether launchd has the service loaded is
// not asked: launchctl answers that only to root, and the socket answers it
// for anyone.
type systemServiceProbe struct {
	disabledList func() (string, error)
	// printJob is launchctl print of the job, which answers anyone: the job
	// as launchd holds it, or that it cannot find it.
	printJob func() (string, error)
	exe      func() (string, error)
	// isEnabled is systemctl is-enabled of the unit: its trimmed stdout. The
	// exit status is non-zero for "disabled", so callers ignore the error.
	isEnabled func() (string, error)
	// scm reads a service from Windows' SCM with query rights only.
	scm func(name string) (service.ServiceQuery, error)
}

func newSystemServiceProbe() systemServiceProbe {
	return systemServiceProbe{
		disabledList: func() (string, error) {
			out, err := exec.Command("launchctl", "print-disabled", "system").Output()
			return string(out), err
		},
		printJob: func() (string, error) {
			out, err := exec.Command("launchctl", "print", "system/"+service.Label).CombinedOutput()
			return string(out), err
		},
		exe: os.Executable,
		isEnabled: func() (string, error) {
			out, err := exec.Command("systemctl", "is-enabled", service.Label+".service").Output()
			return strings.TrimSpace(string(out)), err
		},
		scm: service.QueryService,
	}
}

// Layout is the layout of the OS probed. One with no layout of its own reads
// as macOS's, whose paths simply are not there.
func (systemServiceProbe) Layout() service.Layout {
	lay, err := service.LayoutFor(probeGOOS, "")
	if err != nil {
		return service.DarwinLayout("")
	}
	return lay
}

// Installed is a definition in place. On Windows it is the SCM's, which
// answers a query from anyone; a service it will not describe is taken for
// none, as a missing file is.
func (p systemServiceProbe) Installed() bool {
	if probeGOOS == "windows" {
		q, ok := p.windowsService()
		return ok && q.Defined
	}
	lay := p.Layout()
	if lay.Plist == "" {
		return false
	}
	_, err := os.Stat(lay.Plist)
	return err == nil
}

// windowsService is the broker's service as the SCM shows it to this user.
func (p systemServiceProbe) windowsService() (service.ServiceQuery, bool) {
	if p.scm == nil {
		return service.ServiceQuery{}, false
	}
	q, err := p.scm(service.ServiceName)
	return q, err == nil
}

// Disabled is the service turned off with its definition in place. On Linux
// that is systemd's disabled or masked; on macOS, unloaded by the Login Items
// switch or disabled in launchd's override list; on Windows, a start type that
// does not bring it up at boot (disabled, or on demand and not running).
func (p systemServiceProbe) Disabled() bool {
	if probeGOOS == "windows" {
		q, ok := p.windowsService()
		return ok && q.Off()
	}
	if probeGOOS == "linux" {
		if p.isEnabled == nil {
			return false
		}
		out, _ := p.isEnabled()
		switch out {
		case "disabled", "masked", "masked-runtime", "linked", "linked-runtime":
			return true
		}
		return false
	}
	return p.unloaded() || p.launchdDisabled()
}

// unloaded is the Login Items switch. Measured on macOS 27: switched off, the
// job is unloaded while launchd's override list still says enabled, and the
// switch's own record is readable only by an administrator. A print that
// fails for any other reason says nothing.
func (p systemServiceProbe) unloaded() bool {
	if p.printJob == nil {
		return false
	}
	out, _ := p.printJob()
	return strings.Contains(out, "Could not find service")
}

func (p systemServiceProbe) launchdDisabled() bool {
	out, err := p.disabledList()
	if err != nil {
		return false
	}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) == 3 && strings.Trim(f[0], `"`) == service.Label {
			return f[2] == "disabled" || f[2] == "true"
		}
	}
	return false
}

// SiblingBuild is the build id of the noctis-broker shipped beside this
// executable (noctis-broker.exe on Windows), "" when there is none.
func (p systemServiceProbe) SiblingBuild() string {
	exe, err := p.exe()
	if err != nil {
		return ""
	}
	f, err := os.Open(p.Layout().BrokerIn(filepath.Dir(exe)))
	if err != nil {
		return ""
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}

func (a *App) serviceProbe() ServiceProbe {
	if a.Service != nil {
		return a.Service
	}
	return newSystemServiceProbe()
}

// ServiceLayout is where the installed service lives on this machine.
func (a *App) ServiceLayout() service.Layout { return a.serviceProbe().Layout() }

// ServiceStatus says where the privileged component stands and, through its
// state, what the user should do about it.
func (a *App) ServiceStatus() ServiceStatus {
	probe := a.serviceProbe()
	lay := probe.Layout()
	var st ServiceStatus
	st.Receipt, _ = service.LoadReceipt(lay.Receipt)
	installed := probe.Installed()
	link := a.brokerLink()
	trusted, reason := link.Trusted()
	switch {
	case !installed && !trusted:
		st.State, st.Reason = ServiceAbsent, reason
		return st
	case installed && probe.Disabled():
		st.State = ServiceDisabled
		return st
	case !trusted:
		st.State, st.Reason = ServiceStopped, reason
		return st
	}
	conn, err := link.Dial()
	if err != nil {
		st.State, st.Reason = ServiceStopped, err.Error()
		return st
	}
	defer conn.Close()
	asker, ok := conn.(interface {
		Status() (privileged.StatusInfo, error)
	})
	if !ok {
		st.State = ServiceRunning
		return st
	}
	info, err := asker.Status()
	var perr *privileged.Error
	switch {
	case errors.As(err, &perr) && perr.Code == privileged.CodeDenied:
		st.State, st.Reason = ServiceNotOwner, perr.Message
		return st
	case err != nil:
		st.State, st.Reason = ServiceStopped, err.Error()
		return st
	}
	st.Version, st.Build = info.BrokerVersion, info.BrokerBuild
	st.BootNotice = info.BootNotice
	if sib := probe.SiblingBuild(); sib != "" && st.Build != "" && sib != st.Build {
		st.State = ServiceOutdated
		return st
	}
	st.State = ServiceRunning
	return st
}
