package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"os"
	osexec "os/exec"
	"path/filepath"
	"runtime"
	"strconv"

	"noctis/internal/app"
	"noctis/internal/core"
	"noctis/internal/domain"
	"noctis/internal/service"
)

// noctis service <install|status|uninstall>: the privileged component mode 3
// needs, as the machine's own service. Installing and removing need root (an
// administrator on Windows); that half is noctis-broker's own, run through
// sudo or, on Windows, through UAC, so nothing here executes with privilege
// that was not already there.

var (
	// testService, like testBroker, points every command's app at a scratch
	// service instead of this machine's.
	testService app.ServiceProbe
	serviceGOOS = runtime.GOOS
	serviceExe  = os.Executable
	// termExec runs a command on this terminal with its stdio: sudo and what
	// it runs, so sudo can ask for the password, or on an elevated Windows
	// console the broker itself.
	termExec = func(argv []string) error {
		cmd := osexec.Command(argv[0], argv[1:]...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		return cmd.Run()
	}
)

var serviceVerbs = []struct {
	name string
	run  func(e *env, fs *flag.FlagSet, args []string) error
}{
	{"install", runServiceInstall},
	{"status", runServiceStatus},
	{"uninstall", runServiceUninstall},
}

func runService(e *env, fs *flag.FlagSet, args []string) error {
	rest, err := e.parseVerbs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) == 0 {
		return usageError{errors.New(e.cat.T("cmd.service.needVerb"))}
	}
	for _, v := range serviceVerbs {
		if v.name == rest[0] {
			return v.run(e, e.flagSet("noctis service "+v.name), rest[1:])
		}
	}
	return usageError{errors.New(e.cat.T("cmd.service.unknownVerb", "name", rest[0]))}
}

func (e *env) openService() (*app.App, error) {
	a, err := e.open()
	if err == nil && testService != nil {
		a.Service = testService
	}
	return a, err
}

// besideNoctis is a file next to this executable, where a release puts
// noctis-broker; on Windows the program's name takes .exe.
func besideNoctis(name string) (string, error) {
	exe, err := serviceExe()
	if err != nil {
		return "", err
	}
	if serviceGOOS == "windows" && filepath.Ext(name) == "" {
		name += ".exe"
	}
	return filepath.Join(filepath.Dir(exe), name), nil
}

// serviceOwner is who may drive the service: this user's uid, or on Windows
// the SID of the user running this CLI, read before any elevation. Under
// over-the-shoulder UAC the elevated process is another account (the
// administrator who approved), so the SID is passed, never worked out there.
func serviceOwner() (string, error) {
	if serviceGOOS == "windows" {
		return winElevate.UserSID()
	}
	return strconv.Itoa(os.Getuid()), nil
}

// runBroker runs the broker's privileged half with args: through sudo on
// unix; on Windows directly when this console is elevated already, else
// through UAC (runBrokerElevated).
func runBroker(e *env, broker string, args []string) error {
	if serviceGOOS != "windows" {
		if err := termExec(append([]string{"sudo", broker}, args...)); err != nil {
			return codedError{code: exitOperation, err: err}
		}
		return nil
	}
	elevated, err := winElevate.Elevated()
	if err != nil {
		return codedError{code: exitOperation, err: err}
	}
	if elevated {
		if err := termExec(append([]string{broker}, args...)); err != nil {
			return codedError{code: exitOperation, err: err}
		}
		return nil
	}
	return runBrokerElevated(e, broker, args)
}

// runBrokerElevated is the broker through UAC. The elevated process gets a
// console of its own (hidden) and none of this one's stdio, so it is told to
// write what it says into a file this CLI made, which is printed once it
// exits; its exit code becomes this one's. The file starts with a fresh
// random token, and the broker appends only through a handle that shows it
// is this file (reviews C2, B6); a refused one leaves it with the token
// alone, and the output is said to be unavailable.
func runBrokerElevated(e *env, broker string, args []string) error {
	token, err := newLogToken()
	if err != nil {
		return codedError{code: exitOperation, err: err}
	}
	f, err := os.CreateTemp("", "noctis-broker-*.log")
	if err != nil {
		return codedError{code: exitOperation, err: err}
	}
	defer os.Remove(f.Name())
	_, werr := f.WriteString(token + "\n")
	// The path the broker is told is where the handle resolves, so a temp
	// folder named through a junction or an 8.3 name still compares equal.
	logPath, perr := logFinalPath(f)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if err := errors.Join(werr, perr); err != nil {
		return codedError{code: exitOperation, err: err}
	}
	code, err := winElevate.RunAs(broker, append(append([]string{}, args...), "--log", logPath, "--log-token", token))
	if errors.Is(err, errElevationCancelled) {
		return codedError{code: exitOperation, err: errors.New(e.cat.T("service.elevationCancelled"))}
	}
	if err != nil {
		return codedError{code: exitOperation, err: err}
	}
	said, _ := os.ReadFile(logPath)
	said = bytes.TrimPrefix(said, []byte(token+"\n"))
	w := e.out
	if code != 0 {
		w = e.errw
	}
	_, _ = w.Write(said)
	quiet := len(bytes.TrimSpace(said)) == 0
	if code == 0 {
		if quiet {
			fmt.Fprintln(e.errw, e.cat.T("service.brokerQuiet"))
		}
		return nil
	}
	if quiet {
		return codedError{code: int(code), err: errors.New(e.cat.T("service.brokerExit", "code", strconv.FormatUint(uint64(code), 10)))}
	}
	// The broker said why itself, just above.
	return codedError{code: int(code)}
}

// newLogToken is 32 random bytes in hex: the --log file's first line, which
// proves to the elevated broker the file was made for this run.
func newLogToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func runServiceInstall(e *env, fs *flag.FlagSet, args []string) error {
	brokerFlag := fs.String("broker", "", e.cat.T("cli.opt.serviceBroker"))
	coreFlag := fs.String("core", "", e.cat.T("cli.opt.serviceCore"))
	// --force exists on Windows, where the broker otherwise refuses to replace
	// a running service that cannot be shown to be idle (review H1).
	var force *bool
	if serviceGOOS == "windows" {
		force = fs.Bool("force", false, e.cat.T("cli.opt.serviceInstallForce"))
	}
	if _, err := e.parse(fs, args, 0); err != nil {
		return err
	}
	if !app.ModeThreeSupported(serviceGOOS) {
		return codedError{code: exitUnsupported, err: errors.New(e.cat.T("service.unsupported", "os", serviceGOOS))}
	}
	a, err := e.openService()
	if err != nil {
		return err
	}
	broker := *brokerFlag
	if broker == "" {
		if broker, err = besideNoctis("noctis-broker"); err != nil {
			return err
		}
	}
	owner, err := serviceOwner()
	if err != nil {
		return err
	}
	if _, err := os.Stat(broker); err != nil {
		return errors.New(e.cat.T("service.noBroker", "path", broker))
	}
	corePath := *coreFlag
	if corePath == "" {
		if corePath, err = core.Locate(a.Cores, domain.CoreSingBox); err != nil {
			return err
		}
	}
	version, err := core.Version(context.Background(), a.Cores, domain.CoreSingBox, corePath)
	if err != nil {
		return err
	}
	if !service.QualifiedCore(version) {
		return codedError{code: exitUnsupported, err: errors.New(e.cat.T("service.unqualified", "version", version, "path", corePath))}
	}
	// The broker beside noctis is the source of the install and runs where
	// it is, elevated: it copies itself into the install directory.
	lay := a.ServiceLayout()
	switch serviceGOOS {
	case "windows":
		fmt.Fprintln(e.out, e.cat.T("service.installingWindows", "dir", lay.Libexec))
	default:
		fmt.Fprintln(e.out, e.cat.T("service.installing", "dir", lay.Libexec))
	}
	argv := []string{"install", "--version", app.Version, "--owner", owner, "--core", corePath, "--core-version", version}
	if force != nil && *force {
		argv = append(argv, "--force")
	}
	if err := runBroker(e, broker, argv); err != nil {
		return err
	}
	return printService(e, a)
}

func runServiceUninstall(e *env, fs *flag.FlagSet, args []string) error {
	// --force exists on Windows, where the broker otherwise refuses to remove
	// a service that cannot be shown to be idle (it does not answer).
	var force *bool
	if serviceGOOS == "windows" {
		force = fs.Bool("force", false, e.cat.T("cli.opt.serviceForce"))
	}
	if _, err := e.parse(fs, args, 0); err != nil {
		return err
	}
	if !app.ModeThreeSupported(serviceGOOS) {
		return codedError{code: exitUnsupported, err: errors.New(e.cat.T("service.unsupported", "os", serviceGOOS))}
	}
	a, err := e.openService()
	if err != nil {
		return err
	}
	// The installed broker removes itself: it is root's, so it is the one
	// whose recovery can be trusted, and it knows the layout it put down. On
	// Windows it is the one elevated, from where it was installed: a path
	// only administrators can write, where a copy in the user's temp folder
	// could be swapped before the prompt is approved. It moves its own
	// running file out of the directory it deletes (service.Uninstall).
	lay := a.ServiceLayout()
	broker := ""
	if r, _ := service.LoadReceipt(lay.Receipt); r != nil {
		if p := lay.BrokerIn(r.Dir); fileExists(p) {
			broker = p
		}
	}
	if broker == "" && serviceGOOS == "windows" {
		// No receipt to name the build: the emergency unblock copy is the
		// installed broker too.
		if p := lay.BrokerIn(lay.Libexec); fileExists(p) {
			broker = p
		}
	}
	if broker == "" {
		if broker, err = besideNoctis("noctis-broker"); err != nil {
			return err
		}
	}
	switch serviceGOOS {
	case "windows":
		fmt.Fprintln(e.out, e.cat.T("service.uninstallingWindows"))
	default:
		fmt.Fprintln(e.out, e.cat.T("service.uninstalling"))
	}
	argv := []string{"uninstall"}
	if serviceGOOS == "windows" {
		// The user whose file the UAC run's log must be (runBrokerElevated).
		owner, err := serviceOwner()
		if err != nil {
			return err
		}
		argv = append(argv, "--owner", owner)
	}
	if force != nil && *force {
		argv = append(argv, "--force")
	}
	return runBroker(e, broker, argv)
}

func runServiceStatus(e *env, fs *flag.FlagSet, args []string) error {
	if _, err := e.parse(fs, args, 0); err != nil {
		return err
	}
	a, err := e.openService()
	if err != nil {
		return err
	}
	return printService(e, a)
}

// printService says where the service stands; anything but running exits 1,
// so a script can test for a usable mode 3.
func printService(e *env, a *app.App) error {
	p := a.PrivilegedComponent()
	st := a.ServiceStatus()
	if e.json {
		if err := emit(e.out, st); err != nil {
			return err
		}
	} else {
		fmt.Fprintln(e.out, privilegedLine(e.cat, serviceGOOS, p))
	}
	if st.State != app.ServiceRunning {
		return codedError{code: exitError}
	}
	return nil
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
