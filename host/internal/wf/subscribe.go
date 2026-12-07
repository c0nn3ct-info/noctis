//go:build windows

package wf

// Added in noctis: change notifications for one provider's filters
// (FwpmFilterSubscribeChanges0), so a guard learns at once that another
// program deleted them instead of on its next periodic look.

import (
	"errors"
	"fmt"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// fwpmFilterSubscription0 is FWPM_FILTER_SUBSCRIPTION0.
type fwpmFilterSubscription0 struct {
	EnumTemplate *fwpmFilterEnumTemplate0
	Flags        uint32
	SessionKey   windows.GUID
}

// The FWPM_SUBSCRIPTION_FLAG_* bits of fwpmtypes.h.
const (
	subscriptionFlagNotifyOnAdd    = 0x1
	subscriptionFlagNotifyOnDelete = 0x2
)

// windows.NewCallback slots are never freed and limited in number, so every
// subscription shares one callback; the context argument the engine passes
// back is an id into changeFuncs, never a Go pointer the engine would hold.
var (
	changeCallbackOnce sync.Once
	changeCallback     uintptr
	changeMu           sync.Mutex
	changeNext         uintptr
	changeFuncs        = map[uintptr]func(){}
)

// onFilterChange is the FWPM_FILTER_CHANGE_CALLBACK0. It runs on a thread of
// the engine's RPC client; the change itself (add or delete, which filter) is
// not read: a subscriber only learns that something of its provider changed.
func onFilterChange(context, change uintptr) uintptr {
	changeMu.Lock()
	f := changeFuncs[context]
	changeMu.Unlock()
	if f != nil {
		f()
	}
	return 0
}

// SubscribeRuleChanges calls notify each time a rule of provider is added to
// or deleted from one of layers (every layer the session knows when none is
// given; one subscription per layer, as RulesFor enumerates, since the
// template's layerKey names one layer). notify runs on a thread of the engine
// and must not block: the engine waits for it. The returned function ends the
// subscriptions; it returns only once no notify is running, so the caller may
// tear down what notify uses right after. The subscriptions live as long as
// the session: close the session only after unsubscribing.
func (s *Session) SubscribeRuleChanges(provider ProviderID, notify func(), layers ...LayerID) (unsubscribe func() error, err error) {
	if provider.IsZero() {
		return nil, errors.New("provider GUID cannot be zero")
	}
	if notify == nil {
		return nil, errors.New("notify cannot be nil")
	}
	if len(layers) == 0 {
		for l := range s.layerTypes {
			layers = append(layers, l)
		}
	}
	changeCallbackOnce.Do(func() { changeCallback = windows.NewCallback(onFilterChange) })
	changeMu.Lock()
	changeNext++
	id := changeNext
	changeFuncs[id] = notify
	changeMu.Unlock()

	var handles []windows.Handle
	unsubscribe = func() error {
		var errs []error
		for _, h := range handles {
			// The call waits for a callback in progress to return.
			if err := fwpmFilterUnsubscribeChanges0(s.handle, h); err != nil {
				errs = append(errs, err)
			}
		}
		handles = nil
		changeMu.Lock()
		delete(changeFuncs, id)
		changeMu.Unlock()
		return errors.Join(errs...)
	}
	for _, layer := range layers {
		h, err := s.subscribeLayer(provider, layer, id)
		if err != nil {
			_ = unsubscribe()
			return nil, fmt.Errorf("subscribing to %s's rules in %s: %w", provider, layer, err)
		}
		handles = append(handles, h)
	}
	return unsubscribe, nil
}

func (s *Session) subscribeLayer(provider ProviderID, layer LayerID, id uintptr) (windows.Handle, error) {
	var a arena
	defer a.Dispose()

	key := (*ProviderID)(a.Alloc(unsafe.Sizeof(provider)))
	*key = provider
	tpl := (*fwpmFilterEnumTemplate0)(a.Alloc(unsafe.Sizeof(fwpmFilterEnumTemplate0{})))
	*tpl = fwpmFilterEnumTemplate0{
		ProviderKey: key,
		LayerKey:    windows.GUID(layer),
		EnumType:    filterEnumTypeOverlapping,
		Flags:       filterEnumFlagsIncludeBootTime | filterEnumFlagsIncludeDisabled,
		ActionMask:  0xFFFFFFFF,
	}
	sub := (*fwpmFilterSubscription0)(a.Alloc(unsafe.Sizeof(fwpmFilterSubscription0{})))
	*sub = fwpmFilterSubscription0{
		EnumTemplate: tpl,
		Flags:        subscriptionFlagNotifyOnAdd | subscriptionFlagNotifyOnDelete,
	}
	var h windows.Handle
	if err := fwpmFilterSubscribeChanges0(s.handle, sub, changeCallback, id, &h); err != nil {
		return 0, err
	}
	return h, nil
}
