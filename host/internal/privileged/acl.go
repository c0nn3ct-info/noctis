package privileged

// The well-known SIDs and the write rights the state directory's rule is made
// of, for the other Windows ownership rules (the capture core's) to be made of
// the same parts.
const (
	SystemSID           = systemSID
	AdminsSID           = adminsSID
	TrustedInstallerSID = trustedInstallerSID
	// WriteRights are the rights that let a holder change, replace or take over
	// a file or directory (see stateWriteRights).
	WriteRights = stateWriteRights
)
