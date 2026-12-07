package testcore

import (
	"fmt"
	"os"
	"strings"
)

// FakeNetworksetup is the entry point for a fake `networksetup` the CLI tests
// point NOCTIS_NETWORKSETUP at, so a real `noctis up --system 2` mutates a
// file, not the machine. State lives in the JSON file named by
// NOCTIS_NETWORKSETUP_STATE: a map of service -> "server:port:onoff" for the
// web proxy, enough for the round-trip the tests check.
func FakeNetworksetup(args []string) int {
	statePath := os.Getenv("NOCTIS_NETWORKSETUP_STATE")
	state := loadNS(statePath)
	switch args[0] {
	case "-listnetworkserviceorder":
		fmt.Print(state.order())
		return 0
	case "-listallnetworkservices":
		fmt.Println("An asterisk (*) denotes that a network service is disabled.")
		for _, name := range state.names {
			fmt.Println(name)
		}
		return 0
	}
	name := args[1]
	svc, ok := state.svc[name]
	if !ok {
		fmt.Println("** Error: Unable to find item in network database.")
		return 0
	}
	switch args[0] {
	case "-getwebproxy", "-getsecurewebproxy", "-getsocksfirewallproxy":
		p := svc.web
		fmt.Printf("Enabled: %s\nServer: %s\nPort: %d\nAuthenticated Proxy Enabled: 0\n", yn(p.on), p.server, p.port)
	case "-getautoproxyurl":
		fmt.Printf("URL: %s\nEnabled: No\n", "(null)")
	case "-getproxyautodiscovery":
		fmt.Println("Auto Proxy Discovery: Off")
	case "-getproxybypassdomains":
		if len(svc.bypass) == 0 {
			fmt.Println("There aren't any bypass domains set on this network service.")
		} else {
			fmt.Println(strings.Join(svc.bypass, "\n"))
		}
	case "-setwebproxy":
		svc.web.server, svc.web.port, svc.web.on = args[2], atoiNS(args[3]), true
	case "-setwebproxystate":
		svc.web.on = args[2] == "on"
	case "-setsecurewebproxy", "-setsecurewebproxystate", "-setsocksfirewallproxy", "-setsocksfirewallproxystate", "-setautoproxyurl", "-setautoproxystate", "-setproxyautodiscovery":
		// The tests key on the web proxy; the rest are accepted and ignored.
	case "-setproxybypassdomains":
		if args[2] == "Empty" {
			svc.bypass = nil
		} else {
			svc.bypass = append([]string(nil), args[2:]...)
		}
	default:
		fmt.Fprintf(os.Stderr, "fake networksetup: unknown %q\n", args[0])
		return 1
	}
	state.svc[name] = svc
	saveNS(statePath, state)
	return 0
}

type nsProxy struct {
	server string
	port   int
	on     bool
}
type nsService struct {
	web    nsProxy
	bypass []string
}
type nsState struct {
	names []string
	svc   map[string]nsService
}

func (s *nsState) order() string {
	var b strings.Builder
	for i, name := range s.names {
		fmt.Fprintf(&b, "(%d) %s\n(Hardware Port: %s, Device: en%d)\n\n", i+1, name, name, i)
	}
	return b.String()
}

// loadNS reads the state file, seeding two services when it is absent.
func loadNS(path string) *nsState {
	s := &nsState{svc: map[string]nsService{}}
	data, err := os.ReadFile(path)
	if err != nil {
		s.names = []string{"Wi-Fi", "USB LAN"}
		for _, n := range s.names {
			s.svc[n] = nsService{}
		}
		return s
	}
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 2)
		name := parts[0]
		s.names = append(s.names, name)
		svc := nsService{}
		if len(parts) == 2 {
			f := strings.Split(parts[1], "|")
			svc.web.server = f[0]
			svc.web.port = atoiNS(f[1])
			svc.web.on = f[2] == "1"
		}
		s.svc[name] = svc
	}
	return s
}

func saveNS(path string, s *nsState) {
	if path == "" {
		return
	}
	var b strings.Builder
	for _, name := range s.names {
		svc := s.svc[name]
		on := "0"
		if svc.web.on {
			on = "1"
		}
		fmt.Fprintf(&b, "%s\t%s|%d|%s\n", name, svc.web.server, svc.web.port, on)
	}
	_ = os.WriteFile(path, []byte(b.String()), 0o600)
}

func yn(b bool) string {
	if b {
		return "Yes"
	}
	return "No"
}
func atoiNS(s string) int {
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0
		}
		n = n*10 + int(r-'0')
	}
	return n
}
