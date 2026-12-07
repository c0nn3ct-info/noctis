package tun

import (
	"time"
)

// wfpAliveEvery is how often the WFP watcher checks that its engine session
// still holds the subscription: a restart of the filter engine (BFE) ends the
// session without a word, and the watcher subscribes again. A var so tests can
// shorten it.
var wfpAliveEvery = 30 * time.Second

// WFP reports each filter on its own, and a program that removes a provider's
// filters deletes them one at a time, a few milliseconds apart (measured: 19
// filters in 50-230 ms). A report sent on the first deletion makes the guard
// reload while the deleter is still at work; it deletes the filters just put
// back, and the read-back fails with a spurious "could not be loaded again".
// So a report waits until the changes pause for wfpQuiet, and never longer
// than wfpQuietMax after the first one, which bounds the gap under a
// program that never stops. Vars so tests can shorten them.
var (
	wfpQuiet    = 50 * time.Millisecond
	wfpQuietMax = 400 * time.Millisecond
)

// WFPSubscribe opens a subscription to the changes of the Noctis provider's
// filters. notify is called on a thread of the engine for every filter added or
// deleted and must not block. alive reports whether the subscription's session
// still works; end ends the subscription and its session, returning once no
// notify runs any more.
type WFPSubscribe func(notify func()) (alive func() error, end func(), err error)

// NewWFPWatcher turns WFP change notifications into FilterChanges reports, as
// NewNFTWatcher does for nft monitor. A report only says that a filter of ours
// was added or deleted: our own Load and Flush cause them too, so the receiver
// checks the live set against the wanted one before it acts (a set that
// verifies is a no-op). A burst of changes, such as one Load of dozens of
// filters, is one report (see wfpQuiet). The channel is closed once the
// watcher has stopped and the subscription has ended.
func NewWFPWatcher(subscribe WFPSubscribe) func(stop <-chan struct{}) <-chan struct{} {
	// Read now, as NewNFTWatcher does: the goroutines must not see a test's later change.
	restart, aliveEvery, quiet, quietMax := watchRestart, wfpAliveEvery, wfpQuiet, wfpQuietMax
	return func(stop <-chan struct{}) <-chan struct{} {
		ch := make(chan struct{}, 1)
		// raw is never closed, so the engine's callback can send on it even
		// after the stop, and the send never blocks the engine.
		raw := make(chan struct{}, 1)
		poke := func() {
			select {
			case raw <- struct{}{}:
			default:
			}
		}
		subscribed := make(chan struct{})
		go func() {
			defer close(subscribed)
			again := false
			for {
				select {
				case <-stop:
					return
				default:
				}
				if alive, end, err := subscribe(poke); err == nil {
					if again {
						// Changes made while nobody listened are not reported:
						// one report makes the receiver look.
						poke()
					}
					watchWFP(alive, end, stop, aliveEvery)
				}
				again = true
				select {
				case <-stop:
					return
				case <-time.After(restart):
				}
			}
		}()
		go func() {
			defer func() {
				<-subscribed
				close(ch)
			}()
			debounce(raw, ch, stop, quiet, quietMax)
		}()
		return ch
	}
}

// debounce forwards raw pokes to ch once they pause for quiet, or quietMax
// after the first poke of a burst, until stop.
func debounce(raw <-chan struct{}, ch chan<- struct{}, stop <-chan struct{}, quiet, quietMax time.Duration) {
	var pause, limit *time.Timer
	var pauseC, limitC <-chan time.Time
	end := func() {
		pause.Stop()
		limit.Stop()
		pauseC, limitC = nil, nil
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	defer func() {
		if pause != nil {
			pause.Stop()
			limit.Stop()
		}
	}()
	for {
		select {
		case <-stop:
			return
		case <-raw:
			if pauseC == nil {
				pause, limit = time.NewTimer(quiet), time.NewTimer(quietMax)
				pauseC, limitC = pause.C, limit.C
			} else {
				pause.Reset(quiet)
			}
		case <-pauseC:
			end()
		case <-limitC:
			end()
		}
	}
}

// watchWFP holds one subscription until stop or until its session dies.
func watchWFP(alive func() error, end func(), stop <-chan struct{}, every time.Duration) {
	defer end()
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			if alive() != nil {
				return
			}
		}
	}
}
