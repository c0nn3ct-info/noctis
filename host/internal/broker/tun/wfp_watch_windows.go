package tun

import (
	"fmt"

	"noctis/internal/wf"
)

// wfpSubscribeFor subscribes, on a session of its own, to the changes of
// provider's filters in the layers the filter uses. The session is not the
// filter's (wfAPI): that one is closed and opened again after any error, which
// would end the subscription with it.
func wfpSubscribeFor(provider wfpGUID, name string) WFPSubscribe {
	return func(notify func()) (func() error, func(), error) {
		s, err := wf.New(&wf.Options{Name: name, Description: "noctis mode 3 filter watch"})
		if err != nil {
			return nil, nil, fmt.Errorf("opening the filter engine: %w", err)
		}
		unsubscribe, err := s.SubscribeRuleChanges(wf.ProviderID(provider), notify, wfpLayers...)
		if err != nil {
			_ = s.Close()
			return nil, nil, err
		}
		// A cheap call through the session: it fails once the engine that
		// holds the subscription went away.
		alive := func() error {
			_, err := s.RulesFor(wf.ProviderID(provider), wfpLayers[0])
			return err
		}
		end := func() {
			_ = unsubscribe()
			_ = s.Close()
		}
		return alive, end, nil
	}
}
