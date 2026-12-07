package tun

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func plainFile(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "core")
	if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestXattrACLPlainFile(t *testing.T) {
	if err := xattrACL(plainFile(t)); err != nil {
		t.Fatalf("a plain file was refused: %v", err)
	}
}

func TestXattrACLRefusesAnACL(t *testing.T) {
	if _, err := exec.LookPath("setfacl"); err != nil {
		t.Skip("no setfacl")
	}
	p := plainFile(t)
	if out, err := exec.Command("setfacl", "-m", "u:nobody:rw", p).CombinedOutput(); err != nil {
		t.Skipf("filesystem without ACLs: %s", out)
	}
	err := xattrACL(p)
	if err == nil || !strings.Contains(err.Error(), "carries an access control list") {
		t.Fatalf("a file with an ACL was accepted: %v", err)
	}
}

func setXattr(t *testing.T, n int, err error) {
	t.Helper()
	old := lgetxattr
	lgetxattr = func(string, string, []byte) (int, error) { return n, err }
	t.Cleanup(func() { lgetxattr = old })
}

func TestXattrACLErrors(t *testing.T) {
	cases := []struct {
		name string
		n    int
		err  error
		want string // empty: accepted
	}{
		{"enodata", -1, unix.ENODATA, ""},
		{"enotsup", -1, unix.ENOTSUP, ""},
		{"eopnotsupp", -1, unix.EOPNOTSUPP, ""},
		{"eio", -1, unix.EIO, "reading the access control list"},
		{"acl", 44, nil, "carries an access control list"},
		{"empty", 0, nil, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			setXattr(t, c.n, c.err)
			err := xattrACL("/x")
			if c.want == "" {
				if err != nil {
					t.Fatalf("refused: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want %q, got %v", c.want, err)
			}
		})
	}
}

// VerifyCore needs root-owned files, which a test cannot make; so this pins that
// aclCheck, the function VerifyCore calls, is the xattr reader on linux.
func TestVerifyCoreUsesTheLinuxACLCheck(t *testing.T) {
	setXattr(t, 44, nil)
	err := aclCheck(plainFile(t))
	if err == nil || !strings.Contains(err.Error(), "carries an access control list") {
		t.Fatalf("aclCheck is not the xattr reader: %v", err)
	}
}
