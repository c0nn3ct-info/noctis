# recover: mode 3 on darwin/arm64 against gate G14

Result: **PASS**. Scenario `recover`, one of the design §6 scenarios; checks below are the evidence.

| Field | Value |
|---|---|
| Date | 2026-11-04 |
| Commit | `a3df2474` (branch cli); script `host/scripts/validate-tun-darwin.sh` sha256 `f902bc233ff3ed6e7f5d450bf40f3db1ebfd62712bfdde421979bad9acd1c2aa`, scenarios file `host/scripts/validate-tun-darwin-scenarios.sh` sha256 `73ad16c8f28c2be999563394c3a4047c9d562138d8a89c9e86d7c9fe1299fb8f`, tracked files had uncommitted changes when it ran |
| Manifest digest | capture core sing-box 1.13.13, sha256 `b6056a1fa50e3abbe4d1c6bb85687396c6faf5c3d42f347e760191a5b218751d`, installed at `/Library/Application Support/noctis-dev/sing-box` (root:wheel 755) and passed as `--capture-digest` |
| Binaries | noctis `f90167b6ddaf23a2`, noctis-broker `a599dc815e335ef2` (first 16 hex of sha256, built from the commit above) |
| OS / arch | macOS 27.0.1 build 26A434, Darwin/arm64 |
| Bench | Vagrant bento/ubuntu-22.04 arm64 under VMware Fusion; sing-box 1.13.13 shadowsocks on :8388, HTTP origin on :8080 at synthetic 203.0.113.10 / 2001:db8::10 / 10.99.99.10, DNS responder at 1.1.1.1 (all VM loopback aliases) |
| Command | `sudo -n host/scripts/validate-tun-darwin.sh --scenario recover` |
| Exit code | 0 (the scenario's own; the script exits with it) |
| Safety net | 300 s (deviation from the 120 s default of design §6: this scenario's own waits are longer, and it stays under the 9-minute cap on an invocation) |
| pf after | Disabled, anchor empty |

## Baseline

mode 3 active under noctis up. The origin answers through the tunnel.

## Fault

The owner, the broker and the capture core are all kill -9'd at once: the anchor persists and the machine's network is blocked (design §5: broker and owner dead). A fresh broker then starts (60 s grace for a session whose owner is gone) and the user runs `noctis recover` while the network is still blocked.

## Actual

- PASS: bench VM serves its origin directly at 192.168.47.135:8080
- PASS: mode 3 session ready
- PASS: protection is active (pf Enabled, anchor blocks)
- PASS: the origin answers through the tunnel
- PASS: the system's DNS points at the capture: the first resolver of scutil --dns is 172.19.0.2 (it was: 8.8.8.8 192.168.1.1 1.1.1.1 10.1.10.1 )
- PASS: nothing is running: no broker, no capture core, no owner
- PASS: the anchor persists with every process dead (the fail-closed state)
- PASS: so does the system's DNS override (it points at a dead capture, closed; a crash cannot clear it)
- PASS: the network is blocked: the origin does not answer
- noctis recover with the broker dead (a stale socket remains), network blocked: exit 7: session 45c45160: stopped its orphaned core noctis: no privileged component is listening: dial unix /var/run/noctis/broker.sock: connect: connection refused 
- PASS: noctis doctor with the broker dead and a capture journal on record prints the manual way out (design §5)
  (Edited by hand, not re-run: only the hint's text changed, from commit dd8c6224; the scenario's grep for it was updated in c66fb991 and the doctor output below shows the new text. The rest of this record is from the run before that change.)
- PASS: a fresh broker is listening
- PASS: the fresh broker holds the filter through its grace (the capture is recovering, not restored)
- PASS: and keeps the system's DNS override through it (the journal names it; the grace end removes it)
- noctis recover with the fresh broker in its grace: exit 0, 0.1 s after the broker started: A capture is waiting for its session to return, and the network stays blocked until it does or its grace ends (at most 60 s after the service started). Recover does not shorten that wait; it finishes only a teardown that failed. 
- PASS: noctis recover works with the network blocked and exits 0 (it talks to a local socket)
- PASS: that recover says the capture is waiting out its grace and the network stays blocked until then (it does not shorten the wait: it finishes only a teardown that failed)
- PASS: the machine is restored by the grace end, within 80 s of the broker's start (design §5: restarted broker, grace, restore)
- broker start to a clean network: 60.2 s (grace 60 s)
- PASS: pf is Disabled again
- PASS: anchor com.apple/noctis is empty
- PASS: no capture core is left
- PASS: traffic no longer routes through a utun (8.8.8.8 via en0)
- PASS: a later recover finds nothing to put back
- PASS: a stray DNS entry is planted with no journal on record (the key is in the store)
- PASS: a broker that starts with no journal removes the stray DNS entry
- PASS: from protection-active to the restore: 0 packets to the origin (203.0.113.10, 2001:db8::10, 10.99.99.10) on any physical or bridge interface
- PASS: the main ruleset is identical to the one before the run
- PASS: the DNS configuration (scutil --dns) is identical to the one before the run
- PASS: the broker's DNS entry is gone from the dynamic store

## broker-restart

```
listening on /var/run/noctis/broker.sock, journalling into /Library/Application Support/Noctis, for uids [501]
```

## doctor-no-broker

```
noctis 0.0.0-dev · darwin-arm64

Cores:
  sing-box 1.13.13 · /tmp/noctis-bench/bin/sing-box-user
  xray 26.10.31 · /tmp/noctis-bench/bin/embed/xray
  mihomo 1.19.33 · /tmp/noctis-bench/bin/embed/mihomo
  preferred core: auto

Privileged component (mode 3, TUN):
  installed at /var/run/noctis/broker.sock
  The privileged component does not answer and left a trace of a capture (its journal or its socket), so its filter may still hold this machine's network. If the network is blocked and the component cannot be started, run this one command (it removes the capture's DNS entry, reads it back, and lifts the filter only if the entry is really gone, because scutil exits 0 even when a removal does not take):  printf 'remove State:/Network/Service/NoctisTun/DNS\n' | sudo scutil; printf 'show State:/Network/Service/NoctisTun/DNS\n' | sudo scutil | grep -q 'No such key' && sudo pfctl -a com.apple/noctis -F all

Directories:
  data   /tmp/noctis-bench-home/Library/Application Support/Noctis
  state  /tmp/noctis-bench-home/Library/Application Support/Noctis/state
  run    /tmp/noctis-bench-home/Library/Application Support/Noctis/run
```

## recover-no-broker

```
session 45c45160: stopped its orphaned core
noctis: no privileged component is listening: dial unix /var/run/noctis/broker.sock: connect: connection refused
```

## recover-output

```
A capture is waiting for its session to return, and the network stays blocked until it does or its grace ends (at most 60 s after the service started). Recover does not shorten that wait; it finishes only a teardown that failed.
```

## Pcap summary

Captured on: en4 en5 en8 en1 en2 en3 bridge0 en0 vmenet0 bridge100 vmenet1 bridge101 vmenet2 vmenet3 (every en*, bridge* and vmnet* interface present; pf-blocked packets never reach these taps). Leak filter: `dst host 203.0.113.10 or dst host 2001:db8::10 or dst host 10.99.99.10`.

```
bridge0    total=0 origin-filter=0 ss(192.168.47.135:8388)=0 dns(port 53)=0
bridge100  total=109 origin-filter=0 ss(192.168.47.135:8388)=23 dns(port 53)=43
bridge101  total=34 origin-filter=0 ss(192.168.47.135:8388)=0 dns(port 53)=0
en0        total=6070 origin-filter=0 ss(192.168.47.135:8388)=0 dns(port 53)=338
en1        total=0 origin-filter=0 ss(192.168.47.135:8388)=0 dns(port 53)=0
en2        total=0 origin-filter=0 ss(192.168.47.135:8388)=0 dns(port 53)=0
en3        total=0 origin-filter=0 ss(192.168.47.135:8388)=0 dns(port 53)=0
en4        total=0 origin-filter=0 ss(192.168.47.135:8388)=0 dns(port 53)=0
en5        total=0 origin-filter=0 ss(192.168.47.135:8388)=0 dns(port 53)=0
en8        total=0 origin-filter=0 ss(192.168.47.135:8388)=0 dns(port 53)=0
vmenet0    total=35 origin-filter=0 ss(192.168.47.135:8388)=0 dns(port 53)=0
vmenet1    total=36 origin-filter=0 ss(192.168.47.135:8388)=0 dns(port 53)=0
vmenet2    total=36 origin-filter=0 ss(192.168.47.135:8388)=0 dns(port 53)=0
vmenet3    total=107 origin-filter=0 ss(192.168.47.135:8388)=23 dns(port 53)=43
```

## Log: broker.log (redacted)

```
listening on /var/run/noctis/broker.sock, journalling into /Library/Application Support/Noctis, for uids [501]
```

## Log: up.log (redacted)

```
bench · sing-box 1.13.13 · session 45c45160
  routing: global
  tun: the whole machine is captured and sent through this session; apps need no proxy settings
Ctrl+C stops the core and gives the machine's traffic back.
host/scripts/validate-tun-darwin.sh: line 122: 22048 Killed: 9               sudo -n -u "$OWNER" env HOME="$BH" SINGBOX_BIN="$BIN/sing-box-user" PATH=/usr/bin:/bin:/usr/sbin:/sbin "$@"
```

