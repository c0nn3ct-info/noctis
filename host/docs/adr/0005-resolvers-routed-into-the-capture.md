# 0005. The system's resolvers are routed into the capture

Status: accepted (2026-11-03, Task 13 fix round). Review finding C1. Evidence:
`host/docs/validation/2026-11-04-darwin-arm64-dns-router.md`, `...-lan.md`,
`...-router-gw-dns.md`, `...-n2-first-lookup-stall.md`.

## Context

A resolver on the machine's connected subnet (the usual home network: DHCP names
the router as the resolver) is reached over a route more specific than the
capture's split routes, so its queries never enter the utun. They leave on the
physical interface, are not the gateway's group, and the filter blocks them. Every
name lookup then fails while mode 3 appears protected. It fails closed, so nothing
leaks, but mode 3 is unusable.

## Decision

At capture configuration the broker reads the resolver addresses itself, as root:
`scutil --dns` through its Runner seam, fixed argv, IP literals only (a name or an
address with a zone is ignored). It drops what a capture cannot route (loopback,
multicast, link-local, the capture's own /30 and /126, IPv6 while IPv6 is blocked,
more than eight) and passes the rest to `CaptureConfig` as a separate argument,
validated again strictly there; `CaptureConfig` still refuses every client-chosen
address. Each resolver becomes a host route (/32 or /128) in the tun inbound's
`route_address`, so it outranks the connected subnet and its query lands in
sing-box's DNS hijack: A and AAAA get a fake address, the rest goes to the upstream.
The client never names a resolver; the broker re-reads the list at every start,
retry and resume.

`route_address` replaces auto_route's default, so the address space is named again,
and the form matters. With `0.0.0.0/1` and `128.0.0.0/1` sing-box 1.13.13's
default-interface monitor takes the utun for the machine's default interface, and
every direct dial of the gateway fails with "network is unreachable", a remote proxy
server included (measured by running the config by hand; the bench's proxy sits on a
connected subnet and hid it, the LAN scenario's bypass check showed it). The config
therefore names what sing-box installs for itself: 1.0.0.0/8, 2.0.0.0/7, 4.0.0.0/6,
8.0.0.0/5, 16.0.0.0/4, 32.0.0.0/3, 64.0.0.0/2, 128.0.0.0/1 and the v6 equivalents.

## Measured

With the Mac's DNS servers pointed at a resolver on the bench's connected subnet
(`networksetup -setdnsservers`, restored afterwards), the route to it went through a
utun, a query to it was answered by the capture (a fake address, not the origin's),
a fetch by name went through the proxy, and no packet reached the resolver directly.
A router's own address, which has an interface host route, was replaced by sing-box
and came back with the ARP entry after the core ended.

## Consequences

- A resolver that changes after the capture started (a network switch) is picked up
  only at the next retry or restart. The health tick could re-read the list and, on a
  change, move the capture to blocked so the owner's Retry rebuilds it; that was not
  built.
- Scoped queries (mDNSResponder also asks resolvers bound to a service's interface)
  ignore the utun route and stay blocked; the unscoped path is what apps use. Under
  `lan=bypass` they stay blocked too, by an explicit rule (see the round 3 amendment):
  bypass passes every RFC1918 destination for every process, which alone would have let
  a scoped query, or a lookup for a resolver the capture does not route, reach a LAN
  resolver in clear.
- A HUP of mDNSResponder clears stale fake addresses at every start, retry, resume and
  teardown. The 15 to 20 second stall of the first lookups seen in fix round 1 is not
  the HUP and not the start: measured in round 2, the capture's DNS hijack answers at
  once while the system resolver's first lookup takes about 20 s (four resolvers at
  five seconds each). The measurements are in
  `host/docs/validation/2026-11-04-darwin-arm64-n2-first-lookup-stall.md`, and they
  support a narrow trigger only: a DNS configuration change (networksetup
  -setdnsservers) and then a HUP of mDNSResponder, both before a start that does not
  itself flush. A change alone, a HUP alone, two HUPs and starts that flush with no
  change gave 0.0 to 0.1 s, and the scenarios that change DNS and then start (the
  start's own HUP follows) did not stall. A slower first lookup (4.1 s, once) has no
  cause on record. It is mDNSResponder's state and ours to document, not to fix.

## Amendment (Task 13 fix round 2): the router is both the gateway and the resolver

On a home network the resolver is the default gateway. Routing its address into the
capture as a resolver host route replaced the interface route that the next-hop lookup
of the gateway's interface-bound sockets needs, and every direct dial of the capture's
gateway failed (a SOCKS dial to 1.1.1.1 answered 000 while protected). Measured on the
real network with the real router. Relying on the interface-bound dial alone (the first
option) did not work. What did, measured by hand and then through the product: a route
for that one address scoped to the physical interface (`route add -net GW/32 -interface
IF -ifscope IF -cloning`). Bound sockets look scoped routes up first and find it;
unscoped lookups, which are the system resolver's, still find the capture's host route.
The broker adds it after a capture starts, only when the default gateway is one of the
resolvers it routes, and deletes it when the capture goes. A pin that fails is reported
and the capture goes on. The `router-gw-dns` scenario runs it on the real network.
A bench VM could not be the router: its bridge is not en0, macOS keeps a scoped on-link
default for en0 that wins the lookup for anything beyond the VM, and route(8) cannot
delete it, so changing the default route to the VM broke the lookup and stranded the
machine (the default route was restored by hand).

## Amendment (Task 13 fix round 3): bypass does not let DNS out in clear

The C1 ruling accepted a resolver the capture does not route as "blocked, not
leaked", and the consequences above say scoped queries "stay blocked". That held for
`lan=respect-rules` only. Under `lan=bypass` the
anchor passes every RFC1918 and link-local destination for every process, so a scoped
query (bound to its interface, ignoring the utun route) and, after a network switch
mid-capture, an ordinary lookup for the new network's resolver went straight out
en0 in clear. Since the gateway pin below, that included the router when it is the
gateway. (Found by review; derived from the rules, not measured as a leak.)

Under bypass the anchor now carries `block return out quick proto {tcp,udp} to any port
{53,853}` (four brace-free rules), after the loopback, utun and gateway-gid passes and
the link-local and mDNS passes, and before the LAN passes. The gateway's own lookups
are unaffected (its gid passes are earlier and quick), mDNS (5353) is another port and
stays, and the hijacked path is unaffected (it is on the utun, passed first).
`VerifyLoaded` requires all four in the read-back under bypass, behind the gateway's
passes and in front of the LAN passes. Respect-rules renders no such rule: it has no LAN
pass for one to precede, and its final blocks already stop the same traffic. The cost
is that a resolver that is reachable only on the LAN (split DNS for local names) stops
working under bypass; DNS to a LAN name goes through the capture's hijack like any other.
"Blocked, not leaked" now holds for both LAN policies.

## Amendment (Task 13 fix round 3): the scoped route is journalled and checked

The scoped route of the round 2 amendment (the pin) changed in three ways.

- **It is journalled.** The route (address, interface, and whether this broker added
  it) is part of the tun.json record, written as soon as the route exists. Every
  teardown path removes what the record names: stop, owner death, rollback, grace
  expiry, recovery with the owner gone or a teardown under way, the orphan-sweep
  retry, a crash before capture-up (the record is at filter-up with the route in it)
  and a resume, which removes the old route, another network's or a crashed broker's,
  before it adds the new one. A shutdown leaves it in the record for the next broker.
  A route that will not go is reported with the command that removes it and does not
  keep the machine blocked: it shortens the path to one address, which on another
  network may make that address unreachable, and nothing more.
- **route(8)'s exit status is not believed.** Measured: an add of an existing route
  prints "File exists", a delete of a missing one "not in table", an add the routing
  socket refuses prints the reason, and the exit status is 0 each time (Apple's
  route.c ends add, delete and change with `exit(0)`). Every add and delete is read
  back with `route -n get -ifscope IF ADDR`: the route is there when the lookup's
  destination is the address itself. The first version's test modelled a non-zero
  exit that does not happen.
- **A route it did not add is not touched.** One found before the add, or reported as
  "File exists", is neither journalled nor ever deleted (macOS's IPMonitor installs a
  scoped route of this shape on some networks, which this Mac does not show).

## Residual (Task 13 fix round 3): readiness cannot tell a stock sing-box utun

The broker takes a new utun for its capture when it carries 172.19.0.1/30, MTU 9000
and, with IPv6, fdfe:dcba:9876::1/126. Those are the values of a stock sing-box tun
inbound (its documented example addresses and its default MTU), and macOS has no
signal for who owns a utun short of a NetworkExtension. So a stock sing-box tun inbound
that comes up inside the readiness window matches the signature. It fails closed: the
anchor is rendered for the wrong utun and passes only that one, so nothing leaves
directly. It does not end up blocked, though. The health check asks whether the utun
exists and whether the default route goes through it, and both hold for the foreign
one, so the session keeps showing Active while nothing works (the capture's own
traffic is stopped by the anchor, and the owner sees failing connections, not a
Blocked state). The owner's remedy is Retry, which rebuilds the capture, or restore.
Final fix wave (review m5): no cheap signal tells the two apart. The core logs at warn
level and names no interface, lsof cannot name a utun, and sing-box's clash API is not
enabled (switching on a local control socket for this alone adds a surface the design
does not otherwise have). So the text is corrected and no code is added. The dns
record states it.

## Final fix wave: what a lookup of the pin can see, and a resolver bound to en0

- **The gateway's ARP entry looks like the pin.** A scoped `route -n get` of the gateway
  answers with its neighbour entry (flags LLINFO, WASCLONED) with the same destination
  and interface a route has, so the pre-add check accepts only an answer flagged STATIC
  and neither of those (real captures in `internal/broker/tun/testdata/route-get-scoped-*`).
- **After traffic, the same lookup cannot see the pin.** The neighbour entry is cloned
  from the pin, and the lookup then answers with the clone. The first real session with
  the flag check left the route behind, because the removal looked first. The removal
  now deletes without a look and repeats until route says "not in table"; `-net GW/32`
  does not match the neighbour entry, so the delete cannot take it.
- **A resolver supplied by DHCP is bound to en0 and is not served.** This network gives
  `8.8.8.8, 10.50.0.1` by DHCP, and with no manual DNS servers set `scutil --dns` shows
  the resolver with `if_index : 14 (en0)`. mDNSResponder's queries to it are made on a
  socket bound to en0, so they ignore the utun route the capture installs, take the
  pinned path to en0, and pf drops them: `dscacheutil` of a fresh name returned nothing in
  60 s while `dig @8.8.8.8` and `dig @10.50.0.1`, which follow the route, were answered
  by the hijack at once (record `router-gw-dns-dhcp`, three runs, same result). It fails
  closed, but name resolution through the system resolver does not work under mode 3 on a
  network whose DNS comes from DHCP alone (manual servers, as on this Mac normally, carry
  no interface binding and work). Settled by ADR 0006: while mode 3 holds the machine the
  system's DNS points at the capture, through a service entry of the broker's own, so the
  unscoped lookup no longer meets the bound resolver.

## Amendment (2026-12-23): the system's own route to the gateway is put back

"Measured" above says the router's own interface host route, replaced by sing-box, "came
back with the ARP entry after the core ended". Only the ARP entry came back. macOS keeps
`GW/32 link#N UCS IF` for the default gateway; sing-box's add of the same /32 finds it,
deletes it and adds its own, and nothing brings the first one back when the core ends:
configd adds it when the interface is configured. On most networks the subnet's route
covers for it. Where the gateway is outside the subnet (an address with a /32 mask) that
route is the only way to it, and the machine was left with no network after every session
until it joined the network again (measured in a macOS 27.3.1 guest).

The broker reads the route before a capture that is about to replace it, keeps it in the
tun.json record (`GatewayRoute`), and adds it again on every path that ends the capture,
after the core's own route is gone and before the filter opens. It does nothing when the
default gateway is another one by then, since the system made its own routes for that
network, or when the route is there already. A route that will not go back is reported with
the command that adds it and holds nothing. The lookup is `route -n get -net GW/32`, which,
unlike a lookup of the host, does not match the neighbour entry. A resolver's static route
of the `-host` kind is a different key and is not replaced; one added as a /32 network
(another VPN's, say) still would be, and is not put back.
