package tun

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func coreFile(t *testing.T, body string) (string, string) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "sing-box")
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(body))
	return p, hex.EncodeToString(sum[:])
}

var (
	rootCore = CoreInfo{Regular: true, OwnerUID: 0, Mode: 0o755}
	rootDir  = CoreInfo{OwnerUID: 0, Mode: 0o755 | fs.ModeDir}
)

// fakeFS describes the opened core as file, and every directory as rootDir
// unless dirs says otherwise. It records the directories asked about.
type fakeFS struct {
	file    CoreInfo
	fileErr error
	dirs    map[string]CoreInfo
	dirErr  map[string]error
	asked   []string
}

func (f *fakeFS) install(t *testing.T) {
	t.Helper()
	oldOpen, oldPath := statOpen, statPath
	statOpen = func(*os.File) (CoreInfo, error) { return f.file, f.fileErr }
	statPath = func(p string) (CoreInfo, error) {
		f.asked = append(f.asked, p)
		if err := f.dirErr[p]; err != nil {
			return CoreInfo{}, err
		}
		if d, ok := f.dirs[p]; ok {
			return d, nil
		}
		return rootDir, nil
	}
	t.Cleanup(func() { statOpen, statPath = oldOpen, oldPath })
	// The fake entries carry no ACL; a test that wants one sets its own ls.
	setLs(t, func(_ context.Context, _ string, args ...string) (string, string, error) {
		return lsOut(args[len(args)-1]), "", nil
	})
}

func setLs(t *testing.T, r Runner) {
	t.Helper()
	old := lsRun
	lsRun = r
	t.Cleanup(func() { lsRun = old })
}

// lsOut is what `/bin/ls -lde` prints for an entry with no ACL.
func lsOut(path string) string { return "-rwxr-xr-x@ 1 root  wheel  100 Oct 30 12:00 " + path + "\n" }

func rootFS(t *testing.T) *fakeFS {
	f := &fakeFS{file: rootCore}
	f.install(t)
	return f
}

func TestNewCaptureRunsAsRootUnderTheGatewayGid(t *testing.T) {
	rootFS(t)
	bin, digest := coreFile(t, "the pinned core")
	dir := t.TempDir()
	var got *exec.Cmd
	c := NewCapture(bin, digest, 0, 4242, dir, basicProbe(), func(cmd *exec.Cmd) error {
		got = cmd
		return errors.New("not here")
	})
	if _, err := c.Start([]byte(`{}`)); err == nil || !strings.Contains(err.Error(), "not here") {
		t.Fatalf("err %v", err)
	}
	a := got.SysProcAttr
	if a == nil || a.Credential == nil || a.Credential.Uid != 0 || a.Credential.Gid != 4242 || !a.Credential.NoSetGroups || !a.Setpgid {
		t.Fatalf("attr %+v", a)
	}
	want := []string{bin, "run", "-c", filepath.Join(dir, captureFile), "-D", dir}
	if len(got.Args) != len(want) {
		t.Fatalf("args %q", got.Args)
	}
	for i := range want {
		if got.Args[i] != want[i] {
			t.Fatalf("args %q", got.Args)
		}
	}
}

func TestCaptureWrongDigestNeverStarts(t *testing.T) {
	rootFS(t)
	bin, _ := coreFile(t, "the pinned core")
	dir := t.TempDir()
	called := false
	c := NewCapture(bin, strings.Repeat("ab", 32), 0, 4242, dir, basicProbe(), func(*exec.Cmd) error {
		called = true
		return nil
	})
	if _, err := c.Start([]byte(`{}`)); err == nil || !strings.Contains(err.Error(), "digest") {
		t.Fatalf("err %v", err)
	}
	if called {
		t.Fatal("the starter ran for a core with the wrong digest")
	}
	noFile(t, dir)
}

func TestNewCaptureDefaultsToTheRealProbe(t *testing.T) {
	c := NewCapture("/opt/sing-box", "", 0, 4242, t.TempDir(), nil, nil).(*capture)
	if _, ok := c.probe.(routeProbe); !ok || c.start == nil {
		t.Fatalf("probe %T", c.probe)
	}
	// ifconfig -l needs no privilege and always lists lo0.
	if !c.probe.Exists("lo0") {
		t.Fatal("lo0 not listed")
	}
}

func TestStatCoreReadsOwnerAndKind(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "core")
	if err := os.WriteFile(f, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	info, err := lstatCore(f)
	if err != nil || !info.Regular || info.Symlink || info.OwnerUID != os.Getuid() {
		t.Fatalf("%+v %v", info, err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(f, link); err != nil {
		t.Fatal(err)
	}
	if info, err := lstatCore(link); err != nil || !info.Symlink || info.Regular {
		t.Fatalf("%+v %v", info, err)
	}
	if _, err := lstatCore(filepath.Join(dir, "absent")); err == nil {
		t.Fatal("absent file stat")
	}
	if info, err := lstatCore(dir); err != nil || !info.Mode.IsDir() || info.OwnerUID != os.Getuid() {
		t.Fatalf("dir %+v %v", info, err)
	}
	fh, err := os.Open(f)
	if err != nil {
		t.Fatal(err)
	}
	if info, err := fstatCore(fh); err != nil || !info.Regular || info.OwnerUID != os.Getuid() {
		t.Fatalf("fstat %+v %v", info, err)
	}
	fh.Close()
	if _, err := fstatCore(fh); err == nil {
		t.Fatal("fstat of a closed file")
	}
}

func TestVerifyCoreRealFilesystemRefusesUserOwned(t *testing.T) {
	// Without the seams, a test's own files are not root's and are refused.
	bin, digest := coreFile(t, "the pinned core")
	if err := VerifyCore(bin, digest); err == nil {
		t.Fatal("a user's file under a user's directory was accepted")
	}
}

func TestVerifyCoreRefusesWritableOrWrongDigest(t *testing.T) {
	path, digest := coreFile(t, "the pinned core")
	f := rootFS(t)
	if err := VerifyCore(path, digest); err != nil {
		t.Fatal(err)
	}
	// Every directory from the core's up to / was checked.
	want := []string{}
	for d := filepath.Dir(path); ; d = filepath.Dir(d) {
		want = append(want, d)
		if d == "/" {
			break
		}
	}
	if strings.Join(f.asked, "|") != strings.Join(want, "|") {
		t.Fatalf("asked %q, want %q", f.asked, want)
	}
	other := strings.Repeat("ab", 32)
	err := VerifyCore(path, other)
	if err == nil || !strings.Contains(err.Error(), other[:12]) || strings.Contains(err.Error(), other[:13]) || strings.Contains(err.Error(), digest) {
		t.Fatalf("mismatch error %v", err)
	}
	for name, d := range map[string]string{
		"upper":  strings.ToUpper(digest),
		"short":  digest[:63],
		"nonhex": strings.Repeat("zz", 32),
		"empty":  "",
	} {
		if err := VerifyCore(path, d); err == nil {
			t.Fatalf("%s digest accepted", name)
		}
	}
	if err := VerifyCore("sing-box", digest); err == nil {
		t.Fatal("a relative path accepted")
	}
	for name, info := range map[string]CoreInfo{
		"user owned":     {Regular: true, OwnerUID: 501, Mode: 0o755},
		"group writable": {Regular: true, OwnerUID: 0, Mode: 0o775},
		"world writable": {Regular: true, OwnerUID: 0, Mode: 0o757},
		"directory":      {OwnerUID: 0, Mode: 0o755 | fs.ModeDir},
		"unknown owner":  {Regular: true, OwnerUID: -1, Mode: 0o755},
	} {
		t.Run("file "+name, func(t *testing.T) {
			(&fakeFS{file: info}).install(t)
			if err := VerifyCore(path, digest); err == nil {
				t.Fatal("accepted")
			}
		})
	}
	t.Run("fstat fails", func(t *testing.T) {
		(&fakeFS{fileErr: errors.New("bad fd")}).install(t)
		if err := VerifyCore(path, digest); err == nil || !strings.Contains(err.Error(), "bad fd") {
			t.Fatalf("err %v", err)
		}
	})
	parent := filepath.Dir(path)
	grand := filepath.Dir(parent)
	for name, d := range map[string]struct {
		at   string
		info CoreInfo
	}{
		"writable parent":        {parent, CoreInfo{OwnerUID: 0, Mode: 0o777 | fs.ModeDir}},
		"group-writable parent":  {parent, CoreInfo{OwnerUID: 0, Mode: 0o775 | fs.ModeDir}},
		"user-owned grandparent": {grand, CoreInfo{OwnerUID: 501, Mode: 0o755 | fs.ModeDir}},
		"symlinked parent":       {parent, CoreInfo{OwnerUID: 0, Symlink: true, Mode: 0o755 | fs.ModeSymlink}},
		"sticky root dir":        {grand, CoreInfo{OwnerUID: 0, Mode: 0o755 | fs.ModeDir | fs.ModeSticky}},
		"parent not a dir":       {parent, CoreInfo{OwnerUID: 0, Regular: true, Mode: 0o755}},
		"writable root":          {"/", CoreInfo{OwnerUID: 0, Mode: 0o777 | fs.ModeDir}},
	} {
		t.Run(name, func(t *testing.T) {
			(&fakeFS{file: rootCore, dirs: map[string]CoreInfo{d.at: d.info}}).install(t)
			err := VerifyCore(path, digest)
			if err == nil || !strings.Contains(err.Error(), d.at+" ") {
				t.Fatalf("err %v does not name %s", err, d.at)
			}
		})
	}
	t.Run("parent stat fails", func(t *testing.T) {
		(&fakeFS{file: rootCore, dirErr: map[string]error{grand: errors.New("eperm")}}).install(t)
		if err := VerifyCore(path, digest); err == nil {
			t.Fatal("accepted")
		}
	})
	t.Run("open fails", func(t *testing.T) {
		rootFS(t)
		if err := VerifyCore(filepath.Join(t.TempDir(), "absent"), digest); err == nil {
			t.Fatal("accepted")
		}
	})
	t.Run("leaf is a symlink", func(t *testing.T) {
		// The open does not follow it, whatever the stats say.
		rootFS(t)
		link := filepath.Join(t.TempDir(), "link")
		if err := os.Symlink(path, link); err != nil {
			t.Fatal(err)
		}
		if err := VerifyCore(link, digest); err == nil || !strings.Contains(err.Error(), "symlink") {
			t.Fatalf("a symlink was followed: %v", err)
		}
	})
	t.Run("read fails", func(t *testing.T) {
		rootFS(t)
		if err := VerifyCore(t.TempDir(), digest); err == nil {
			t.Fatal("a directory hashed")
		}
	})
}

// An extended ACL can grant a write the mode bits deny, so the core and every
// directory above it are refused when they carry one, whatever their owner and
// mode say. ls is how it is read; one that cannot be run is a refusal too.
func TestVerifyCoreRefusesAnACL(t *testing.T) {
	path, digest := coreFile(t, "the pinned core")
	parent := filepath.Dir(path)
	for name, at := range map[string]string{"core": path, "parent": parent, "root": "/"} {
		t.Run(name, func(t *testing.T) {
			rootFS(t)
			var asked []string
			setLs(t, func(_ context.Context, _ string, args ...string) (string, string, error) {
				p := args[len(args)-1]
				asked = append(asked, strings.Join(args, " "))
				if p == at {
					// With extended attributes the mode shows @, not +: the
					// entry lines are what say an ACL is there.
					return "-rwxr-xr-x@ 1 root  wheel  100 Oct 30 12:00 " + p + "\n 0: group:everyone allow write\n", "", nil
				}
				return lsOut(p), "", nil
			})
			err := VerifyCore(path, digest)
			if err == nil || !strings.Contains(err.Error(), at+" ") || !strings.Contains(err.Error(), "access control list") {
				t.Fatalf("an ACL on %s was accepted: %v", at, err)
			}
			if len(asked) == 0 || !strings.HasPrefix(asked[0], "-lde ") {
				t.Fatalf("ls asked %q", asked)
			}
		})
	}
	t.Run("plus without entries", func(t *testing.T) {
		rootFS(t)
		setLs(t, func(_ context.Context, _ string, args ...string) (string, string, error) {
			p := args[len(args)-1]
			if p == parent {
				return "drwxr-xr-x+ 2 root  wheel  64 Oct 30 12:00 " + p + "\n", "", nil
			}
			return lsOut(p), "", nil
		})
		if err := VerifyCore(path, digest); err == nil {
			t.Fatal("a + mode was accepted")
		}
	})
	t.Run("ls fails", func(t *testing.T) {
		rootFS(t)
		setLs(t, func(context.Context, string, ...string) (string, string, error) {
			return "", "ls: \x1b[31mno\x1b[0m", errors.New("exit status 1")
		})
		err := VerifyCore(path, digest)
		if err == nil || strings.Contains(err.Error(), "\x1b") {
			t.Fatalf("an unreadable ACL was accepted or unsanitised: %q", err)
		}
	})
	t.Run("no ls at all", func(t *testing.T) {
		rootFS(t)
		setLs(t, nil)
		if err := VerifyCore(path, digest); !errors.Is(err, errNoACLCheck) {
			t.Fatalf("no way to read an ACL was read as none: %v", err)
		}
	})
	t.Run("ls prints nothing", func(t *testing.T) {
		rootFS(t)
		setLs(t, func(context.Context, string, ...string) (string, string, error) { return "", "", nil })
		if err := VerifyCore(path, digest); err == nil {
			t.Fatal("an empty listing was read as no ACL")
		}
	})
}

// The parser against the real /bin/ls: an ACL a user can put on their own
// file is seen, and a file without one is not.
func TestLsSeesARealACL(t *testing.T) {
	dir := t.TempDir()
	plain := filepath.Join(dir, "plain")
	acl := filepath.Join(dir, "with acl")
	for _, p := range []string{plain, acl} {
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := exec.Command("/bin/chmod", "+a", "everyone allow write", acl).CombinedOutput(); err != nil {
		t.Skipf("chmod +a: %v %s", err, out)
	}
	if err := checkACL(plain); err != nil {
		t.Errorf("a file with no ACL: %v", err)
	}
	if err := checkACL(acl); err == nil {
		t.Error("a real ACL was not seen")
	}
}

// The root helpers the Manager runs are fixed paths with fixed argv: nothing a
// client or the environment says reaches them.
func TestDarwinRootHelperPaths(t *testing.T) {
	if scutilPath != "/usr/sbin/scutil" || dscacheutilPath != "/usr/bin/dscacheutil" || killallPath != "/usr/bin/killall" {
		t.Fatal("a root helper's path moved")
	}
	for _, p := range []string{scutilPath, dscacheutilPath, killallPath} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("%s is not on this macOS: %v", p, err)
		}
	}
	if NewDNSFlusher() == nil || NewResolverReader() == nil || func() bool { p, u := NewGatewayPin(); return p == nil || u == nil }() {
		t.Fatal("a darwin helper is nil")
	}
	if find, restore := NewGatewayRoute(); find == nil || restore == nil {
		t.Fatal("the gateway's route is not put back")
	}
	if apply, restore := NewDNSOverrider(); apply == nil || restore == nil {
		t.Fatal("the DNS override is nil")
	}
	rs, err := NewResolverReader()()
	if err != nil {
		t.Fatalf("the real scutil --dns did not read: %v", err)
	}
	_ = rs // whatever this machine's resolvers are; the parser is tested on a fixture
}
