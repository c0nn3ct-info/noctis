package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"noctis/internal/observe"
	"noctis/internal/subs"
)

// Which way a subscription request leaves the machine: the fetchRoute setting.
//
//	direct  the machine's own network, always
//	tunnel  the running connection, and a refusal when there is none
//	auto    directly; through the running connection when the panel does not
//	        answer that way
//
// Auto starts with the direct attempt because that is what works for most
// panels, connected or not. The second attempt is for the panel a provider
// blocks, which is the one time a subscription cannot be refreshed exactly when
// it is needed.

// directBudget is how long auto waits for a direct answer while there is a
// connection to try instead. A blocked address is often one that never answers
// at all, and the whole request's deadline would go on waiting for it. A var so
// the tests can lower it.
var directBudget = 12 * time.Second

// ErrNoFetchRoute: the setting wants the connection, and nothing is connected.
// Going direct instead would be the one thing the setting is there to prevent.
var ErrNoFetchRoute = errors.New("subscriptions are set to be fetched through the connection (fetchRoute is tunnel), and nothing is connected")

// fetchSubscription gets a subscription the way the settings say.
func (a *App) fetchSubscription(ctx context.Context, rawURL, hwid string) (*subs.Result, error) {
	st, err := a.Store.Read()
	if err != nil {
		return nil, err
	}
	h := subs.Headers{HWID: hwid}
	route := st.Preferences.FetchRoute
	if route == "direct" {
		return a.Subs.Fetch(ctx, rawURL, h)
	}
	socks, connected := a.sessionSOCKS()
	if route == "tunnel" {
		switch {
		case !connected:
			return nil, ErrNoFetchRoute
		case socks == "":
			return a.Subs.Fetch(ctx, rawURL, h)
		}
		return a.SubsVia(socks).Fetch(ctx, rawURL, h)
	}
	if socks == "" {
		return a.Subs.Fetch(ctx, rawURL, h)
	}
	bounded, cancel := context.WithTimeout(ctx, directBudget)
	defer cancel()
	res, err := a.Subs.Fetch(bounded, rawURL, h)
	if err == nil || ctx.Err() != nil || !unanswered(err) {
		return res, err
	}
	res, verr := a.SubsVia(socks).Fetch(ctx, rawURL, h)
	if verr != nil && unanswered(verr) {
		return nil, fmt.Errorf("%w; through the connection: %v", err, verr)
	}
	return res, verr
}

// unanswered reports a request that never got a reply. A refusal from the panel
// is a reply, and asking again from another address would not be the same
// question.
func unanswered(err error) bool {
	code := errorCode(err)
	return code == "network" || code == "timeout"
}

// sessionSOCKS is the SOCKS listener of the session running now, the newest if
// there are several. connected with no address is a session that captures the
// whole machine: it takes the request as it is. The browser's sessions are left
// out: they are the extension's, and end with the browser.
func (a *App) sessionSOCKS() (addr string, connected bool) {
	listing, err := a.Status()
	if err != nil {
		return "", false
	}
	for i := len(listing.Entries) - 1; i >= 0; i-- {
		e := listing.Entries[i]
		if !e.Alive || e.Record.Lifecycle != observe.Active || e.Record.Surface == observe.SurfaceBrowser {
			continue
		}
		if e.Record.Mode == 3 {
			return "", true
		}
		if socks := SessionEndpoints(e.Record.Endpoints).SOCKS; socks != "" {
			return socks, true
		}
	}
	return "", false
}
