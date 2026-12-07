# Spike: mode 3 on linux/amd64 (L1–L8)

Result: **answers recorded**; three findings change the design (§ Findings). Phase 0 of
`docs/superpowers/plans/2026-12-05-linux-mode3.md`.

| Field | Value |
|---|---|
| Date | 2026-12-05 |
| Machine | Omarchy (Arch), kernel 6.18.60, x86_64; eth0 172.16.0.2/30, default via 172.16.0.1 (also the SSH peer); static `/etc/resolv.conf` (1.1.1.1, 8.8.8.8); systemd-resolved masked; Docker installed |
| Tools | nftables 1.1.7, sing-box 1.13.13 (`cores.env` pin), iproute2 |
| Scripts | `host/scripts/spike-linux/` — `nft-table.sh` (spec §6.1 by hand), `capture.json` (darwin fixture `capture-proxy-respect-rules.json` + `interface_name: noctis0`, no `route_address`, spike-only `route_exclude_address: 172.16.0.0/30`), `session.json` (socks 127.0.0.1:18080 → the capture's gateway 127.0.0.1:18081), `startcap.sh`, `cleanup.sh` |
| Safety net | every run under `systemd-run --on-active=…` running `cleanup.sh`; spike-only nft rule `ip daddr 172.16.0.1 tcp sport 22 accept` except in L8 |

## L1 — gateway identity and a capture core without root

Capture core started as `setpriv --reuid=noctis-gw --regid=noctis-gw --init-groups
--inh-caps=+net_admin,+net_raw --ambient-caps=+net_admin,+net_raw sing-box run …`.

- PASS: `noctis0` up, auto_route and strict_route installed (rules 9000–9010, table 2022), gateway
  socks listening — no root needed beyond the two capabilities.
- PASS: a user fetch by name went tun → session → gateway → direct (HTTP 200, fake address
  `fc00::6`); the gateway's own dials leave eth0 under `meta skgid <noctis-gw>`.
- PASS: root without the group, `curl --interface eth0` (SO_BINDTODEVICE, bypassing the routes):
  refused by the table (exit 7). Root without binding: captured into the tun, not leaked.
- PASS: the gateway's group dialling an IP literal out of eth0: HTTP 403 from the origin (reachable).

## L2 — routes sing-box 1.13.13 installs, resolvers on the connected subnet

```
9000: from all to 172.19.0.0/30 lookup 2022
9001: from all lookup 2022 suppress_prefixlength 0
9002: not from all dport 53 lookup main suppress_prefixlength 0
9002: from all iif noctis0 goto 9010
9003: not from all iif lo lookup 2022
9003: from 0.0.0.0 iif lo lookup 2022
9003: from 172.19.0.0/30 iif lo lookup 2022
9010: from all nop
```

`ip -j route get fibmatch` 8.8.8.8 → `0.0.0.0/1 dev noctis0 table 2022`; 208.67.222.222 →
`192.0.0.0/2 dev noctis0 table 2022`.

- Non-DNS traffic to the connected subnet / LAN takes `main` (rule 9002) and leaves eth0, where
  the table refuses it unless LAN bypass passes it. LAN is never handed to the capture.
- PASS: DNS to every resolver is routed into the capture (rule 9002 excludes port 53 from `main`):
  glibc via `/etc/resolv.conf`, `dig @8.8.8.8`, root `dig`, and (L8 run, no exclusion)
  `dig @172.16.0.1` on the connected subnet — all answered with fake addresses.
- Consequence: no `route_address` for resolvers (ADR 0005 is a macOS concern), no `PinGateway`,
  and no DNS override is needed for a static `resolv.conf`.

## L3 — systemd-resolved

resolved started, `/etc/resolv.conf` → stub, eth0 given a link DNS server (8.8.8.8, default route).

- Before anything on `noctis0`: `resolvectl query example.org` → `resolve call failed: Received
  invalid reply` (resolved's link-scoped query meets the table). Fail-closed, unusable.
- After `resolvectl dns noctis0 172.19.0.2`, `domain noctis0 '~.'`, `default-route noctis0 yes`:
  `example.net` resolved via link noctis0 (fake addresses); `getent` too.
- A name in eth0's search domain (`host.lan.test`) was answered by the capture (fake address) — no leak.
- Consequence: the resolved backend is required; resolvconf and file backends are not (L2).

## L4 — auto_redirect (informational)

With `auto_redirect: true` next to our table: Docker containers got network (name lookup and fetch
through the capture), but the host's own lookups through resolved's stub timed out (sing-box's
`inet sing-box` output chain DNATs port 53 to 172.19.0.2). nfqueue pre-match unavailable on this
kernel. After the capture core was killed with SIGKILL its `inet sing-box` table **stayed loaded**.
Decision unchanged: off in v1; Docker support is a follow-up with this as the starting point.

## L5 — Docker

Container traffic is routed into `noctis0` (rule 9003, `iif docker0`), masqueraded to 172.19.0.1 by
Docker's own NAT, and sing-box's system stack drops it: no entry in the capture log, the fetch
times out. Nothing left eth0. **Containers have no network in mode 3 without auto_redirect**
(fail-closed). Documented limitation for v1.

*Corrected 2026-12-05 (scenarios record, "Host firewalls and containers"):* with a working DNS inside the
container (`--dns 1.1.1.1`; the machine hands containers 172.17.0.1, a resolved stub that is masked here),
containers reach the internet through the capture on both stacks. What fails was the container's name lookup.

## L6 — DHCP renewal

Not measured: the machine has static addressing (no DHCP client). Moved to the Ubuntu/Fedora round.

## L8 — inbound connections (new; not in the spec)

Self-reverting unit: phase A loads the spec table without the SSH exception and starts the capture
without any route exclusion; phase B adds `ct direction reply accept` after the loopback rule.

- Phase A: a new SSH connection from the gateway failed (`machine unreachable`): replies of sshd
  (root, not the gateway group) to the connected-subnet peer leave eth0 via `main` and are rejected.
  On macOS pf's state passes them; nftables has no such bypass.
- Phase B: new SSH connection works.
- Consequence: the table gets `ct direction reply accept` (output). It passes only packets of
  connections the remote side opened; no new outgoing connection matches it. Inbound from beyond the
  connected subnet still fails: replies follow table 2022 into the tun (needs auto_redirect's input
  mark — follow-up).

## Teardown after a killed capture core

SIGKILL of the capture core: `noctis0` gone, table 2022 empty, **the five `lookup 2022` rules stay**.
Traffic then falls through to `main`/eth0 and the table refuses it (fail-closed: `curl` exit 6). The
broker's teardown and recovery must delete every rule pointing at table 2022 (both families) and
check none remain.

## Fixtures

`host/internal/broker/tun/testdata/nft-{respect-rules,bypass,empty-iface}.nft` (rendered with gid 961,
with the `ct direction reply` rule) and `nft-readback-*.json` (`nft -j list table inet noctis` after
loading each one in a scratch network namespace).
