package app

import (
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"sort"
	"strings"

	"noctis/internal/privileged"
)

// LinuxFacts is what mode 3 on linux depends on, for doctor.
type LinuxFacts struct {
	NFT          string   `json:"nft"`                    // path of nft, "" when missing
	Systemd      bool     `json:"systemd"`                // systemctl on PATH
	ForeignRules []string `json:"foreignRules,omitempty"` // routing tables other programs' policy rules point at
	Docker       bool     `json:"docker,omitempty"`       // a docker0 interface exists
	Networkd     string   `json:"networkd,omitempty"`     // "" not running, "kept" drop-in present, "missing" running without it
}

// Every probe is a variable so the facts can be tested on any system.
var (
	linuxStat           = os.Stat
	linuxLookPath       = exec.LookPath
	linuxIPRules        = func() ([]byte, error) { return exec.Command("ip", "-j", "rule", "show").Output() }
	linuxNetworkdActive = func() bool {
		out, err := exec.Command("systemctl", "is-active", "systemd-networkd").Output()
		return err == nil && strings.TrimSpace(string(out)) == "active"
	}
	linuxIface = func(name string) bool { _, err := net.InterfaceByName(name); return err == nil }
)

func linuxFacts() LinuxFacts {
	var f LinuxFacts
	for _, p := range []string{"/usr/sbin/nft", "/usr/bin/nft", "/sbin/nft"} {
		if fi, err := linuxStat(p); err == nil && fi.Mode().IsRegular() {
			f.NFT = p
			break
		}
	}
	_, err := linuxLookPath("systemctl")
	f.Systemd = err == nil
	f.ForeignRules = foreignRuleTables()
	f.Docker = linuxIface("docker0")
	if linuxNetworkdActive() {
		f.Networkd = "missing"
		if _, err := linuxStat(privileged.NetworkdDropIn); err == nil {
			f.Networkd = "kept"
		}
	}
	return f
}

// foreignRuleTables names the routing tables that policy rules of other
// programs point at: the system's own tables and the capture's are not foreign.
func foreignRuleTables() []string {
	raw, err := linuxIPRules()
	if err != nil {
		return nil
	}
	var rules []struct {
		Table string `json:"table"`
	}
	if json.Unmarshal(raw, &rules) != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, r := range rules {
		switch r.Table {
		case "", "local", "main", "default", "2022":
			continue
		}
		if !seen[r.Table] {
			seen[r.Table] = true
			out = append(out, r.Table)
		}
	}
	sort.Strings(out)
	return out
}
