package service

// Account is the gateway identity the capture core runs under: its uid (0 on macOS, where the core
// runs as root with the gateway group) and gid, and whether this install created it.
type Account struct {
	UID, GID int
	Created  bool
}

// Platform is what installing the privileged component needs from the OS's service manager and user database.
type Platform interface {
	// EnsureAccount finds the gateway identity or creates it.
	EnsureAccount(sys System) (Account, error)
	// AccountInUse reports whether anybody besides the service is a member of the gateway group;
	// an identity in use is never deleted.
	AccountInUse(sys System) bool
	// DeleteAccount deletes the gateway identity unconditionally (the caller decides when).
	DeleteAccount(sys System) error
	// PlaceDefinition writes the service definition (text) to lay.Plist, checked and atomically.
	PlaceDefinition(sys System, lay Layout, text string) error
	// Loaded reports whether the service manager has the service.
	Loaded(sys System) bool
	// Stop unloads the service and waits until it is gone (waitExit); a service that stays is an error.
	Stop(sys System) error
	// Start loads the service definition at lay.Plist; it does not wait for readiness.
	Start(sys System, lay Layout) error
	// Restart kicks a loaded service that does not answer.
	Restart(sys System) error
	// ReadArgs reads the arguments the installed definition starts the broker with.
	ReadArgs(sys System, lay Layout) (BrokerArgs, error)
}
