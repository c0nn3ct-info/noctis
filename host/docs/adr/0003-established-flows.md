# 0003. Established flows: kill every state at filter-up

Status: accepted (2026-11-03). Design §3 "Established flows". Evidence:
validation record 2026-11-03, Q4.

## Context

With pf enabled by someone else, states created by their `pass ... keep state`
rules bypass our anchor: a packet that matches a state skips rule evaluation.

## Decision

Measured: with a foreign `pass out all keep state` main ruleset, a connection
opened before our anchor was loaded kept working after the anchor was loaded (the
server answered the rest of the request), while a new root connection was refused.
So the bypass is real. `pfctl -k 0.0.0.0/0` and `pfctl -k ::/0` removed those
states (79 and 26 on the test run) and the same scenario then got no answer.

Policy: kill states at `filter-up`, once the anchor is read back and before the
capture core starts. At that point no legitimate state of ours exists (the gateway
and the capture core are not running), so killing every state loses nothing the
broker owns. This is what `KillStates("foreign")` does, and the existing
`-k 0.0.0.0/0 -k ::/0` is confirmed. The brief's narrower form (only states off
lo0/utun and not from the gateway gid) is not needed at that moment and pf cannot
select a state by gid anyway. When pf was disabled beforehand it holds no states
when the anchor loads; by the time the kill runs pf is enabled and flows that
started in that short window (loopback, link-local) have state, and the kill
drops those too.

**Loopback.** pf gives a tcp pass `flags S/SA keep state`. A connection already
open on 127.0.0.1 has no state after the kill (or never had one), a mid-stream
packet does not match the SYN-only flag, and it would fall to the block rules and
be reset. Measured (Q5): with the stateful rule, and with no lo0 rule, a second
byte on an established loopback connection did not arrive after the load and the
kill; with `pass out quick on lo0 all no state` it did. `RenderAnchor` now renders
the lo0 rule with `no state`. The utun rule was first left stateful on the
reasoning that no flow can predate the interface the kernel names for this
capture; the first root run (Task 13) showed that wrong for another reason,
and it is stateless too: sing-box's system stack ends the application's
connection on the tun's own subnet, so its SYN-ACK leaves on the utun with no
state behind it, does not match `flags S/SA`, and fell through to the block rules
(every connection hung in SYN_RCVD).

## Consequences

Other software's non-loopback connections are reset once, at mode start; they
reconnect into the filter and fail closed or go through the tunnel. Loopback
connections survive. `pfctl -i <iface> -k ...` could narrow the kill later; the
spike did not need it.
