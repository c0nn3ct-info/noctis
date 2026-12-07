# 0007. The route probe judges a half by a route at least as wide as the capture's

Status: accepted (2026-11-18). Evidence: `host/docs/validation/2026-11-18-darwin-arm64-manual.md`
(`happ-before`, `happ-after`) and the routing table measured with Happ connected, below.

## Context

Readiness and the health tick ask `route -n get` for one address in each half of the
IPv4 space (8.8.8.8 and 208.67.222.222) and require both answers to name the capture's
utun (ADR 0001: the capture is sing-box's split routes, `1/8 … 64/2` and `128/1`, never
the default route). An answer is whatever route is most specific for that one address.

Measured on 2026-11-18, the Happ VPN (a Network Extension) installs, when it connects,
static routes past its own tunnel: `8.8.8.8 172.100.0.1 UGHS en0`, plus `10/8`,
`100.64/10` and `172.16/12` on the physical adapter. macOS also clones a host route for
an address in use (`route -n get 8.8.8.8` named a `WASCLONED` host route on en0 with no
VPN at all). Either kind answers for its one address, not for the half:

- Happ connected first: the 8.8.8.8 answer stayed on en0, readiness never saw both
  halves on the capture and mode 3 failed to start after 10 s (`happ-before`).
- Happ connected under a running capture: the health tick read
  `the two halves of the address space go through en0 and utun6` and blocked the
  session for good (`happ-after`), though the capture still held every address but
  Happ's exceptions.

## Decision

An answer whose route is narrower than the capture's narrowest piece (/8) is an
exception, not evidence about the half: the probe asks the next address of the same half
(three per half, the old one first). The prefix is read from the answer: `default` is 0,
a mask is its length, no mask is a host route (32). A half whose every address is
excepted is an error that says so, not a guess. The output of `route -n get` must carry a
`destination:` line, which macOS always prints.

## Consequences

A narrower route by someone else no longer reads as the capture gone. Traffic to such an
excepted address leaves for the physical adapter and meets the anchor's block, so it fails
closed; nothing new is let out. What the probe still catches is unchanged: the capture's
routes gone (a half answered by the physical default), another tunnel's wider routes taking
a half, and a teardown half done.
