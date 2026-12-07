# owner-death: mode 3 on darwin/arm64 against gate G14

Result: **PASS**. Scenario `owner-death`, one of the design §6 scenarios; checks below are the evidence.

| Field | Value |
|---|---|
| Date | 2026-11-04 |
| Commit | `65c92740` (branch cli); script `host/scripts/validate-tun-darwin.sh` sha256 `d6b2b319b20f826aa9f572359a21ec5fdc395cba9d2ebac051ff404a23c0eb59`, scenarios file `host/scripts/validate-tun-darwin-scenarios.sh` sha256 `bc2d5bff858645780bc35fad650d419832ad8fde88ac7c3ff4ee2048ef9a05bf`, tracked files had uncommitted changes when it ran |
| Manifest digest | capture core sing-box 1.13.13, sha256 `b6056a1fa50e3abbe4d1c6bb85687396c6faf5c3d42f347e760191a5b218751d`, installed at `/Library/Application Support/noctis-dev/sing-box` (root:wheel 755) and passed as `--capture-digest` |
| Binaries | noctis `dc2dfc8660530ff2`, noctis-broker `dd08d89ba298548d` (first 16 hex of sha256, built from the commit above) |
| OS / arch | macOS 27.0.1 build 26A434, Darwin/arm64 |
| Bench | Vagrant bento/ubuntu-22.04 arm64 under VMware Fusion; sing-box 1.13.13 shadowsocks on :8388, HTTP origin on :8080 at synthetic 203.0.113.10 / 2001:db8::10 / 10.99.99.10, DNS responder at 1.1.1.1 (all VM loopback aliases) |
| Command | `sudo -n host/scripts/validate-tun-darwin.sh --scenario owner-death` |
| Exit code | 0 (the scenario's own; the script exits with it) |
| Safety net | 120 s |
| pf after | Disabled, anchor empty |

## Baseline

mode 3 active under noctis up --system 3, the broker running. The origin answers through the tunnel.

## Fault

kill -9 of the owner (noctis up). The broker sees the connection end and restores intentionally (design §5: owner EOF).

## Actual

- PASS: bench VM serves its origin directly at 192.168.47.134:8080
- PASS: mode 3 session ready
- PASS: protection is active (pf Enabled, anchor blocks)
- PASS: the origin answers through the tunnel
- PASS: the system's DNS points at the capture: the first resolver of scutil --dns is 172.19.0.2 (it was: 8.8.8.8 192.168.1.1 1.1.1.1 10.1.10.1 )
- owner pid 96548, capture pid 96577
- PASS: the machine is back to normal within 30 s
- owner death to a clean network: 0.3 s
- PASS: pf is Disabled again
- PASS: anchor com.apple/noctis is empty
- PASS: no capture core is left
- PASS: traffic no longer routes through a utun (8.8.8.8 via en0)
- the owner's session core after kill -9 (an orphan nothing here reaps; noctis recover does): 1 process(es)
- PASS: ordinary network restored: the VM answers directly over the bridge again (the physical path is no longer blocked)
- external reachability after the restore (captive.apple.com, HTTP status): 200
- PASS: from protection-active to the restore (later direct packets are the check above, after the machine was restored): 0 packets to the origin (203.0.113.10, 2001:db8::10, 10.99.99.10) on any physical or bridge interface
- PASS: the main ruleset is identical to the one before the run
- PASS: the DNS configuration (scutil --dns) is identical to the one before the run
- PASS: the broker's DNS entry is gone from the dynamic store

## Pcap summary

Captured on: en4 en5 en8 en1 en2 en3 bridge0 en0 vmenet0 bridge100 vmenet1 bridge101 vmenet2 vmenet3 (every en*, bridge* and vmnet* interface present; pf-blocked packets never reach these taps). Leak filter: `dst host 203.0.113.10 or dst host 2001:db8::10 or dst host 10.99.99.10`.

```
bridge0    total=0 origin-filter=0 ss(192.168.47.134:8388)=0 dns(port 53)=0
bridge100  total=57 origin-filter=0 ss(192.168.47.134:8388)=20 dns(port 53)=0
bridge101  total=26 origin-filter=0 ss(192.168.47.134:8388)=0 dns(port 53)=0
en0        total=662 origin-filter=0 ss(192.168.47.134:8388)=0 dns(port 53)=52
en1        total=0 origin-filter=0 ss(192.168.47.134:8388)=0 dns(port 53)=0
en2        total=0 origin-filter=0 ss(192.168.47.134:8388)=0 dns(port 53)=0
en3        total=0 origin-filter=0 ss(192.168.47.134:8388)=0 dns(port 53)=0
en4        total=0 origin-filter=0 ss(192.168.47.134:8388)=0 dns(port 53)=0
en5        total=0 origin-filter=0 ss(192.168.47.134:8388)=0 dns(port 53)=0
en8        total=0 origin-filter=0 ss(192.168.47.134:8388)=0 dns(port 53)=0
vmenet0    total=26 origin-filter=0 ss(192.168.47.134:8388)=0 dns(port 53)=0
vmenet1    total=26 origin-filter=0 ss(192.168.47.134:8388)=0 dns(port 53)=0
vmenet2    total=26 origin-filter=0 ss(192.168.47.134:8388)=0 dns(port 53)=0
vmenet3    total=57 origin-filter=0 ss(192.168.47.134:8388)=20 dns(port 53)=0
```

## Log: broker.log (redacted)

```
listening on /var/run/noctis/broker.sock, journalling into /Library/Application Support/Noctis, for uids [501]
```

## Log: up.log (redacted)

```
bench · sing-box 1.13.13 · session 52557a20
  routing: global
  tun: the whole machine is captured and sent through this session; apps need no proxy settings
Ctrl+C stops the core and gives the machine's traffic back.
[sing-box] ERROR[0000] [1336300383 14ms] dns: exchange failed for db._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0000] [1336300383 14ms] dns: exchange failed for b._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0000] [1336300383 14ms] dns: exchange failed for lb._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0000] [1336300383 14ms] dns: exchange failed for db._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0000] [1336300383 14ms] dns: exchange failed for lb._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0000] [1336300383 14ms] dns: exchange failed for db._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0000] [1336300383 14ms] dns: exchange failed for b._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0000] [1336300383 14ms] dns: exchange failed for db._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0000] [1336300383 14ms] dns: exchange failed for lb._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0000] [1336300383 14ms] dns: exchange failed for lb._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0000] [1336300383 14ms] dns: exchange failed for db._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0000] [1336300383 14ms] dns: exchange failed for _dns.resolver.arpa. IN SVCB: EOF
[sing-box] ERROR[0000] [1336300383 14ms] dns: exchange failed for lb._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0000] [1336300383 14ms] dns: exchange failed for b._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0000] [1336300383 14ms] dns: exchange failed for b._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
/Users/ivan/Projects/c0nn3ct/noctis/.claude/worktrees/cli/host/scripts/validate-tun-darwin.sh: line 122: 96544 Killed: 9               sudo -n -u "$OWNER" env HOME="$BH" SINGBOX_BIN="$BIN/sing-box-user" PATH=/usr/bin:/bin:/usr/sbin:/sbin "$@"
```

