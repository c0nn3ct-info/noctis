package service

// ServiceQuery is a service as any signed-in user may read it from the SCM:
// whether it is defined, how it starts and where it stands. Reading takes
// only query rights, which the SCM's default security grants every
// authenticated user, unlike the full access the installer connects with; so
// status and doctor can ask without an elevation.
type ServiceQuery struct {
	Defined   bool
	StartType uint32 // SERVICE_AUTO_START, _DEMAND_START or _DISABLED
	State     uint32 // SERVICE_STOPPED … SERVICE_PAUSED
}

const (
	startDemand   = 3 // SERVICE_DEMAND_START
	startDisabled = 4 // SERVICE_DISABLED
)

// Running is a defined service the SCM reports running.
func (q ServiceQuery) Running() bool { return q.Defined && q.State == stateRunning }

// Off is a defined service that will not run unless somebody starts it:
// disabled, or on demand and not running now. The broker must come up at boot
// to hold the filter, so either is the Windows form of the switched-off
// service (macOS's Login Items switch, systemd's disable).
func (q ServiceQuery) Off() bool {
	return q.Defined && (q.StartType == startDisabled || q.StartType == startDemand && q.State != stateRunning)
}

// Word is the service's standing in one stable word, for doctor and JSON:
// absent, disabled, manual (on demand and stopped), running, starting,
// stopping, stopped or paused.
func (q ServiceQuery) Word() string {
	switch {
	case !q.Defined:
		return "absent"
	case q.StartType == startDisabled:
		return "disabled"
	case q.Off():
		return "manual"
	}
	switch q.State {
	case stateRunning:
		return "running"
	case stateStartPending:
		return "starting"
	case stateStopPending:
		return "stopping"
	case stateStopped:
		return "stopped"
	}
	return "paused"
}

// QueryService reads the named service with query rights only. A service that
// is not there is a zero ServiceQuery and no error; off Windows there is no
// SCM and it fails.
func QueryService(name string) (ServiceQuery, error) { return queryService(name) }
