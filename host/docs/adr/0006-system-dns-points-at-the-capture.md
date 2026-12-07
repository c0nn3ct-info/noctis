# 0006. While mode 3 holds the machine, the system's DNS points at the capture

Status: accepted (2026-11-04, final fix wave 2). Follows ADR 0005's last section. Evidence:
`host/docs/validation/2026-11-04-darwin-arm64-router-gw-dns-dhcp.md` (the failure, the
pass after this change) and the scenario records listed under "Measured".

## Context

ADR 0005 routes each system resolver's address into the capture as a host route, so a
query to it lands in the capture's DNS hijack. That works for a resolver that carries no
interface binding (DNS servers set by hand). A resolver that DHCP supplies is
interface-scoped in mDNSResponder (`if_index : 14 (en0)` in `scutil --dns`): its queries
are made on a socket bound to en0, which ignores the utun host routes, takes the path to
en0 and meets the filter. `dscacheutil` of a fresh name returned nothing in 60 s on a
network whose DNS comes from DHCP alone, while `dig @8.8.8.8`, which follows the route,
was answered by the hijack at once. Nothing leaked, but mode 3 was unusable there.

A pf pass for mDNSResponder, or for any direct DNS, is not an option: it is clear-text DNS
from a process the capture does not own, and it is the leak the filter exists to stop.

## Decision

While mode 3 holds the machine the system's DNS points at the capture. The root broker
writes a service entry of its own in the dynamic store, through `scutil` with a fixed stdin
script (the Runner seam, like every root operation):

    State:/Network/Service/NoctisTun/DNS
      ServerAddresses          = (172.19.0.2)
      SupplementalMatchDomains = ("")
      SupplementalMatchOrders  = 1

`172.19.0.2` is the far end of the capture's /30. It routes via the utun and the capture's
DNS hijack answers whatever reaches port 53 there; it is not a resolver the system had, so
ADR 0005's resolver routes do not touch it, and FilterResolvers drops it when a resume reads
the list with the override in force. The client chooses nothing: both scripts are
constants built from two constants (`DNSOverrideKey`, `DNSOverrideAddress`), and a journal
record that names anything else is refused before scutil runs.

### Why this entry (measured as root on this Mac, macOS 27.0.1)

Three mechanisms, each tried with the DNS servers set by hand and, for the last, with DHCP's
alone (the manual servers cleared with `networksetup -setdnsservers Wi-Fi Empty`):

- **Overriding the primary service's `State:/Network/Service/<id>/DNS`** changed nothing
  while the servers were set by hand: `scutil --dns` still listed the four manual servers
  and the lookup went where it did before. The Setup entry wins over the State one.
- **Writing `State:/Network/Global/DNS`** was accepted and changed nothing. It is the
  output of configd's IPMonitor, not its input; `scutil --dns` and the lookup were unmoved.
- **A service entry of the broker's own with a supplemental match-all resolver** became
  resolver #1 of the unscoped section of `scutil --dns` (`flags : Supplemental`,
  `nameserver[0] : 172.19.0.2`), with manual servers and with DHCP's. The system's own
  default resolver followed as #2 (order 200000, still `if_index : 14 (en0)` in the DHCP
  case). `dscacheutil -q host -a name <fresh name>` was answered by a test responder on
  172.19.0.2 (10.9.9.9) in 7 to 11 ms, and the responder logged the queries, in both cases.
  Real output is in `host/internal/broker/tun/testdata/scutil-dns-override-{manual,dhcp}-darwin.txt`.

The entry is not tied to a service. Which service is primary does not enter into it, so
a network switch leaves it where it is (below).

### Journal and restore

- **Journalled before it is written.** The record (`tun.json`) carries `DNS` (key and
  address) from the step before the first write, at phase filter-up, after the anchor
  passes the utun and before capture-up. A crash at any point after finds it.
- **The original is absence.** The key is the broker's alone and nothing else writes it, so
  there is no value to save and restoring is removing the key. Exactly, because nothing else
  was touched: the primary service's entries, the Setup entries and Global/DNS are not written
  by the broker at all. (`scutil --dns` was diffed before and after every scenario.)
- **Removed on every path that ends a capture:** stop, owner death, rollback of a start that
  fails after the write, grace expiry, recovery with the owner gone, recovery that finds a
  teardown under way (any phase), the orphan-sweep retry, a restore retried by the recover op
  or the owner's Stop, and recovery with no record or a corrupt one (the key is removed all the
  same). It goes after the capture is down and the default route has left the utun, and before
  the anchor is flushed, so no lookup runs against a dead capture with the filter open. The
  order holds on every path, the no-record recovery and the manual way out included: with the
  anchor gone and the key still there, 172.19.0.2 is off-link, routes via the default gateway
  on en0, and the system resolver would send its queries there in clear text. A removal that
  fails therefore keeps the anchor, in a state `noctis recover` retries (a recovery that
  found no record and could not remove the key fails with `restore_failed`, refuses a new
  start, and is run again from the start by the recover op).
- **The manual way out is one line** that keeps the same order, and `noctis doctor` prints
  it: `printf 'remove State:/Network/Service/NoctisTun/DNS\n' | sudo scutil; printf 'show
  State:/Network/Service/NoctisTun/DNS\n' | sudo scutil | grep -q 'No such key' && sudo pfctl -a
  com.apple/noctis -F all`. scutil exits 0 whether or not a removal took, so `&&` after the
  removal would gate nothing; the flush is gated on reading the key back and finding `No such
  key`, the same check the broker makes. The key lives in configd's volatile store, so a reboot
  also clears it.
- **Kept while blocked.** A capture lost while active, or a failed retry, leaves the entry in
  place: the system's DNS then points at a utun that is down, so lookups fail, they do not
  leak. A retry's resume writes it again (idempotent); a stop removes it. A shutdown of the
  broker leaves it for the next broker, like the anchor.
- **A restore that fails keeps the filter**, exactly like any teardown step: the record keeps
  `DNS`, the phase is blocked and `restore_failed` is reported, and the recover op or the
  owner's Stop retries.
- **scutil's exit status is not believed.** It exits 0 whether or not the store took a change
  (removing a missing key prints `No such key` and exits 0, measured). The apply reads
  `scutil --dns` back, waiting up to three seconds for configd to publish, and wants the
  override as resolver #1. The restore is verified by the key, not by the address: it reads
  `show State:/Network/Service/NoctisTun/DNS` back and wants `No such key` (real output of
  both answers is in `testdata`, captured as root). The address would be the wrong test: a
  network can list 172.19.0.2 as a resolver of its own (an AWS VPC's resolver sits at base+2
  of a 172.19.0.0/16), and then no restore would ever verify.
- **A write that fails is reported and the capture goes on** with the system's DNS as it was.
  On a manual-DNS network that costs nothing; on a DHCP-only one lookups by name then fail
  under mode 3, closed, not open. The owner is told: the state carries a one-line `warning`
  (sanitised, optional on the wire in both directions), which `noctis status`, the TUI's
  status line and the plain manager's check show.

### A network switch mid-capture

The entry is not a service's. A new primary service (Wi-Fi to Ethernet, a new SSID) brings its
own default resolver, which sorts behind the supplemental match-all one, so unscoped lookups
keep going to the capture; nothing needs to be done and nothing is.

The position comes from configd's ordering (`dns-configuration.c`), not from
`SupplementalMatchOrders = 1`: a supplemental resolver's base order is
`DEFAULT_SEARCH_ORDER/2 + (DEFAULT_SEARCH_ORDER/1000)*i`, pushed back by `(DEFAULT_SEARCH_ORDER/1000)`
per service when the entry is outside the service order. With `DEFAULT_SEARCH_ORDER` 200000
that is 100000 + 200·(i + n_services), and the measured 102200 fits about eleven services. The
primary service's default resolver gets 200000 unless its service sets an explicit
`SearchOrder`. The real displacement risk is therefore a service that carries a DNS
`SearchOrder` below about 102200 (some VPN clients and configuration profiles set one): its
resolver would sort ahead of ours. The result is blocked lookups, not leaked ones: that
resolver is either interface-scoped (en0, blocked by the filter) or unscoped and not routed into
the capture, and the anchor passes only the capture's utun, so lookups fail until a retry.

Measured only in part: this
Mac has one network, so the check was that an additional service entry carrying a default
resolver of its own did not displace the override (it was not listed at all, being outside the
service order, which says nothing about a real second network). The resolver host routes of
ADR 0005 still follow the old list until the next retry, which the override makes harmless for
unscoped lookups. What a switch does to the utun's route and to the pin is ADR 0005's open item.

## Not provably redundant

The resolver host routes (ADR 0005) and the gateway pin stay. The system still lists the old
resolvers as #2, and mDNSResponder still sends scoped queries to the interface-bound one (those
stay blocked by the filter, and are unanswered in `router-gw-dns-dhcp`). The pin carries the
gateway's own direct dial when the gateway is also a resolver, which has nothing to do with the
system resolver. None is removed here.

## Consequences

- A crash leaves the system's DNS pointed at a dead utun, closed, until a broker's recovery (its
  grace, the owner's return) or `noctis recover` removes it, or `noctis doctor`'s manual
  command, or a reboot (the key is in configd's volatile store). The anchor is in the same
  state then, so the network is blocked anyway.
- DNS that would have used a LAN-only resolver (split DNS for local names) goes through the
  capture's hijack like everything else under mode 3.
- mDNSResponder is signalled (a flush) after the write and after the removal, as it is for every
  start and teardown; ADR 0005's note on its stall after a DNS configuration change applies.

## Measured through the product

`router-gw-dns-dhcp` (the manual servers cleared, DHCP's `8.8.8.8, 10.50.0.1` the system's):
PASS. The first resolver of `scutil --dns` was 172.19.0.2 while protected, a system lookup by
name (curl through the system resolver, a fresh name) answered through the proxy in 0.1 s,
0 packets to port 53 or 853 left directly, a scoped query bound to en0 was unanswered, and
`scutil --dns` was identical to the one before the run. The same scenario failed three times
before this change. `dns`, `dns-router`, `router-gw-dns`, `router-gw-dns-bypass`,
`kill-capture` (the entry stays while blocked), `kill-broker` (stays with no broker),
`owner-death`, `recover` (stays with every process dead and through the grace, removed at
its end) and `baseline` PASS; each ends by diffing `scutil --dns` against the start and
checking that the broker's key is gone, and the harness's own restore removes the key too.
