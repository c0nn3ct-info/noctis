# 0001. Capture split: unprivileged session, root broker, independent filter

Status: accepted (2026-11-03). Design §2.

## Context

Mode 3 needs a TUN device and a pf filter, both root. Running the whole proxy
config as root is the common model among comparable clients, and it puts the
catalog, the rules and every outbound inside a root process.

## Decision

- The session (user) runs the proxy core. It has no `tun` inbound; every outbound
  dials through the gateway.
- The broker (root) owns the capture core, the pf anchor and the journal, and
  generates the capture config itself from a typed spec.
- The capture core runs as uid 0 with a dedicated gateway gid. The filter matches
  that gid, so it does not depend on the capture core staying alive or correct.

## Consequences

The filter is up before capture and outlives a capture-core crash, so traffic
fails closed. The split costs one extra hop through the gateway socks inbound. The
spike (validation record 2026-11-03) confirmed that the gid match, the anchor and
token handling that this split depends on work on this Mac (ADR 0002).
