package tun

import (
	"bytes"
	"context"
	"fmt"
	"path"
	"strings"
)

// ResolvedEnv is what the resolved backend reads and runs; a struct of seams so tests run anywhere.
type ResolvedEnv struct {
	Resolvectl Runner // nil: resolvectl is not installed
	Systemctl  Runner // nil: no systemd
	Readlink   func(string) (string, error)
	ReadFile   func(string) ([]byte, error)
}

const resolvConf = "/etc/resolv.conf"

// resolvedActive asks systemd whether resolved runs. `is-active` exits 3 and prints
// "inactive" when it does not, so only the printed state is believed.
func resolvedActive(env ResolvedEnv) bool {
	if env.Systemctl == nil {
		return false
	}
	out, _, _ := env.Systemctl(context.Background(), "", "is-active", "systemd-resolved")
	return strings.TrimSpace(out) == "active"
}

// resolvConfIsResolveds says whether /etc/resolv.conf hands the machine's lookups to
// resolved: a link to one of its two files, or a file whose only nameserver is its stub.
func resolvConfIsResolveds(env ResolvedEnv) bool {
	if env.Readlink != nil {
		if t, err := env.Readlink(resolvConf); err == nil {
			// Ubuntu and Fedora ship a relative link (../run/systemd/resolve/...).
			if !path.IsAbs(t) {
				t = path.Join(path.Dir(resolvConf), t)
			}
			t = path.Clean(t)
			return t == "/run/systemd/resolve/stub-resolv.conf" || t == "/run/systemd/resolve/resolv.conf"
		}
	}
	if env.ReadFile == nil {
		return false
	}
	data, err := env.ReadFile(resolvConf)
	if err != nil {
		return false
	}
	var servers []string
	for _, l := range bytes.Split(data, []byte("\n")) {
		if f := strings.Fields(string(l)); len(f) >= 2 && f[0] == "nameserver" {
			servers = append(servers, f[1])
		}
	}
	return len(servers) == 1 && servers[0] == "127.0.0.53"
}

// DetectDNS is WantDNS on linux: the resolved override when systemd-resolved runs the machine's DNS, else ErrNoDNSOverride.
func DetectDNS(env ResolvedEnv) (DNSOverride, error) {
	if env.Resolvectl == nil || !resolvedActive(env) || !resolvConfIsResolveds(env) {
		return DNSOverride{}, ErrNoDNSOverride
	}
	return DNSOverride{Backend: DNSBackendResolved, Link: CaptureIface, Address: DNSOverrideAddress}, nil
}

// ResolvedOverrider points systemd-resolved's capture link at the capture, and puts it back.
//
// The link's own DNS server, the match-all routing domain and the default-route flag
// together make resolved send every query through the capture; the fail-closed table
// would otherwise drop its link-bound queries (measured, spike L3).
func ResolvedOverrider(env ResolvedEnv) (DNSApplyFunc, DNSRestoreFunc) {
	ctx := context.Background()
	run := func(args ...string) error {
		if env.Resolvectl == nil {
			return fmt.Errorf("resolvectl %s: not installed", strings.Join(args, " "))
		}
		_, errOut, err := env.Resolvectl(ctx, "", args...)
		if err != nil {
			return fmt.Errorf("resolvectl %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(errOut))
		}
		return nil
	}
	apply := func(o DNSOverride) error {
		if err := checkOverride(o); err != nil {
			return err
		}
		for _, args := range [][]string{
			{"dns", o.Link, o.Address},
			{"domain", o.Link, "~."},
			{"default-route", o.Link, "yes"},
		} {
			if err := run(args...); err != nil {
				return err
			}
		}
		return nil
	}
	restore := func(o DNSOverride) error {
		if err := checkOverride(o); err != nil {
			return err
		}
		if env.Resolvectl == nil {
			return run("revert", o.Link)
		}
		_, errOut, err := env.Resolvectl(ctx, "", "revert", o.Link)
		if err != nil && strings.Contains(errOut, "No such device") {
			// The link went with the capture, and its settings with it.
			return nil
		}
		if err != nil {
			return fmt.Errorf("resolvectl revert %s: %w: %s", o.Link, err, strings.TrimSpace(errOut))
		}
		return nil
	}
	return apply, restore
}

// ResolvedFlusher empties resolved's cache; nothing to do when it does not run.
func ResolvedFlusher(env ResolvedEnv) func() error {
	return func() error {
		if env.Resolvectl == nil || !resolvedActive(env) {
			return nil
		}
		if _, errOut, err := env.Resolvectl(context.Background(), "", "flush-caches"); err != nil {
			return fmt.Errorf("resolvectl flush-caches: %w: %s", err, strings.TrimSpace(errOut))
		}
		return nil
	}
}
