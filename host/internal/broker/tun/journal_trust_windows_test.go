package tun

import (
	"os"

	"golang.org/x/sys/windows"
)

// The logic tests keep their state in t.TempDir(), a directory of the user who
// runs `go test`: the product refuses a record that user may write (review H5),
// and could not hand its temp files to the administrators without an elevated
// token. So every test of this package reads and prepares records through the
// product's own check with one more trusted SID, the test's own user. The
// refusals that matter still hold: a record the Users group may write, a link
// (journal_windows_test.go, on a state directory with the service's
// descriptor), a record of anyone else.
func init() {
	me := testUserSID()
	trusted := func(sid string) bool { return trustedJournalOwner(sid) || sid == me }
	journalRead = func(path string) ([]byte, error) { return readJournalFor(path, trusted) }
	journalPrepare = func(f *os.File) error { return prepareJournalFileFor(f, trusted) }
}

func testUserSID() string {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		panic(err)
	}
	return u.User.Sid.String()
}
