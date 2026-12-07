package tun

import (
	"bufio"
	"io"
	"regexp"
	"time"
)

// watchRestart is how long the watcher waits before it starts nft monitor
// again, after a failed start or an exit. A var so tests can shorten it.
var watchRestart = time.Second

// ourDeletion matches a line of nft monitor that deletes an object of our table.
var ourDeletion = regexp.MustCompile(`^delete \S+ inet noctis(\s|$)`)

// NFTWatchStart starts `nft monitor` and returns its stdout and a stop function that ends the process.
type NFTWatchStart func() (io.ReadCloser, func() error, error)

// isOurDeletion is whether one line of nft monitor output deletes an object of table inet noctis.
func isOurDeletion(line string) bool { return ourDeletion.MatchString(line) }

// NewNFTWatcher turns nft monitor output into FilterChanges reports. A report
// only says that something of ours was deleted: our own Load prints the same
// line, so the receiver must check before it acts. The channel is closed once
// the watcher has fully stopped, nft monitor reaped, so a receiver can wait for
// the close to know the process is gone.
func NewNFTWatcher(start NFTWatchStart) func(stop <-chan struct{}) <-chan struct{} {
	restart := watchRestart // read now: the goroutine must not see a test's later change
	return func(stop <-chan struct{}) <-chan struct{} {
		ch := make(chan struct{}, 1) // this goroutine is the only sender and closes it last
		go func() {
			defer close(ch)
			for {
				select {
				case <-stop:
					return
				default:
				}
				if rd, end, err := start(); err == nil {
					watchOnce(rd, end, stop, ch)
				}
				select {
				case <-stop:
					return
				case <-time.After(restart):
				}
			}
		}()
		return ch
	}
}

// watchOnce reads one nft monitor run to its end. A stop closes the reader so
// the scan returns, and a run that ends by itself is reaped the same way.
func watchOnce(rd io.ReadCloser, end func() error, stop <-chan struct{}, ch chan<- struct{}) {
	done, finished := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(finished)
		select {
		case <-stop:
		case <-done:
		}
		_ = end()
		_ = rd.Close()
	}()
	sc := bufio.NewScanner(rd)
	for sc.Scan() {
		if isOurDeletion(sc.Text()) {
			select {
			case ch <- struct{}{}:
			default:
			}
		}
	}
	close(done)
	<-finished
}
