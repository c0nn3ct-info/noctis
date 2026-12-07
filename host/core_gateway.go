package main

import (
	"fmt"

	"noctis/internal/compile"
	"noctis/internal/privileged"
)

// Mode 3 from the browser core's side (design §2, "noctis-host helper").
// While the broker holds the machine, its filter lets nothing leave on the
// physical adapter except the capture core's own sockets, and an unbound
// socket follows the default route into the capture, where it would loop
// through the session's tunnel. So the browser core does what the session's
// core does: every way it has out -- proxy servers, "direct", the resolvers
// that dial for themselves -- goes through the broker's SOCKS gateway on
// loopback, which leaves the machine direct from inside the filter.
//
// Each core's InjectGatewayDetour mirrors the session compiler's sing-box
// rendering (internal/compile/singbox.go, dial and directOutbound): the
// gateway is one outbound tagged compile.GatewayTag, a proxy names it as the
// hop it dials through, and "direct" becomes the gateway under its own tag so
// every rule that names it still resolves.

// checkGateway refuses a gateway no core could dial: one the broker would not
// have handed out. The same rule the broker applies to the credentials, so a
// value that passes is plain alphanumerics and cannot escape a config.
func checkGateway(gw compile.Gateway) error {
	if err := (privileged.Upstream{Port: gw.Port, User: gw.User, Pass: gw.Pass}).Validate(); err != nil {
		return fmt.Errorf("gateway: %w", err)
	}
	return nil
}
