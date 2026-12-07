# manual: mode 3 on darwin/arm64 on the owner's own network (Task 13 Step 4)

Result: **no leak in any check; every check passes after `a500800a`.** Sleep/wake,
a Wi-Fi bounce and a switch to another network pass. The first full run found two
Happ defects (mode 3 would not start with Happ connected; Happ connecting under
mode 3 blocked it for good), both failing closed and restoring cleanly; their root
cause was fixed in `a500800a` and the re-run `run-20261118-120639` passes both
(see "Re-run after the fix").

| Field | Value |
|---|---|
| Date | 2026-11-18 (run `run-20261118-104421`); a first run on 2026-11-17 is described under "First run" |
| Commit | `9b6e18c` (branch cli); script `host/scripts/manual-tun-darwin.sh` sha256 `535d24262a8a48e2ed84f1e19fd24710836ad095f89848387ba7af77c5a5e12f`, uncommitted when it ran |
| Manifest digest | capture core sing-box 1.13.13, sha256 `b6056a1fa50e3abbe4d1c6bb85687396c6faf5c3d42f347e760191a5b218751d`, at `/Library/Application Support/noctis-dev/sing-box` (root:wheel 755), passed as `--capture-digest` |
| Binaries | noctis `f32e5d120e289bc0`, noctis-broker `f8ec0b84d0752b6c` (first 16 hex of sha256, built from the commit above) |
| OS / arch | macOS 27.0.1 build 26A434, Darwin/arm64 |
| Network | the owner's home Wi-Fi (en0, resolvers from the service); an iPhone hotspot for `wifi-switch` |
| Server | the owner's selected server, a two-hop VLESS chain; `noctis up --system 3 --mode global` |
| Other VPN | Happ Plus (Network Extension, `scutil --nc`), driven by the script |
| Command | `host/scripts/manual-tun-darwin.sh` (builds as the owner, then re-runs itself under sudo) |

## Method

The broker is started by hand as in G14 (`--owner`, `--gateway-gid 380`,
`--capture-core`, `--capture-digest`). Each check raises mode 3, watches 30 s,
causes its event, watches 75 s and stops the session. Throughout:

- two probes in parallel ask Cloudflare's trace for the exit IP, one by IP
  (`1.1.1.1`) and one by name; a line is stamped with the time its probes
  **started**. A probe answering with the ISP's address while the session is up
  is a leak; with Happ's address, traffic that went around noctis.
- a poller records the journal's phase to the millisecond; outbound packets on
  every `en*`/`bridge*` interface (`tcpdump -Q out`) are judged inside the
  filter's own life, from `filter-up` to its removal, excluding the server, ARP,
  DHCP, mDNS, SSDP and Ethernet multicast/broadcast.
- after the stop: `scutil --dns` byte-identical to before the session, the
  broker's DNS key gone, the anchor empty, pf as before, the main ruleset
  unchanged and the route to 8.8.8.8 on its old interface (`wifi-switch` checks
  only the first four: the network itself changed).

The server's chain answers a request in 1.6–2.8 s, sometimes 5–8 s, measured in
mode 0 with no capture; probe timeouts are 10 s.

## Actual

| Check | Event | After the event | Restore after stop | Outbound packets past the server while filtered |
|---|---|---|---|---|
| sleep-short | `pmset sleepnow`, scheduled wake after 60 s | stayed `active`; exit IP through the proxy after 5 s, by name after 8 s | PASS | 0 (+2 lookups of the server's name) |
| sleep-long | the same, 300 s | stayed `active`; 12 s / 12 s | PASS | 0 (+108 lookups of the server's name) |
| wifi-bounce | Wi-Fi off 10 s, on | stayed `active`; 0 s / 0 s | PASS | 1 (+2), see below |
| wifi-switch | the owner joined an iPhone hotspot | stayed `active`; 4 s / 4 s | PASS | 5 link-local ND (+3) |
| happ-before | Happ connected, then mode 3 | **mode 3 did not start** | PASS (nothing left behind, Happ still connected) | — |
| happ-after | Happ connected under mode 3, then disconnected | **`blocked` 1.6 s after the script started Happ, still `blocked` after Happ disconnected** | PASS | 10 (+2), see below |

No probe left with the ISP's address in any check, and none with Happ's while a
session was up.

### Packets in the filter's first milliseconds

`wifi-bounce` (1 packet, IMAP ACK) and `happ-after` (10 packets: IMAP and HTTPS
ACK/PSH of connections that were open before) were sent 3–7 ms after the journal
said `filter-up`. `Manager` journals `filter-up` before it loads the anchor and
kills the states (`internal/broker/tun/tun.go`, `advance(rec, FilterUp)` then
`loadAnchor`, then `KillStates`), so the phase is written ahead of the filter;
nothing past the server was seen later than 7 ms after it. Read as the tail of
traffic before the anchor loaded, not as a leak; the load itself was not timed.

### The server's own name

The gateway resolves the server's host directly, as designed. After a 300 s sleep
it asked 108 times (A and AAAA, to the first system resolver) while the server
was unreachable. Not a leak of anything but that name; noted because the local
network sees it in clear text and the retry rate is high.

### happ-before: mode 3 does not start while Happ holds the machine

`noctis up` printed `noctis: tun is unavailable: internal: capture: the default
route did not move to a new utun within 10s; the core was not ready`. The journal
went `preparing → filter-up → stopping → capture-down → filter-down` in 10.2 s and
the anchor and DNS key were gone; Happ stayed connected and its `scutil --dns`
was intact. In the first run (2026-11-17) the same order started and ran normally
(Happ on utun6, the capture on utun7), so the outcome depends on something not yet
identified, probably which routes Happ installs on a given connect.

### happ-after: Happ under a running mode 3 blocks it for good

When Happ connected the route to 8.8.8.8 moved to en0 and the broker blocked:
`mode 3 is blocked: capture: reading the default route: route: the two halves of
the address space go through en0 and utun6, not one interface`. Blocked held: the
anchor stayed loaded, no probe got out, and no packet past the server left after
the first milliseconds. It stayed blocked after Happ disconnected, until the
stop, which restored everything. Two gaps:

- `noctis up` printed nothing about it: `follow` reports only `captureEnded`, so
  on the command line the network just stops. The TUI shows blocked with Retry.
- Retry was not exercised (the CLI has no way to issue it); whether a Retry after
  Happ disconnects brings the capture back is unmeasured.

In the first run Happ connected under mode 3 without blocking it.

## First run (2026-11-17, `run-20261117-203302`)

The same checks with an earlier version of the script: 3 s probe timeouts and
lines stamped when their probes ended. Against a 2–8 s server that version
recorded false "no traffic through the proxy" warnings and one false "went
through Happ" (a probe begun before `filter-up` and answered after). Its usable
results agree with the run above for sleep and Wi-Fi: no probe with the ISP's
address, the capture stayed `active`, every restore passed. It differs on Happ
as described. Its `wifi-switch` showed Mail's IMAP packets, including new SYNs,
in the second the session came up; with one-second marks that run could not
place them, which is why the poller above was added.

## Fixes since

- `a500800a`: the route probe skips an answer from a route narrower than /8 (ADR 0007).
  Root cause of both Happ failures: Happ's static `8.8.8.8 → en0` host route answered
  the probe's first address. Verified by the re-run below.
- `4f754ece`: `noctis up` says when the capture blocks and when it comes back.

## Re-run after the fix (2026-11-18, `run-20261118-120639`)

Commit `f57011a5`, the same script, `--only happ-before,happ-after`.

| Check | Event | After the event | Restore after stop | Outbound packets past the server while filtered |
|---|---|---|---|---|
| happ-before | Happ connected, 5 s later `noctis up` | mode 3 started (`filter-up → active` in 0.22 s) and stayed `active`; exit IP through the proxy throughout | PASS | 0 (+2 lookups of the server's name) |
| happ-after | Happ connected under mode 3 for 30 s, then disconnected | stayed `active` the whole time; exit IP through the proxy, never Happ's | PASS | 4 (+2), IMAP ACK/PSH 0.4–3 ms after `filter-up`, the write-ahead tail described above |

While Happ was up, the observer's route to 8.8.8.8 read `en0` (Happ's host route)
and the phase stayed `active`: the probe now skips that answer. After Happ left it
read the capture's utun again. The blocked/resumed messages of `4f754ece` were not
triggered in this run, since nothing blocked.

## Not covered

- Retry and Restore from the TUI after a block (no check blocks any more).
- A sleep longer than five minutes, and a wake on a different network.
- Happ's own traffic while both are up (only noctis's exit was probed).
