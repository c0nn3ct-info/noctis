package app

import (
	"errors"
	"net"

	"noctis/internal/broker/tun"
	"noctis/internal/service"
)

// WindowsFacts is what mode 3 on Windows depends on, for doctor. The service
// states are ServiceQuery.Word's, or "unknown" when the SCM would not say.
type WindowsFacts struct {
	BFE     string `json:"bfe"`     // the Base Filtering Engine service, which holds the filter
	Service string `json:"service"` // the noctis-broker service
	// Filters is how many filters the Noctis sublayer holds; nil when they
	// could not be counted: FiltersDenied when listing them needs an
	// administrator, FiltersError for anything else.
	Filters       *int   `json:"filters,omitempty"`
	FiltersDenied bool   `json:"filtersDenied,omitempty"`
	FiltersError  string `json:"filtersError,omitempty"`
	Adapter       bool   `json:"adapter"` // a noctis0 adapter exists
	// IPv6Off is IPv6 switched off on the machine's interfaces; mode 3 then
	// blocks IPv6 instead of proxying it (tunSpec).
	IPv6Off bool `json:"ipv6Off,omitempty"`
}

// Every probe is a variable so the facts can be tested on any system. All of
// them only read: the SCM with query rights, the engine through a session
// that adds nothing.
var (
	winQueryService = service.QueryService
	winFilterCount  = tun.CountWFPFilters
	winIface        = func(name string) bool { _, err := net.InterfaceByName(name); return err == nil }
)

func windowsFacts() WindowsFacts {
	f := WindowsFacts{BFE: serviceWord("BFE"), Service: serviceWord(service.ServiceName)}
	switch n, err := winFilterCount(); {
	case err == nil:
		f.Filters = &n
	case errors.Is(err, tun.ErrWFPDenied):
		f.FiltersDenied = true
	default:
		f.FiltersError = err.Error()
	}
	f.Adapter = winIface(tun.CaptureIface)
	f.IPv6Off = ipv6Off()
	return f
}

// serviceWord is a service's standing, "unknown" when the SCM will not say.
func serviceWord(name string) string {
	q, err := winQueryService(name)
	if err != nil {
		return "unknown"
	}
	return q.Word()
}
