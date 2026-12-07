# baseline: mode 3 on darwin/arm64 against gate G14

Result: **PASS**. Scenario `baseline`, one of the design §6 scenarios; checks below are the evidence.

| Field | Value |
|---|---|
| Date | 2026-11-04 |
| Commit | `a3df2474` (branch cli); script `host/scripts/validate-tun-darwin.sh` sha256 `f902bc233ff3ed6e7f5d450bf40f3db1ebfd62712bfdde421979bad9acd1c2aa`, scenarios file `host/scripts/validate-tun-darwin-scenarios.sh` sha256 `73ad16c8f28c2be999563394c3a4047c9d562138d8a89c9e86d7c9fe1299fb8f`, tracked files had uncommitted changes when it ran |
| Manifest digest | capture core sing-box 1.13.13, sha256 `b6056a1fa50e3abbe4d1c6bb85687396c6faf5c3d42f347e760191a5b218751d`, installed at `/Library/Application Support/noctis-dev/sing-box` (root:wheel 755) and passed as `--capture-digest` |
| Binaries | noctis `f90167b6ddaf23a2`, noctis-broker `a599dc815e335ef2` (first 16 hex of sha256, built from the commit above) |
| OS / arch | macOS 27.0.1 build 26A434, Darwin/arm64 |
| Bench | Vagrant bento/ubuntu-22.04 arm64 under VMware Fusion; sing-box 1.13.13 shadowsocks on :8388, HTTP origin on :8080 at synthetic 203.0.113.10 / 2001:db8::10 / 10.99.99.10, DNS responder at 1.1.1.1 (all VM loopback aliases) |
| Command | `sudo -n host/scripts/validate-tun-darwin.sh --scenario baseline` |
| Exit code | 0 (the scenario's own; the script exits with it) |
| Safety net | 200 s (deviation from the 120 s default of design §6: this scenario's own waits are longer, and it stays under the 9-minute cap on an invocation) |
| pf after | Disabled, anchor empty |

## Baseline

pf Disabled, stock main ruleset, anchor empty, no broker. Control: with no mode 3 a connection to the origin (203.0.113.10:8080) has no route but the default one, so its SYN leaves on the physical interface and the pcap must show it (otherwise "zero leaks" below would mean nothing).

## Fault

none. This is the control run: protection is raised and then lowered the ordinary way.

## Actual

- PASS: bench VM serves its origin directly at 192.168.47.135:8080
- PASS: control: the pcap sees the origin-bound SYN with no protection (the sensor works)
- PASS: control: pf is Disabled
- PASS: noctis up --system 3 --mode global printed its header (session ready)
- journal phases sampled (every 5 ms; the shorter ones can fall between samples): none preparing filter-up capture-up active 
- PASS: journal: filter-up (protection active) was sampled before active, and the state machine allows no other order
- PASS: protection-active (filter-up) was journalled
- PASS: pf is Enabled and the anchor blocks
- PASS: anchor passes the gateway gid 380
- PASS: anchor blocks inet and inet6
- PASS: anchor's lo0 and utun rules are stateless
- PASS: the origin routes through a utun (utun6)
- PASS: that utun carries the capture's own address 172.19.0.1 (the route's utun is the capture child's)
- capture core pid 25605 runs as:     0   380 /Library/Application Support/noctis-dev/sing-box run -c /Library/Application Support/Noctis/captur
- PASS: capture core runs with uid 0 and egid 380
- Task 8's TODO (bind the utun to the capture child, not to a time window) is closed in code: readiness requires the new utun to carry 172.19.0.1, which the check above confirms on the utun the route uses; lsof cannot name the unit, so the address is the tie
- PASS: the origin answers through the tunnel
- PASS: the origin answers again (fresh connection)
- PASS: traffic reached the proxy: packets to 192.168.47.135:8388 on the bridge
- PASS: from protection-active to now: 0 packets to the origin (203.0.113.10, 2001:db8::10, 10.99.99.10) on any physical or bridge interface
- owner stop to a clean network took 0.3 s
- PASS: pf is Disabled again
- PASS: anchor com.apple/noctis is empty
- PASS: no capture core is left
- PASS: traffic no longer routes through a utun (8.8.8.8 via en0)
- PASS: the journal record is gone after the stop (phase done; the intermediate phases last milliseconds)
- PASS: whole run including the stop: 0 packets to the origin (203.0.113.10, 2001:db8::10, 10.99.99.10) on any physical or bridge interface
- PASS: the main ruleset is identical to the one before the run
- PASS: the DNS configuration (scutil --dns) is identical to the one before the run
- PASS: the broker's DNS entry is gone from the dynamic store

## anchor-rules

```
pass out quick on lo0 all no state
pass out quick on utun6 all no state
pass out quick proto tcp all group = 380 flags S/SA keep state
pass out quick proto udp all group = 380 keep state
pass out quick inet proto udp from any port = 68 to 255.255.255.255 port = 67 keep state
pass out quick inet6 proto udp from any port = 546 to ff02::1:2 port = 547 keep state
pass out quick inet6 proto ipv6-icmp from any to fe80::/10 icmp6-type neighbrsol keep state
pass out quick inet6 proto ipv6-icmp from any to fe80::/10 icmp6-type neighbradv keep state
pass out quick inet6 proto ipv6-icmp from any to fe80::/10 icmp6-type routersol keep state
pass out quick inet6 proto ipv6-icmp from any to ff02::/16 icmp6-type neighbrsol keep state
pass out quick inet6 proto ipv6-icmp from any to ff02::/16 icmp6-type neighbradv keep state
pass out quick inet6 proto ipv6-icmp from any to ff02::/16 icmp6-type routersol keep state
pass out quick inet6 proto ipv6-icmp from any to ff02::16 icmp6-type 143 keep state
pass out quick inet proto igmp from any to 224.0.0.22 keep state allow-opts
pass out quick inet proto udp from any to 224.0.0.251 port = 5353 keep state
pass out quick inet6 proto udp from any to ff02::fb port = 5353 keep state
block return out quick inet all
block return out quick inet6 all
```

## Pcap summary

Captured on: en4 en5 en8 en1 en2 en3 bridge0 en0 vmenet0 bridge100 vmenet1 bridge101 vmenet2 vmenet3 (every en*, bridge* and vmnet* interface present; pf-blocked packets never reach these taps). Leak filter: `dst host 203.0.113.10 or dst host 2001:db8::10 or dst host 10.99.99.10`.

```
bridge0    total=0 origin-filter=0 ss(192.168.47.135:8388)=0 dns(port 53)=0
bridge100  total=124 origin-filter=0 ss(192.168.47.135:8388)=90 dns(port 53)=4
bridge101  total=28 origin-filter=0 ss(192.168.47.135:8388)=0 dns(port 53)=0
en0        total=1233 origin-filter=3 ss(192.168.47.135:8388)=0 dns(port 53)=176
en1        total=0 origin-filter=0 ss(192.168.47.135:8388)=0 dns(port 53)=0
en2        total=0 origin-filter=0 ss(192.168.47.135:8388)=0 dns(port 53)=0
en3        total=0 origin-filter=0 ss(192.168.47.135:8388)=0 dns(port 53)=0
en4        total=0 origin-filter=0 ss(192.168.47.135:8388)=0 dns(port 53)=0
en5        total=0 origin-filter=0 ss(192.168.47.135:8388)=0 dns(port 53)=0
en8        total=0 origin-filter=0 ss(192.168.47.135:8388)=0 dns(port 53)=0
vmenet0    total=28 origin-filter=0 ss(192.168.47.135:8388)=0 dns(port 53)=0
vmenet1    total=28 origin-filter=0 ss(192.168.47.135:8388)=0 dns(port 53)=0
vmenet2    total=28 origin-filter=0 ss(192.168.47.135:8388)=0 dns(port 53)=0
vmenet3    total=123 origin-filter=0 ss(192.168.47.135:8388)=90 dns(port 53)=4
```

## Log: broker.log (redacted)

```
listening on /var/run/noctis/broker.sock, journalling into /Library/Application Support/Noctis, for uids [501]
```

## Log: up.log (redacted)

```
bench · sing-box 1.13.13 · session a1e80a59
  routing: global
  tun: the whole machine is captured and sent through this session; apps need no proxy settings
Ctrl+C stops the core and gives the machine's traffic back.
[sing-box] ERROR[0000] [1927798609 16ms] dns: exchange failed for one.one.one.one. IN HTTPS: EOF
[sing-box] ERROR[0000] [1927798609 16ms] dns: exchange failed for 4-courier.push.apple.com. IN HTTPS: EOF
[sing-box] ERROR[0000] [1927798609 16ms] dns: exchange failed for 8-courier.push.apple.com. IN HTTPS: EOF
[sing-box] ERROR[0000] [1927798609 16ms] dns: exchange failed for _dns.resolver.arpa. IN SVCB: EOF
[sing-box] ERROR[0001] [526007437 6ms] dns: exchange failed for lb._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [526007437 6ms] dns: exchange failed for db._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0001] [526007437 6ms] dns: exchange failed for b._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [526007437 6ms] dns: exchange failed for lb._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0001] [526007437 6ms] dns: exchange failed for lb._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [526007437 6ms] dns: exchange failed for db._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [526007437 6ms] dns: exchange failed for b._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [526007437 6ms] dns: exchange failed for db._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [526007437 6ms] dns: exchange failed for db._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [526007437 6ms] dns: exchange failed for b._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [526007437 6ms] dns: exchange failed for lb._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [526007437 6ms] dns: exchange failed for lb._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [526007437 6ms] dns: exchange failed for b._dns-sd._udp.localdomain. IN PTR: EOF
stopped.
```

