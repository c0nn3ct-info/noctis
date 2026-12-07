package app

// ipv6Off reports whether the machine has IPv6 switched off on its ordinary
// interfaces, which the capture's own interface is one of. A capture asked to
// proxy IPv6 there fails to start: the core cannot give its interface the v6
// address (measured on Windows with DisabledComponents 0xFF: "set ipv6
// address: Element not found"). A seam: only Windows answers, from the registry.
var ipv6Off = func() bool { return false }
