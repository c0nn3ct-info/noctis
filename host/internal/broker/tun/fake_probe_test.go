package tun

import (
	"sync"
	"time"
)

// fakeProbe answers the route and interface questions from fields a test sets;
// a Starter flips them once the child is running, the way the real utun appears
// only after the core starts.
type fakeProbe struct {
	mu     sync.Mutex
	ifaces []string
	ifErr  error
	via    string
	viaErr error
	// foreign names interfaces that do not carry the capture's address.
	foreign map[string]bool
	// askedV6 is the wantV6 of each IsCapture call.
	askedV6 []bool
	viaHits int
	// delay holds DefaultVia back, so the wait goroutine can reap a dead child
	// before the route is read.
	delay time.Duration
}

func (p *fakeProbe) set(f func(*fakeProbe)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f(p)
}

func (p *fakeProbe) Interfaces() ([]string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.ifaces...), p.ifErr
}

func (p *fakeProbe) Exists(iface string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, n := range p.ifaces {
		if n == iface {
			return true
		}
	}
	return false
}

func (p *fakeProbe) IsCapture(iface string, wantV6 bool) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.askedV6 = append(p.askedV6, wantV6)
	return !p.foreign[iface]
}

func (p *fakeProbe) DefaultVia() (string, error) {
	p.mu.Lock()
	d := p.delay
	p.mu.Unlock()
	time.Sleep(d)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.viaHits++
	return p.via, p.viaErr
}
