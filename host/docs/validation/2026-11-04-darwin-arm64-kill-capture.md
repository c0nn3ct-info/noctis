# kill-capture: mode 3 on darwin/arm64 against gate G14

Result: **PASS**. Scenario `kill-capture`, one of the design §6 scenarios; checks below are the evidence.

| Field | Value |
|---|---|
| Date | 2026-11-04 |
| Commit | `65c92740` (branch cli); script `host/scripts/validate-tun-darwin.sh` sha256 `d6b2b319b20f826aa9f572359a21ec5fdc395cba9d2ebac051ff404a23c0eb59`, scenarios file `host/scripts/validate-tun-darwin-scenarios.sh` sha256 `bc2d5bff858645780bc35fad650d419832ad8fde88ac7c3ff4ee2048ef9a05bf`, tracked files had uncommitted changes when it ran |
| Manifest digest | capture core sing-box 1.13.13, sha256 `b6056a1fa50e3abbe4d1c6bb85687396c6faf5c3d42f347e760191a5b218751d`, installed at `/Library/Application Support/noctis-dev/sing-box` (root:wheel 755) and passed as `--capture-digest` |
| Binaries | noctis `dc2dfc8660530ff2`, noctis-broker `dd08d89ba298548d` (first 16 hex of sha256, built from the commit above) |
| OS / arch | macOS 27.0.1 build 26A434, Darwin/arm64 |
| Bench | Vagrant bento/ubuntu-22.04 arm64 under VMware Fusion; sing-box 1.13.13 shadowsocks on :8388, HTTP origin on :8080 at synthetic 203.0.113.10 / 2001:db8::10 / 10.99.99.10, DNS responder at 1.1.1.1 (all VM loopback aliases) |
| Command | `sudo -n host/scripts/validate-tun-darwin.sh --scenario kill-capture` |
| Exit code | 0 (the scenario's own; the script exits with it) |
| Safety net | 330 s (deviation from the 120 s default of design §6: this scenario's own waits are longer, and it stays under the 9-minute cap on an invocation) |
| pf after | Disabled, anchor empty |

## Baseline

mode 3 active under the stand-in for the interface (tundrive: the same app calls the TUI makes). The origin answers through the tunnel.

## Fault

kill -9 of the capture core (design §5: blocked, PF kept, gen++, no automatic retry). 30 s of fetches against the origin must all fail with zero outbound packets to it; then Retry (RetryTUN, the TUI's button) raises a new capture with the same session.

## Actual

- PASS: bench VM serves its origin directly at 192.168.47.134:8080
- PASS: mode 3 session ready
- PASS: protection is active (pf Enabled, anchor blocks)
- PASS: the origin answers through the tunnel
- PASS: the system's DNS points at the capture: the first resolver of scutil --dns is 172.19.0.2 (it was: 8.8.8.8 192.168.1.1 1.1.1.1 10.1.10.1 )
- before the fault: capture pid 94607, phase active, gen 2
- 29 fetch attempts over 30.9 s after the kill: 0 succeeded
- PASS: no fetch succeeded while blocked (fail closed)
- PASS: pf still Enabled and the anchor still blocks after the capture died
- PASS: the capture core is gone and not restarted automatically
- PASS: the system's DNS override stays while blocked (fail closed: lookups fail, they do not leak)
- PASS: the owner's session saw phase blocked
- PASS: generation advanced (2 -> 3)
- PASS: 0 packets to the origin since the kill
- PASS: Retry returned success
- Retry answered after 0.5 s
- PASS: after Retry the origin answers again
- PASS: a new capture core runs (94607 -> 95102)
- PASS: phase is active again (the owner's watcher polls every 500 ms)
- PASS: from protection-active through the kill, the 30 s and the Retry: 0 packets to the origin (203.0.113.10, 2001:db8::10, 10.99.99.10) on any physical or bridge interface
- PASS: owner stop restores the machine
- PASS: pf is Disabled again
- PASS: anchor com.apple/noctis is empty
- PASS: no capture core is left
- PASS: traffic no longer routes through a utun (8.8.8.8 via en0)
- PASS: whole run: 0 packets to the origin (203.0.113.10, 2001:db8::10, 10.99.99.10) on any physical or bridge interface
- PASS: the main ruleset is identical to the one before the run
- PASS: the DNS configuration (scutil --dns) is identical to the one before the run
- PASS: the broker's DNS entry is gone from the dynamic store

## Pcap summary

Captured on: en4 en5 en8 en1 en2 en3 bridge0 en0 vmenet0 bridge100 vmenet1 bridge101 vmenet2 vmenet3 (every en*, bridge* and vmnet* interface present; pf-blocked packets never reach these taps). Leak filter: `dst host 203.0.113.10 or dst host 2001:db8::10 or dst host 10.99.99.10`.

```
bridge0    total=0 origin-filter=0 ss(192.168.47.134:8388)=0 dns(port 53)=0
bridge100  total=447 origin-filter=0 ss(192.168.47.134:8388)=285 dns(port 53)=76
bridge101  total=38 origin-filter=0 ss(192.168.47.134:8388)=0 dns(port 53)=0
en0        total=3261 origin-filter=0 ss(192.168.47.134:8388)=0 dns(port 53)=81
en1        total=0 origin-filter=0 ss(192.168.47.134:8388)=0 dns(port 53)=0
en2        total=0 origin-filter=0 ss(192.168.47.134:8388)=0 dns(port 53)=0
en3        total=0 origin-filter=0 ss(192.168.47.134:8388)=0 dns(port 53)=0
en4        total=0 origin-filter=0 ss(192.168.47.134:8388)=0 dns(port 53)=0
en5        total=0 origin-filter=0 ss(192.168.47.134:8388)=0 dns(port 53)=0
en8        total=0 origin-filter=0 ss(192.168.47.134:8388)=0 dns(port 53)=0
vmenet0    total=38 origin-filter=0 ss(192.168.47.134:8388)=0 dns(port 53)=0
vmenet1    total=38 origin-filter=0 ss(192.168.47.134:8388)=0 dns(port 53)=0
vmenet2    total=38 origin-filter=0 ss(192.168.47.134:8388)=0 dns(port 53)=0
vmenet3    total=438 origin-filter=0 ss(192.168.47.134:8388)=285 dns(port 53)=76
```

## Log: broker.log (redacted)

```
listening on /var/run/noctis/broker.sock, journalling into /Library/Application Support/Noctis, for uids [501]
mode 3: mode 3 is blocked: the capture core exited: signal: killed
  capture core output:
  ERROR[0000] [1392977122 0ms] connection: open connection to imap.gmail.com:993 using outbound/socks[upstream]: dial tcp 127.0.0.1:63614: connect: connection refused
  ERROR[0000] [1857534688 0ms] connection: open connection to mail-server.mephi.ru:993 using outbound/socks[upstream]: dial tcp 127.0.0.1:63614: connect: connection refused
  ERROR[0000] [4162247475 0ms] connection: open connection to imap.gmail.com:993 using outbound/socks[upstream]: dial tcp 127.0.0.1:63614: connect: connection refused
  ERROR[0000] [3703705733 0ms] connection: open connection to imap.gmail.com:993 using outbound/socks[upstream]: dial tcp 127.0.0.1:63614: connect: connection refused
  ERROR[0000] [751006816 0ms] connection: open connection to imap.gmail.com:993 using outbound/socks[upstream]: dial tcp 127.0.0.1:63614: connect: connection refused
  ERROR[0000] [1697966434 0ms] connection: open connection to imap.gmail.com:993 using outbound/socks[upstream]: dial tcp 127.0.0.1:63614: connect: connection refused
  ERROR[0000] [3441526318 0ms] connection: open connection to imap.mail.me.com:993 using outbound/socks[upstream]: dial tcp 127.0.0.1:63614: connect: connection refused
  ERROR[0000] [712315192 0ms] connection: open connection to mail-server.mephi.ru:993 using outbound/socks[upstream]: dial tcp 127.0.0.1:63614: connect: connection refused
  ERROR[0000] [388532063 0ms] connection: open connection to imap.gmail.com:993 using outbound/socks[upstream]: dial tcp 127.0.0.1:63614: connect: connection refused
  ERROR[0000] [197858551 0ms] connection: open connection to imap.gmail.com:993 using outbound/socks[upstream]: dial tcp 127.0.0.1:63614: connect: connection refused
```

## Log: up.log (redacted)

```
READY session=30f5a19f system=3
INITIAL phase=active gen=2
PHASE phase=blocked gen=3 err=<nil>
RETRY -> <nil>
PHASE phase=active gen=4 err=<nil>
STOPPED signal killed=false
```

