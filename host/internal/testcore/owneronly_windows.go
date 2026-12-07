package testcore

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

// OwnerOnly says why path is not a file only its owner may read, or "" when
// it is. A mode means nothing on Windows: the file's DACL has to be protected
// (nothing inherited from its folder) and grant the current user, SYSTEM and
// the administrators alone.
func OwnerOnly(path string) string {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err.Error()
	}
	ctl, _, err := sd.Control()
	if err != nil {
		return err.Error()
	}
	if ctl&windows.SE_DACL_PROTECTED == 0 {
		return "the DACL is inherited from the folder"
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		return fmt.Sprintf("no DACL (%v): everyone may open it", err)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err.Error()
	}
	for i := uint16(0); i < dacl.AceCount; i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, uint32(i), &ace); err != nil {
			return err.Error()
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			continue
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if !sid.Equals(user.User.Sid) && !sid.IsWellKnown(windows.WinLocalSystemSid) &&
			!sid.IsWellKnown(windows.WinBuiltinAdministratorsSid) {
			return fmt.Sprintf("%s may open it (mask %#x)", sid, ace.Mask)
		}
	}
	return ""
}
