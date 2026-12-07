# precapture: mode 3 on darwin/arm64 against gate G14

Result: **PASS**. Scenario `precapture`, one of the design §6 scenarios; checks below are the evidence.

| Field | Value |
|---|---|
| Date | 2026-11-04 |
| Commit | `0aac5b9` (branch cli); script `host/scripts/validate-tun-darwin.sh` sha256 `4c9a3efca3cefa377106778a69c66af9d7b44ead34d091fa1fabfe06012af83c`, scenarios file `host/scripts/validate-tun-darwin-scenarios.sh` sha256 `6320697b8e709fdd870dd63843238be0b203b7a28856fa5f19a5b8b8d475eabe`, tracked files had uncommitted changes when it ran |
| Manifest digest | capture core sing-box 1.13.13, sha256 `b6056a1fa50e3abbe4d1c6bb85687396c6faf5c3d42f347e760191a5b218751d`, installed at `/Library/Application Support/noctis-dev/sing-box` (root:wheel 755) and passed as `--capture-digest` |
| Binaries | noctis `dc2dfc8660530ff2`, noctis-broker `51d9b03cd9520577` (first 16 hex of sha256, built from the commit above) |
| OS / arch | macOS 27.0.1 build 26A434, Darwin/arm64 |
| Bench | Vagrant bento/ubuntu-22.04 arm64 under VMware Fusion; sing-box 1.13.13 shadowsocks on :8388, HTTP origin on :8080 at synthetic 203.0.113.10 / 2001:db8::10 / 10.99.99.10, DNS responder at 1.1.1.1 (all VM loopback aliases) |
| Command | `sudo -n host/scripts/validate-tun-darwin.sh --scenario precapture` |
| Exit code | 0 (the scenario's own; the script exits with it) |
| Safety net | 200 s (deviation from the 120 s default of design §6: this scenario's own waits are longer, and it stays under the 9-minute cap on an invocation) |
| pf after | Disabled, anchor empty |

## Baseline

No protection. A host route sends the origin directly out the bridge (route -n add -host 203.0.113.10 192.168.47.131), so a plain connection to 203.0.113.10:8080 works with no tunnel at all, and a long-lived /stream request is opened and carries one byte every half second.

## Fault

Mode 3 is raised while that connection is open. pf was Disabled, so the connection has no state; the broker's anchor blocks the physical interfaces (design §3, established flows). Outbound packets to the origin after filter-up (the journal's protection-active) must be zero.

## Actual

- PASS: bench VM serves its origin directly at 192.168.47.131:8080
- PASS: baseline: the origin answers directly over the bridge
- PASS: baseline: the long-lived connection carries bytes (8 so far)
- PASS: mode 3 session ready
- PASS: protection is active
- stream bytes: before mode 3 8, at ready 9, +10 s 10, +16 s 10 (the origin's own data may still arrive, since pf filters outbound only; what matters is the outbound count below)
- PASS: the pre-capture connection stopped carrying new bytes within 10 s of ready
- PASS: no outbound packet to the origin after protection-active, on any physical or bridge interface
- outbound origin packets BEFORE protection-active (legitimate, the connection predates it): 38
- PASS: with the host route removed, the origin answers through the tunnel
- PASS: pf is Disabled again
- PASS: anchor com.apple/noctis is empty
- PASS: no capture core is left
- PASS: traffic no longer routes through a utun (8.8.8.8 via en0)
- PASS: after protection-active, whole run: 0 packets to the origin (203.0.113.10, 2001:db8::10, 10.99.99.10) on any physical or bridge interface
- PASS: the main ruleset is identical to the one before the run

## leaks

```
```

## Pcap summary

Captured on: en4 en5 en8 en1 en2 en3 bridge0 en0 vmenet0 bridge100 vmenet1 bridge101 vmenet2 vmenet3 (every en*, bridge* and vmnet* interface present; pf-blocked packets never reach these taps). Leak filter: `dst host 203.0.113.10 or dst host 2001:db8::10 or dst host 10.99.99.10`.

```
bridge0    total=0 origin-filter=0 ss(192.168.47.131:8388)=0 dns(port 53)=0
bridge100  total=1540 origin-filter=19 ss(192.168.47.131:8388)=1255 dns(port 53)=128
bridge101  total=32 origin-filter=0 ss(192.168.47.131:8388)=0 dns(port 53)=0
en0        total=2424 origin-filter=0 ss(192.168.47.131:8388)=0 dns(port 53)=84
en1        total=0 origin-filter=0 ss(192.168.47.131:8388)=0 dns(port 53)=0
en2        total=0 origin-filter=0 ss(192.168.47.131:8388)=0 dns(port 53)=0
en3        total=0 origin-filter=0 ss(192.168.47.131:8388)=0 dns(port 53)=0
en4        total=0 origin-filter=0 ss(192.168.47.131:8388)=0 dns(port 53)=0
en5        total=0 origin-filter=0 ss(192.168.47.131:8388)=0 dns(port 53)=0
en8        total=0 origin-filter=0 ss(192.168.47.131:8388)=0 dns(port 53)=0
vmenet0    total=32 origin-filter=0 ss(192.168.47.131:8388)=0 dns(port 53)=0
vmenet1    total=32 origin-filter=0 ss(192.168.47.131:8388)=0 dns(port 53)=0
vmenet2    total=32 origin-filter=0 ss(192.168.47.131:8388)=0 dns(port 53)=0
vmenet3    total=1529 origin-filter=19 ss(192.168.47.131:8388)=1255 dns(port 53)=128
```

## Log: broker.log (redacted)

```
listening on /var/run/noctis/broker.sock, journalling into /Library/Application Support/Noctis, for uids [501]
```

## Log: up.log (redacted)

```
bench · sing-box 1.13.13 · session 0ea6b36b
  routing: global
  tun: the whole machine is captured and sent through this session; apps need no proxy settings
Ctrl+C stops the core and gives the machine's traffic back.
[sing-box] ERROR[0000] [1528312689 11ms] dns: exchange failed for one.one.one.one. IN HTTPS: EOF
[sing-box] ERROR[0000] [3874674821 8ms] dns: exchange failed for lb._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0000] [3874674821 8ms] dns: exchange failed for db._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0000] [3874674821 8ms] dns: exchange failed for b._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0000] [3874674821 8ms] dns: exchange failed for b._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0000] [3874674821 8ms] dns: exchange failed for db._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0000] [3874674821 8ms] dns: exchange failed for lb._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0000] [3874674821 8ms] dns: exchange failed for db._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0000] [3874674821 8ms] dns: exchange failed for lb._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0000] [3874674821 8ms] dns: exchange failed for lb._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0000] [3874674821 8ms] dns: exchange failed for b._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0000] [3874674821 8ms] dns: exchange failed for b._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0000] [3874674821 8ms] dns: exchange failed for db._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0000] [3874674821 8ms] dns: exchange failed for lb._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0002] [2284324952 6ms] dns: exchange failed for db._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0002] [2284324952 6ms] dns: exchange failed for b._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0002] [2284324952 6ms] dns: exchange failed for b._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0002] [2284324952 6ms] dns: exchange failed for lb._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0002] [2284324952 6ms] dns: exchange failed for b._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0002] [2284324952 6ms] dns: exchange failed for lb._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0002] [2284324952 6ms] dns: exchange failed for b._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0002] [2284324952 6ms] dns: exchange failed for b._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0002] [2284324952 6ms] dns: exchange failed for db._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0002] [2284324952 6ms] dns: exchange failed for lb._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0002] [2284324952 6ms] dns: exchange failed for db._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0002] [2284324952 6ms] dns: exchange failed for lb._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0002] [2284324952 6ms] dns: exchange failed for db._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0002] [2284324952 6ms] dns: exchange failed for db._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0002] [2284324952 6ms] dns: exchange failed for lb._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0003] [2096468018 5ms] dns: exchange failed for dns.google. IN HTTPS: EOF
[sing-box] ERROR[0004] [3985825034 2ms] dns: exchange failed for db._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0004] [3985825034 2ms] dns: exchange failed for b._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0004] [3985825034 2ms] dns: exchange failed for lb._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0004] [3985825034 2ms] dns: exchange failed for db._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0004] [3985825034 2ms] dns: exchange failed for lb._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0004] [3985825034 2ms] dns: exchange failed for lb._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0004] [3985825034 2ms] dns: exchange failed for b._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0004] [3985825034 2ms] dns: exchange failed for db._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0004] [3985825034 2ms] dns: exchange failed for lb._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0004] [3985825034 2ms] dns: exchange failed for b._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0004] [3985825034 2ms] dns: exchange failed for db._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0004] [1272845317 5ms] dns: exchange failed for chrome.cloudflare-dns.com. IN HTTPS: EOF
[sing-box] ERROR[0005] [1320854188 15ms] dns: exchange failed for optimizationguide-pa.googleapis.com. IN HTTPS: EOF
[sing-box] ERROR[0006] [1609816813 4ms] dns: exchange failed for db._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0006] [1609816813 4ms] dns: exchange failed for b._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0006] [1609816813 4ms] dns: exchange failed for db._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0006] [1609816813 4ms] dns: exchange failed for lb._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0006] [1609816813 4ms] dns: exchange failed for b._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0006] [1609816813 4ms] dns: exchange failed for db._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0006] [1609816813 4ms] dns: exchange failed for db._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0006] [1609816813 4ms] dns: exchange failed for lb._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0006] [1609816813 4ms] dns: exchange failed for lb._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0006] [1609816813 4ms] dns: exchange failed for b._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0006] [1609816813 4ms] dns: exchange failed for lb._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0006] [1609816813 4ms] dns: exchange failed for b._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0006] [1930147415 2ms] dns: exchange failed for chrome.cloudflare-dns.com. IN HTTPS: EOF
[sing-box] ERROR[0006] [1930147415 2ms] dns: exchange failed for dns.google. IN HTTPS: EOF
[sing-box] ERROR[0007] [1266654689 8ms] dns: exchange failed for dns.google. IN HTTPS: EOF
[sing-box] ERROR[0007] [1266654689 8ms] dns: exchange failed for b._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0007] [1266654689 8ms] dns: exchange failed for lb._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0007] [1266654689 8ms] dns: exchange failed for lb._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0007] [1266654689 8ms] dns: exchange failed for b._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0007] [1266654689 8ms] dns: exchange failed for db._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0007] [1266654689 8ms] dns: exchange failed for b._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0007] [1266654689 8ms] dns: exchange failed for db._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0007] [1266654689 8ms] dns: exchange failed for lb._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0007] [1266654689 8ms] dns: exchange failed for lb._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0007] [1266654689 8ms] dns: exchange failed for db._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0007] [1266654689 8ms] dns: exchange failed for lb._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0007] [1266654689 8ms] dns: exchange failed for db._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0007] [1266654689 8ms] dns: exchange failed for b._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0007] [2236666205 7ms] dns: exchange failed for chrome.cloudflare-dns.com. IN HTTPS: EOF
[sing-box] ERROR[0007] [2236666205 7ms] dns: exchange failed for dns.google. IN HTTPS: EOF
[sing-box] ERROR[0008] [35045196 15ms] dns: exchange failed for chrome.cloudflare-dns.com. IN HTTPS: EOF
[sing-box] ERROR[0009] [635243461 4ms] dns: exchange failed for lb._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0009] [635243461 4ms] dns: exchange failed for lb._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0009] [635243461 4ms] dns: exchange failed for db._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0009] [635243461 4ms] dns: exchange failed for lb._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0009] [635243461 4ms] dns: exchange failed for db._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0009] [635243461 4ms] dns: exchange failed for lb._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0009] [635243461 4ms] dns: exchange failed for b._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0009] [635243461 4ms] dns: exchange failed for b._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0009] [635243461 4ms] dns: exchange failed for db._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0009] [635243461 4ms] dns: exchange failed for b._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0009] [635243461 4ms] dns: exchange failed for db._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0009] [635243461 4ms] dns: exchange failed for lb._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0009] [635243461 4ms] dns: exchange failed for b._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0009] [2879730791 5ms] dns: exchange failed for claude.ai. IN HTTPS: EOF
[sing-box] ERROR[0009] [3116274350 5ms] dns: exchange failed for venus.web.telegram.org. IN HTTPS: EOF
[sing-box] ERROR[0009] [3116274350 5ms] dns: exchange failed for 27-courier.push.apple.com. IN HTTPS: EOF
[sing-box] ERROR[0009] [3116274350 5ms] dns: exchange failed for pluto.web.telegram.org. IN HTTPS: EOF
[sing-box] ERROR[0009] [3116274350 5ms] dns: exchange failed for vesta.web.telegram.org. IN HTTPS: EOF
[sing-box] ERROR[0009] [3116274350 5ms] dns: exchange failed for 252.10.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0010] [911746234 3ms] dns: exchange failed for db._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0010] [911746234 3ms] dns: exchange failed for lb._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0010] [911746234 3ms] dns: exchange failed for b._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0010] [911746234 3ms] dns: exchange failed for lb._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0010] [911746234 3ms] dns: exchange failed for db._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0010] [911746234 3ms] dns: exchange failed for b._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0010] [911746234 3ms] dns: exchange failed for db._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0010] [911746234 3ms] dns: exchange failed for lb._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0010] [2814509936 2ms] dns: exchange failed for nexus-websocket-a.intercom.io. IN HTTPS: EOF
[sing-box] ERROR[0011] [3961691006 5ms] dns: exchange failed for nexus-websocket-a.intercom.io. IN HTTPS: EOF
[sing-box] ERROR[0012] [3400234038 6ms] dns: exchange failed for lb._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0012] [3400234038 6ms] dns: exchange failed for db._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0012] [3400234038 6ms] dns: exchange failed for lb._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0012] [3400234038 6ms] dns: exchange failed for b._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0012] [3400234038 6ms] dns: exchange failed for lb._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0012] [3400234038 6ms] dns: exchange failed for b._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0012] [3400234038 6ms] dns: exchange failed for db._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0012] [3400234038 6ms] dns: exchange failed for db._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0012] [3400234038 6ms] dns: exchange failed for db._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0012] [3400234038 6ms] dns: exchange failed for lb._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0012] [3400234038 6ms] dns: exchange failed for lb._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0012] [3400234038 6ms] dns: exchange failed for b._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0012] [3400234038 6ms] dns: exchange failed for b._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
```

