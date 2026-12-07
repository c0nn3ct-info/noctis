# 0002. The gateway is identified to pf by group

Status: accepted (2026-11-03). Design §3, §3.1. Evidence:
`host/docs/validation/2026-11-03-darwin-arm64-pf-spike.md` (Q1–Q3).

## Context

Every legitimate physical egress leaves from the capture core. The filter needs a
rule that passes exactly that process and nothing else running as root. The
fallback, if pf could not do this, was a separate gateway process under a
dedicated uid matched with `user`.

## Decision

Match the capture core by group: `pass out quick proto tcp group <gid>` and the
same for udp, gid 380 (`noctis-gw`). Measured on macOS 27.0.1 (26A434, arm64):

- Q1: a uid-0 process with egid 380 passes the rule; a plain root process does
  not. The probe set the egid and the supplementary group list together, so it
  shows that a process with both set matches, not which of the two pf reads
  (the xnu source reads the egid). The broker starts the capture core with both.
- Q2: the rules in `com.apple/noctis` are evaluated through the stock
  `anchor "com.apple/*"` and their `quick` is not pre-empted. The system
  `/etc/pf.conf` is not edited.
- Q3: `pfctl -X <our token>` leaves pf enabled while another `-E` token is held.
- Q6: with pf enabled by a plain `pfctl -e` (no token), then our `-E` and
  `-X <our token>`, pf stays Enabled: pfctl reported "1 more pf enable
  reference(s) remaining, pf still enabled", so `-e` holds a reference. Releasing
  our token therefore cannot switch off a firewall the user enabled either way.
  Not measured: a pf enabled by some other process through the ioctl directly.

pf matches `group` only for tcp and udp. With the anchor loaded, icmp from the
gateway gid was blocked, so the gateway must not depend on icmp. The renderer
writes the tcp and udp rules separately for that reason. `block return` is used:
an app fails at once and no packet leaves.

pf prints the loaded rules as `pass out quick proto tcp all group = 380 flags S/SA keep state`
and `block return out quick inet all`. `VerifyLoaded` checks structure, not text,
and this form satisfies it.

The `user` fallback is not needed. `RenderAnchor` needed one change that the
spike found: the loopback rule is `no state` (ADR 0003).

## Consequences

The group must exist before the broker starts (the installer creates it with
PrimaryGroupID 380; the spike created it and left it). The capture core is
started with that egid. The `Release` path needs no guard for a pf enabled by
plain `-e`.
