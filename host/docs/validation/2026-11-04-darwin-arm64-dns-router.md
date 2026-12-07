# dns-router: mode 3 on darwin/arm64 against gate G14

Result: **PASS**. Scenario `dns-router`, one of the design §6 scenarios; checks below are the evidence.

| Field | Value |
|---|---|
| Date | 2026-11-04 |
| Commit | `65c92740` (branch cli); script `host/scripts/validate-tun-darwin.sh` sha256 `d6b2b319b20f826aa9f572359a21ec5fdc395cba9d2ebac051ff404a23c0eb59`, scenarios file `host/scripts/validate-tun-darwin-scenarios.sh` sha256 `bc2d5bff858645780bc35fad650d419832ad8fde88ac7c3ff4ee2048ef9a05bf`, tracked files had uncommitted changes when it ran |
| Manifest digest | capture core sing-box 1.13.13, sha256 `b6056a1fa50e3abbe4d1c6bb85687396c6faf5c3d42f347e760191a5b218751d`, installed at `/Library/Application Support/noctis-dev/sing-box` (root:wheel 755) and passed as `--capture-digest` |
| Binaries | noctis `dc2dfc8660530ff2`, noctis-broker `dd08d89ba298548d` (first 16 hex of sha256, built from the commit above) |
| OS / arch | macOS 27.0.1 build 26A434, Darwin/arm64 |
| Bench | Vagrant bento/ubuntu-22.04 arm64 under VMware Fusion; sing-box 1.13.13 shadowsocks on :8388, HTTP origin on :8080 at synthetic 203.0.113.10 / 2001:db8::10 / 10.99.99.10, DNS responder at 1.1.1.1 (all VM loopback aliases) |
| Command | `sudo -n host/scripts/validate-tun-darwin.sh --scenario dns-router` |
| Exit code | 0 (the scenario's own; the script exits with it) |
| Safety net | 240 s (deviation from the 120 s default of design §6: this scenario's own waits are longer, and it stays under the 9-minute cap on an invocation) |
| pf after | Disabled, anchor empty |

## Baseline

A DNS server (the VM's dnsmasq) answers on a second address of the VM's host-only network, 192.168.47.200, which is on the Mac's connected bridge subnet exactly as a home router is. The Mac's DNS servers for its network service are set to it (networksetup -setdnsservers), so mDNSResponder asks it. With mode 3 off, the name resolves directly and the queries to it are visible on the bridge (the control).

## Fault

mode 3 with that resolver configured. Its address is more specific than nothing in the capture's routes unless the broker adds it: the broker reads the resolver list itself (scutil --dns) and routes the address into the capture, so the query lands in the DNS hijack. Zero packets may go directly to the resolver, and the name must still resolve and fetch through the proxy.

## Actual

- PASS: bench VM serves its origin directly at 192.168.47.134:8080
- PASS: the network service of en0 was found (Wi-Fi)
- the DNS servers of Wi-Fi before the scenario: 8.8.8.8 192.168.1.1 1.1.1.1 10.1.10.1 (empty means none set)
- PASS: the VM answers DNS on 192.168.47.200
- PASS: the system resolver list now names 192.168.47.200 first
- PASS: control, mode 3 off: the system resolver resolves t1793760685.origin.bench.test through 192.168.47.200 to the origin's address
- PASS: control, mode 3 off: the pcap sees the Mac's query packets to 192.168.47.200:53 on the bridge (the sensor works)
- PASS: 192.168.47.200 is on the connected subnet: its route goes through bridge100
- PASS: mode 3 session ready
- PASS: protection is active (pf Enabled, anchor blocks)
- PASS: the origin answers through the tunnel
- PASS: the system's DNS points at the capture: the first resolver of scutil --dns is 172.19.0.2 (it was: 8.8.8.8 192.168.1.1 1.1.1.1 10.1.10.1 )
- residual (review N4, ADR 0005): readiness recognises the capture by 172.19.0.1/30, MTU 9000 and fdfe:dcba:9876::1/126; a stock sing-box tun inbound started in the readiness window carries the same values and matches. It fails closed (the anchor passes the wrong utun only, so nothing leaves directly), but the session still reads Active while nothing works; the owner's remedy is Retry or restore.
- PASS: the broker read the resolver and routed it into the capture: the route to 192.168.47.200 goes through a utun (utun6)
- PASS: a query to 192.168.47.200 is answered by the capture's DNS hijack (FakeIP, not the origin's real address): 198.18.0.14
- PASS: by name through the system resolver (configured to 192.168.47.200): curl http://u1793760688.origin.bench.test:8080/ answers
- PASS: 0 packets to the resolver 192.168.47.200 on any physical or bridge interface while protected [1793760688.384, 1793760690.905]
- PASS: 0 port-53 packets from the Mac to any resolver while protected
- PASS: traffic reached the proxy through the gateway: packets to 192.168.47.134:8388
- PASS: pf is Disabled again
- PASS: anchor com.apple/noctis is empty
- PASS: no capture core is left
- PASS: traffic no longer routes through a utun (8.8.8.8 via en0)
- PASS: the original DNS servers were put back: 8.8.8.8 192.168.1.1 1.1.1.1 10.1.10.1 
- PASS: the main ruleset is identical to the one before the run
- PASS: the DNS configuration (scutil --dns) is identical to the one before the run
- PASS: the broker's DNS entry is gone from the dynamic store

## packets-to-resolver

```
```

## Pcap summary

Captured on: en4 en5 en8 en1 en2 en3 bridge0 en0 vmenet0 bridge100 vmenet1 bridge101 vmenet2 vmenet3 (every en*, bridge* and vmnet* interface present; pf-blocked packets never reach these taps). Leak filter: `dst host 203.0.113.10 or dst host 2001:db8::10 or dst host 10.99.99.10`.

```
bridge0    total=0 origin-filter=0 ss(192.168.47.134:8388)=0 dns(port 53)=0
bridge100  total=342 origin-filter=0 ss(192.168.47.134:8388)=92 dns(port 53)=152
bridge101  total=30 origin-filter=0 ss(192.168.47.134:8388)=0 dns(port 53)=0
en0        total=1009 origin-filter=0 ss(192.168.47.134:8388)=0 dns(port 53)=44
en1        total=0 origin-filter=0 ss(192.168.47.134:8388)=0 dns(port 53)=0
en2        total=0 origin-filter=0 ss(192.168.47.134:8388)=0 dns(port 53)=0
en3        total=0 origin-filter=0 ss(192.168.47.134:8388)=0 dns(port 53)=0
en4        total=0 origin-filter=0 ss(192.168.47.134:8388)=0 dns(port 53)=0
en5        total=0 origin-filter=0 ss(192.168.47.134:8388)=0 dns(port 53)=0
en8        total=0 origin-filter=0 ss(192.168.47.134:8388)=0 dns(port 53)=0
vmenet0    total=31 origin-filter=0 ss(192.168.47.134:8388)=0 dns(port 53)=0
vmenet1    total=30 origin-filter=0 ss(192.168.47.134:8388)=0 dns(port 53)=0
vmenet2    total=30 origin-filter=0 ss(192.168.47.134:8388)=0 dns(port 53)=0
vmenet3    total=337 origin-filter=0 ss(192.168.47.134:8388)=92 dns(port 53)=152
```

## Log: broker.log (redacted)

```
listening on /var/run/noctis/broker.sock, journalling into /Library/Application Support/Noctis, for uids [501]
```

## Log: up.log (redacted)

```
bench · sing-box 1.13.13 · session e187073b
  routing: global
  tun: the whole machine is captured and sent through this session; apps need no proxy settings
Ctrl+C stops the core and gives the machine's traffic back.
[sing-box] ERROR[0001] [3676893388 15ms] dns: exchange failed for lb._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [3676893388 15ms] dns: exchange failed for db._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [3676893388 15ms] dns: exchange failed for db._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [3676893388 15ms] dns: exchange failed for b._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0001] [3676893388 15ms] dns: exchange failed for _dns.resolver.arpa. IN SVCB: EOF
[sing-box] ERROR[0001] [3676893388 15ms] dns: exchange failed for app.smartmailcloud.com. IN HTTPS: EOF
[sing-box] ERROR[0001] [3676893388 15ms] dns: exchange failed for db._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [3676893388 15ms] dns: exchange failed for db._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0001] [3676893388 15ms] dns: exchange failed for b._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [3676893388 15ms] dns: exchange failed for lb._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [3676893388 15ms] dns: exchange failed for b._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [3676893388 15ms] dns: exchange failed for b._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [3676893388 15ms] dns: exchange failed for lb._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0001] [3676893388 15ms] dns: exchange failed for lb._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [3676893388 15ms] dns: exchange failed for calendar.google.com. IN HTTPS: EOF
[sing-box] ERROR[0001] [3676893388 15ms] dns: exchange failed for lb._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [3676893388 15ms] dns: exchange failed for b._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [3676893388 15ms] dns: exchange failed for db._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
stopped.
```

