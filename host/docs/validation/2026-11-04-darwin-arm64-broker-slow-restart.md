# broker-slow-restart: mode 3 on darwin/arm64 against gate G14

Result: **PASS**. Scenario `broker-slow-restart`, one of the design §6 scenarios; checks below are the evidence.

| Field | Value |
|---|---|
| Date | 2026-11-04 |
| Commit | `1f0076d` (branch cli); script `host/scripts/validate-tun-darwin.sh` sha256 `4c9a3efca3cefa377106778a69c66af9d7b44ead34d091fa1fabfe06012af83c`, scenarios file `host/scripts/validate-tun-darwin-scenarios.sh` sha256 `ad21a545be6755ff027cb5c55c1a209d8b635905693e7a6ecf51772b110b198a`, tracked files had uncommitted changes when it ran |
| Manifest digest | capture core sing-box 1.13.13, sha256 `b6056a1fa50e3abbe4d1c6bb85687396c6faf5c3d42f347e760191a5b218751d`, installed at `/Library/Application Support/noctis-dev/sing-box` (root:wheel 755) and passed as `--capture-digest` |
| Binaries | noctis `dc2dfc8660530ff2`, noctis-broker `51d9b03cd9520577` (first 16 hex of sha256, built from the commit above) |
| OS / arch | macOS 27.0.1 build 26A434, Darwin/arm64 |
| Bench | Vagrant bento/ubuntu-22.04 arm64 under VMware Fusion; sing-box 1.13.13 shadowsocks on :8388, HTTP origin on :8080 at synthetic 203.0.113.10 / 2001:db8::10 / 10.99.99.10, DNS responder at 1.1.1.1 (all VM loopback aliases) |
| Command | `sudo -n host/scripts/validate-tun-darwin.sh --scenario broker-slow-restart` |
| Exit code | 0 (the scenario's own; the script exits with it) |
| Safety net | 300 s (deviation from the 120 s default of design §6: this scenario's own waits are longer, and it stays under the 9-minute cap on an invocation) |
| pf after | Disabled, anchor empty |

## Baseline

mode 3 active under tundrive. The origin answers through the tunnel.

## Fault

kill -9 of the broker, which then stays down for 35 s before it is restarted (N2 of the final re-review: the owner's reconnect waits 25 s between transport-failed tries, so a slow restart could fall out of the 60 s grace and be restored instead of resumed).

## Actual

- PASS: bench VM serves its origin directly at 192.168.47.131:8080
- PASS: mode 3 session ready
- PASS: protection is active (pf Enabled, anchor blocks)
- PASS: the origin answers through the tunnel
- PASS: PF held through the 35 s with no broker
- PASS: the owner reconnected and the capture resumed (origin answers), within the 60 s grace
- broker back at +35.3 s; first answered fetch 5.1 s after the restart (the grace runs from the restart)
- PASS: the session survived (no CORE-EXIT, no EVENTS-CLOSED)
- owner phases seen: PHASE phase=active gen=2;PHASE phase=recovering gen=3;
- PASS: from protection-active through the outage and the resume: 0 packets to the origin (203.0.113.10, 2001:db8::10, 10.99.99.10) on any physical or bridge interface
- PASS: owner stop restores the machine
- PASS: pf is Disabled again
- PASS: anchor com.apple/noctis is empty
- PASS: no capture core is left
- PASS: traffic no longer routes through a utun (8.8.8.8 via en0)
- PASS: the main ruleset is identical to the one before the run

## broker-restart

```
listening on /var/run/noctis/broker.sock, journalling into /Library/Application Support/Noctis, for uids [501]
```

## Pcap summary

Captured on: en4 en5 en8 en1 en2 en3 bridge0 en0 vmenet0 bridge100 vmenet1 bridge101 vmenet2 vmenet3 (every en*, bridge* and vmnet* interface present; pf-blocked packets never reach these taps). Leak filter: `dst host 203.0.113.10 or dst host 2001:db8::10 or dst host 10.99.99.10`.

```
bridge0    total=0 origin-filter=0 ss(192.168.47.131:8388)=0 dns(port 53)=0
bridge100  total=357 origin-filter=0 ss(192.168.47.131:8388)=290 dns(port 53)=27
bridge101  total=40 origin-filter=0 ss(192.168.47.131:8388)=0 dns(port 53)=0
en0        total=2665 origin-filter=0 ss(192.168.47.131:8388)=0 dns(port 53)=82
en1        total=0 origin-filter=0 ss(192.168.47.131:8388)=0 dns(port 53)=0
en2        total=0 origin-filter=0 ss(192.168.47.131:8388)=0 dns(port 53)=0
en3        total=0 origin-filter=0 ss(192.168.47.131:8388)=0 dns(port 53)=0
en4        total=0 origin-filter=0 ss(192.168.47.131:8388)=0 dns(port 53)=0
en5        total=0 origin-filter=0 ss(192.168.47.131:8388)=0 dns(port 53)=0
en8        total=0 origin-filter=0 ss(192.168.47.131:8388)=0 dns(port 53)=0
vmenet0    total=40 origin-filter=0 ss(192.168.47.131:8388)=0 dns(port 53)=0
vmenet1    total=40 origin-filter=0 ss(192.168.47.131:8388)=0 dns(port 53)=0
vmenet2    total=40 origin-filter=0 ss(192.168.47.131:8388)=0 dns(port 53)=0
vmenet3    total=357 origin-filter=0 ss(192.168.47.131:8388)=290 dns(port 53)=27
```

## Log: broker.log (redacted)

```
listening on /var/run/noctis/broker.sock, journalling into /Library/Application Support/Noctis, for uids [501]
```

## Log: up.log (redacted)

```
READY session=094a3fb2 system=3
INITIAL phase=active gen=2
PHASE phase=active gen=2 err=<nil>
PHASE phase=recovering gen=3 err=<nil>
STOPPED signal killed=false
```

