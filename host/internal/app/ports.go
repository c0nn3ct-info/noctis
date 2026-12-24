package app

import (
	"math/rand/v2"
	"net"
	"strconv"
	"time"

	"noctis/internal/compile"
	"noctis/internal/domain"
	"noctis/internal/store"
)

// Where a session listens. An address that has been given to a program has to
// work tomorrow, so a port that nobody chose is picked once and kept in the
// store. It is not one of the well-known proxy ports: programs that look for a
// proxy on the machine try those first.

// keptLow and keptHigh bound the ports picked to be kept. Above them begins the
// range Linux hands out to outgoing connections (32768), where any request of
// any program could be sitting on the port at the moment it is wanted; Windows
// and macOS start theirs higher still.
const (
	keptLow  = 20000
	keptHigh = 32767
)

// portNews is what looking for a port to listen on came to, beside the port.
type portNews struct {
	// picked are the ports chosen now, to be kept once the session is up.
	picked store.Ports
	// busy is a kept port another program holds.
	busy int
}

// steadyPort picks a port to keep. A seam, so a test can plant one.
var steadyPort = func() (int, error) {
	for range 20 {
		if p := keptLow + rand.IntN(keptHigh-keptLow+1); portFree(p) {
			return p, nil
		}
	}
	return freePort()
}

// portWait is how long a kept port that is taken is waited for: the session
// before this one may have let go of it a moment ago. A var for the tests.
var portWait = 100 * time.Millisecond

// portFree reports whether the loopback port can be listened on.
func portFree(p int) bool {
	l, err := listenTCP("tcp", net.JoinHostPort(compile.DefaultListen, strconv.Itoa(p)))
	if err != nil {
		return false
	}
	_ = l.Close()
	return true
}

// endpointsFor decides the listeners. A port asked for is used as given; one
// nobody asked for is the kept one, or picked to be kept. The compiled config
// names a real port either way, so readiness can check it.
func endpointsFor(coreID domain.Core, in UpInput, ports, kept store.Ports) ([]compile.Endpoint, portNews, error) {
	var news portNews
	port := func(asked, set, kept int, keep *int) (int, error) {
		switch {
		case asked != 0:
			return asked, nil
		case set != 0:
			return set, nil
		case in.AnyPort:
			return freePort()
		case kept == 0:
			p, err := steadyPort()
			*keep = p
			return p, err
		}
		for range 3 {
			if portFree(kept) {
				return kept, nil
			}
			time.Sleep(portWait)
		}
		news.busy = kept
		return steadyPort()
	}
	socks, err := port(in.Port, ports.SOCKS, kept.SOCKS, &news.picked.SOCKS)
	if err != nil {
		return nil, news, err
	}
	if coreID != domain.CoreXray {
		return []compile.Endpoint{{Tag: "mixed-in", Kind: compile.EndpointMixed, Listen: compile.DefaultListen, Port: socks}}, news, nil
	}
	http, err := port(in.HTTPPort, ports.HTTP, kept.HTTP, &news.picked.HTTP)
	if err != nil {
		return nil, news, err
	}
	return []compile.Endpoint{
		{Tag: "socks-in", Kind: compile.EndpointSOCKS, Listen: compile.DefaultListen, Port: socks},
		{Tag: "http-in", Kind: compile.EndpointHTTP, Listen: compile.DefaultListen, Port: http},
	}, news, nil
}

// keepPorts remembers the ports a session came up on, where none is kept yet. A
// store that cannot be written costs the next session its address, not this one
// its connection.
func (a *App) keepPorts(p store.Ports) {
	if p == (store.Ports{}) {
		return
	}
	_, _ = a.Store.Update(0, func(st *store.State) error {
		if st.KeptPorts.SOCKS == 0 {
			st.KeptPorts.SOCKS = p.SOCKS
		}
		if st.KeptPorts.HTTP == 0 {
			st.KeptPorts.HTTP = p.HTTP
		}
		return nil
	})
}
