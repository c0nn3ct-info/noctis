package app

import (
	"context"
	"runtime"
	"time"

	"noctis/internal/core"
	"noctis/internal/domain"
)

// Doctor is the answer to "what is this machine able to run": the cores found,
// their versions, and the directory roots. Read-only; it starts nothing.
type Doctor struct {
	Version  string      `json:"version"`
	Platform string      `json:"platform"`
	Cores    []core.Info `json:"cores"`
	Roots    []Root      `json:"roots"`
	// Preferred is the preferences' core; Default is the one `auto` would pick
	// among the installed ones for a server every core can run.
	Preferred string `json:"preferred"`
	// Privileged is the state of the component mode 3 needs, so a user can see
	// why the mode is not on offer without trying to connect.
	Privileged PrivilegedStatus `json:"privileged"`
	// Linux is what mode 3 depends on there; absent on other systems.
	Linux *LinuxFacts `json:"linux,omitempty"`
	// Windows is the same for Windows.
	Windows *WindowsFacts `json:"windows,omitempty"`
}

// doctorGOOS is a variable so a test can ask for the linux or the Windows
// facts anywhere.
var doctorGOOS = runtime.GOOS

// DoctorTimeout bounds the version probes together; they run concurrently,
// so this is one probe's worth plus slack.
const DoctorTimeout = 8 * time.Second

// Doctor reports the machine.
func (a *App) Doctor(ctx context.Context) (*Doctor, error) {
	st, err := a.Store.Read()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, DoctorTimeout)
	defer cancel()
	priv := a.PrivilegedComponent()
	priv.StrandedCapture = a.strandedCapture()
	d := &Doctor{
		Version:    Version,
		Platform:   runtime.GOOS + "-" + runtime.GOARCH,
		Cores:      core.Installed(ctx, a.Cores),
		Roots:      a.Paths().Roots,
		Preferred:  st.Preferences.PreferredCore,
		Privileged: priv,
	}
	switch doctorGOOS {
	case "linux":
		f := linuxFacts()
		d.Linux = &f
	case "windows":
		f := windowsFacts()
		d.Windows = &f
	}
	return d, nil
}

// InstalledCores is the list of cores this machine has, for the code that
// picks one.
func (a *App) InstalledCores(ctx context.Context) []domain.Core {
	var out []domain.Core
	for _, c := range core.Installed(ctx, a.Cores) {
		if c.Available {
			out = append(out, c.ID)
		}
	}
	return out
}
