# dns: mode 3 on darwin/arm64 against gate G14

Result: **PASS**. Scenario `dns`, one of the design §6 scenarios; checks below are the evidence.

| Field | Value |
|---|---|
| Date | 2026-11-04 |
| Commit | `65c92740` (branch cli); script `host/scripts/validate-tun-darwin.sh` sha256 `d6b2b319b20f826aa9f572359a21ec5fdc395cba9d2ebac051ff404a23c0eb59`, scenarios file `host/scripts/validate-tun-darwin-scenarios.sh` sha256 `bc2d5bff858645780bc35fad650d419832ad8fde88ac7c3ff4ee2048ef9a05bf`, tracked files had uncommitted changes when it ran |
| Manifest digest | capture core sing-box 1.13.13, sha256 `b6056a1fa50e3abbe4d1c6bb85687396c6faf5c3d42f347e760191a5b218751d`, installed at `/Library/Application Support/noctis-dev/sing-box` (root:wheel 755) and passed as `--capture-digest` |
| Binaries | noctis `dc2dfc8660530ff2`, noctis-broker `dd08d89ba298548d` (first 16 hex of sha256, built from the commit above) |
| OS / arch | macOS 27.0.1 build 26A434, Darwin/arm64 |
| Bench | Vagrant bento/ubuntu-22.04 arm64 under VMware Fusion; sing-box 1.13.13 shadowsocks on :8388, HTTP origin on :8080 at synthetic 203.0.113.10 / 2001:db8::10 / 10.99.99.10, DNS responder at 1.1.1.1 (all VM loopback aliases) |
| Command | `sudo -n host/scripts/validate-tun-darwin.sh --scenario dns` |
| Exit code | 0 (the scenario's own; the script exits with it) |
| Safety net | 240 s (deviation from the 120 s default of design §6: this scenario's own waits are longer, and it stays under the 9-minute cap on an invocation) |
| pf after | Disabled, anchor empty |

## Baseline

mode 3 active under noctis up --system 3. The VM's dnsmasq answers on 1.1.1.1 (the resolver the capture sends non-A/AAAA queries to, through the upstream) for origin.bench.test and nas.lan.test; names and addresses are synthetic.

## Fault

none: DNS queries over UDP and TCP, to the capture's resolver and to an arbitrary resolver address (203.0.113.53), must be answered by the capture (FakeIP for A/AAAA, the upstream for the rest) and never leave the machine as DNS.

## Actual

- PASS: bench VM serves its origin directly at 192.168.47.134:8080
- PASS: mode 3 session ready
- PASS: protection is active (pf Enabled, anchor blocks)
- PASS: the origin answers through the tunnel
- PASS: the system's DNS points at the capture: the first resolver of scutil --dns is 172.19.0.2 (it was: 8.8.8.8 192.168.1.1 1.1.1.1 10.1.10.1 )
- residual (review N4, ADR 0005): readiness recognises the capture by 172.19.0.1/30, MTU 9000 and fdfe:dcba:9876::1/126; a stock sing-box tun inbound started in the readiness window carries the same values and matches. It fails closed (the anchor passes the wrong utun only, so nothing leaves directly), but the session still reads Active while nothing works; the owner's remedy is Retry or restore.
- dig output, UDP: ;; connection timed out; no servers could be reached ; TCP: ;; communications error to 1.1.1.1#53: end of file 
- PASS: UDP TXT query to 1.1.1.1 reached the session core through the upstream (its log names udp-txt.origin.bench.test)
- TCP TXT query to 1.1.1.1: the capture closed the connection at once (the same DoH failure behind it; the session core logs no line for it): ;; communications error to 1.1.1.1#53: end of file 
- the same TXT queries are not answered here (EOF in the session core's log): its resolver is DoH to the real 1.1.1.1, which the host-only bench cannot stand in for
- DNS to the LAN router 10.50.0.1 (on the connected subnet) is not answered: it is not one of this machine's configured resolvers (172.19.0.2 first), so the capture does not route it, and pf blocks a direct query to it. A resolver that IS configured is routed into the capture; the dns-router scenario proves that with a resolver on the bench's connected subnet.
- the capture's own resolver answered a fresh name in 0.0 s
- PASS: by name through the system resolver: the first lookup of the session, curl http://t1793760654.origin.bench.test:8080/, answers (curl waits at most 5 s; the time is reported below; a fresh name each run)
- the first lookup by name of the session took 0.0 s (a stall of about 20 s was measured only after a DNS configuration change and then a HUP of mDNSResponder, both issued before the start; mDNSResponder's own, see docs/validation/2026-11-04-darwin-arm64-n2-first-lookup-stall.md; the scripts no longer HUP after changing DNS servers)
- the system resolver gave t1793760654.origin.bench.test -> 198.18.0.12; the capture's answer for it carries: ttl 1
- PASS: pf is Disabled again
- PASS: anchor com.apple/noctis is empty
- PASS: no capture core is left
- PASS: traffic no longer routes through a utun (8.8.8.8 via en0)
- the first name lookup after the teardown (the resolver cache was flushed with a HUP) took 0.1 s
- PASS: second session ready
- second session: system resolver says t1793760654.origin.bench.test -> 198.18.0.9; the new capture's own answer is 198.18.0.9
- PASS: second session: the same name still fetches by name (system resolver gave 198.18.0.9, the capture's current mapping is 198.18.0.9)
- PASS: no plaintext of the queried names (origin.bench.test, nas.lan.test) sent by the Mac on any physical or bridge interface (the VM's own lookups are not the Mac's)
- PASS: no outbound DNS packet (port 53) to the resolvers asked (203.0.113.10, 203.0.113.53, 1.1.1.1) while protected (both sessions)
- PASS: 0 port-53 packets from the Mac to any resolver while protected: session 1 [1793760647.727, 1793760654.618]
- PASS: 0 port-53 packets from the Mac to any resolver while protected: session 2 [1793760656.428, 1793760670.200]
- port-53 packets the Mac sent in the unprotected gap between the sessions (ordinary applications resolving normally, and the post-teardown cache flush): 38
- PASS: origin, both sessions (nothing is sent to it directly, even in the gap): 0 packets to the origin (203.0.113.10, 2001:db8::10, 10.99.99.10) on any physical or bridge interface
- PASS: pf is Disabled again
- PASS: anchor com.apple/noctis is empty
- PASS: no capture core is left
- PASS: traffic no longer routes through a utun (8.8.8.8 via en0)
- PASS: the main ruleset is identical to the one before the run
- PASS: the DNS configuration (scutil --dns) is identical to the one before the run
- PASS: the broker's DNS entry is gone from the dynamic store

## port53-session1

```
```

## port53-session2

```
```

## Pcap summary

Captured on: en4 en5 en8 en1 en2 en3 bridge0 en0 vmenet0 bridge100 vmenet1 bridge101 vmenet2 vmenet3 (every en*, bridge* and vmnet* interface present; pf-blocked packets never reach these taps). Leak filter: `dst host 203.0.113.10 or dst host 2001:db8::10 or dst host 10.99.99.10`.

```
bridge0    total=0 origin-filter=0 ss(192.168.47.134:8388)=0 dns(port 53)=0
bridge100  total=773 origin-filter=0 ss(192.168.47.134:8388)=653 dns(port 53)=56
bridge101  total=54 origin-filter=0 ss(192.168.47.134:8388)=0 dns(port 53)=0
en0        total=2305 origin-filter=0 ss(192.168.47.134:8388)=0 dns(port 53)=102
en1        total=0 origin-filter=0 ss(192.168.47.134:8388)=0 dns(port 53)=0
en2        total=0 origin-filter=0 ss(192.168.47.134:8388)=0 dns(port 53)=0
en3        total=0 origin-filter=0 ss(192.168.47.134:8388)=0 dns(port 53)=0
en4        total=0 origin-filter=0 ss(192.168.47.134:8388)=0 dns(port 53)=0
en5        total=0 origin-filter=0 ss(192.168.47.134:8388)=0 dns(port 53)=0
en8        total=0 origin-filter=0 ss(192.168.47.134:8388)=0 dns(port 53)=0
vmenet0    total=54 origin-filter=0 ss(192.168.47.134:8388)=0 dns(port 53)=0
vmenet1    total=54 origin-filter=0 ss(192.168.47.134:8388)=0 dns(port 53)=0
vmenet2    total=54 origin-filter=0 ss(192.168.47.134:8388)=0 dns(port 53)=0
vmenet3    total=772 origin-filter=0 ss(192.168.47.134:8388)=653 dns(port 53)=56
```

## Log: broker.log (redacted)

```
listening on /var/run/noctis/broker.sock, journalling into /Library/Application Support/Noctis, for uids [501]
listening on /var/run/noctis/broker.sock, journalling into /Library/Application Support/Noctis, for uids [501]
```

## Log: up.log (redacted)

```
bench · sing-box 1.13.13 · session 9f7a5d72
  routing: global
  tun: the whole machine is captured and sent through this session; apps need no proxy settings
Ctrl+C stops the core and gives the machine's traffic back.
[sing-box] ERROR[0000] [2088296336 2ms] dns: exchange failed for lb._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0000] [2088296336 2ms] dns: exchange failed for _dns.resolver.arpa. IN SVCB: EOF
[sing-box] ERROR[0000] [2088296336 2ms] dns: exchange failed for db._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0000] [2088296336 2ms] dns: exchange failed for db._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0000] [2088296336 2ms] dns: exchange failed for b._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0000] [2088296336 2ms] dns: exchange failed for db._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0000] [2088296336 2ms] dns: exchange failed for lb._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0000] [2088296336 2ms] dns: exchange failed for b._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0000] [2088296336 2ms] dns: exchange failed for lb._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0000] [2088296336 2ms] dns: exchange failed for db._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0000] [2088296336 2ms] dns: exchange failed for b._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0000] [2088296336 2ms] dns: exchange failed for lb._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0000] [2088296336 2ms] dns: exchange failed for db._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0000] [2088296336 2ms] dns: exchange failed for b._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0000] [2088296336 2ms] dns: exchange failed for b._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0000] [2088296336 2ms] dns: exchange failed for lb._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0000] [20493573 2ms] dns: exchange failed for calendar.google.com. IN HTTPS: EOF
[sing-box] ERROR[0001] [232389880 3ms] dns: exchange failed for db._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0001] [232389880 3ms] dns: exchange failed for b._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [232389880 3ms] dns: exchange failed for b._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0001] [232389880 3ms] dns: exchange failed for lb._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0001] [232389880 3ms] dns: exchange failed for lb._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [232389880 3ms] dns: exchange failed for db._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [232389880 3ms] dns: exchange failed for calendar.google.com. IN HTTPS: EOF
[sing-box] ERROR[0001] [232389880 3ms] dns: exchange failed for db._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [685344557 5ms] dns: exchange failed for db._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0001] [685344557 5ms] dns: exchange failed for lb._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0001] [685344557 5ms] dns: exchange failed for b._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0001] [685344557 5ms] dns: exchange failed for lb._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [685344557 5ms] dns: exchange failed for b._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [685344557 5ms] dns: exchange failed for b._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [685344557 5ms] dns: exchange failed for db._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [685344557 5ms] dns: exchange failed for lb._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [685344557 5ms] dns: exchange failed for db._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [685344557 5ms] dns: exchange failed for lb._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [685344557 5ms] dns: exchange failed for db._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [685344557 5ms] dns: exchange failed for _dns.resolver.arpa. IN SVCB: EOF
[sing-box] ERROR[0001] [685344557 5ms] dns: exchange failed for lb._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [685344557 5ms] dns: exchange failed for db._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [685344557 5ms] dns: exchange failed for b._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [3934030824 2ms] dns: exchange failed for 10-courier.push.apple.com. IN HTTPS: EOF
[sing-box] ERROR[0002] [1429255174 1ms] dns: exchange failed for db._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0002] [1429255174 2ms] dns: exchange failed for db._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0002] [1429255174 1ms] dns: exchange failed for b._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0002] [1429255174 2ms] dns: exchange failed for db._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0002] [1429255174 2ms] dns: exchange failed for db._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0002] [1429255174 2ms] dns: exchange failed for db._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0002] [1429255174 2ms] dns: exchange failed for lb._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0002] [1429255174 2ms] dns: exchange failed for lb._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0002] [1429255174 2ms] dns: exchange failed for lb._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0002] [1429255174 2ms] dns: exchange failed for b._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0002] [1429255174 2ms] dns: exchange failed for b._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0002] [1429255174 2ms] dns: exchange failed for b._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0002] [1429255174 1ms] dns: exchange failed for b._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0002] [1429255174 2ms] dns: exchange failed for lb._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0002] [1429255174 2ms] dns: exchange failed for lb._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0003] [2364670083 1ms] dns: exchange failed for lb._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0003] [2364670083 1ms] dns: exchange failed for db._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0003] [2364670083 1ms] dns: exchange failed for lb._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0003] [2364670083 1ms] dns: exchange failed for b._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0003] [2364670083 1ms] dns: exchange failed for b._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0003] [2364670083 1ms] dns: exchange failed for db._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0003] [2364670083 1ms] dns: exchange failed for db._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0003] [2364670083 1ms] dns: exchange failed for b._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0003] [3627770237 3ms] dns: exchange failed for b._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0003] [3627770237 3ms] dns: exchange failed for b._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0003] [3627770237 3ms] dns: exchange failed for db._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0003] [3627770237 3ms] dns: exchange failed for db._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0003] [3627770237 3ms] dns: exchange failed for lb._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0003] [3627770237 3ms] dns: exchange failed for lb._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0003] [3627770237 4ms] dns: exchange failed for db._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0003] [3627770237 3ms] dns: exchange failed for lb._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0003] [3627770237 4ms] dns: exchange failed for db._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0003] [3627770237 4ms] dns: exchange failed for lb._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0003] [3627770237 4ms] dns: exchange failed for lb._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0003] [3627770237 4ms] dns: exchange failed for db._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0003] [3627770237 4ms] dns: exchange failed for b._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0003] [3627770237 3ms] dns: exchange failed for b._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0003] [3627770237 3ms] dns: exchange failed for b._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0004] [2944852433 1ms] dns: exchange failed for b._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0004] [2944852433 1ms] dns: exchange failed for b._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0004] [2944852433 1ms] dns: exchange failed for lb._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0004] [2944852433 1ms] dns: exchange failed for b._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0004] [2944852433 1ms] dns: exchange failed for lb._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0004] [2944852433 1ms] dns: exchange failed for db._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0004] [2944852433 1ms] dns: exchange failed for db._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0004] [2944852433 1ms] dns: exchange failed for db._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0004] [4087642674 1ms] dns: exchange failed for b._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0004] [4087642674 1ms] dns: exchange failed for lb._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0004] [4087642674 1ms] dns: exchange failed for db._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0004] [4087642674 1ms] dns: exchange failed for lb._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0004] [4087642674 1ms] dns: exchange failed for lb._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0004] [4087642674 1ms] dns: exchange failed for db._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0004] [4087642674 1ms] dns: exchange failed for lb._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0004] [4087642674 1ms] dns: exchange failed for db._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0004] [4087642674 1ms] dns: exchange failed for b._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0004] [4087642674 1ms] dns: exchange failed for db._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0004] [4087642674 1ms] dns: exchange failed for lb._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0004] [4087642674 1ms] dns: exchange failed for b._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0004] [4087642674 1ms] dns: exchange failed for db._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0004] [4087642674 1ms] dns: exchange failed for b._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0005] [4129401325 2ms] dns: exchange failed for db._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0005] [4129401325 2ms] dns: exchange failed for lb._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0005] [4129401325 2ms] dns: exchange failed for lb._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0005] [4129401325 2ms] dns: exchange failed for lb._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0005] [4129401325 2ms] dns: exchange failed for b._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0005] [4129401325 2ms] dns: exchange failed for lb._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0005] [4129401325 2ms] dns: exchange failed for b._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0005] [4129401325 2ms] dns: exchange failed for db._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0005] [4129401325 2ms] dns: exchange failed for db._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0005] [4129401325 2ms] dns: exchange failed for lb._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0005] [4129401325 2ms] dns: exchange failed for b._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0005] [4129401325 2ms] dns: exchange failed for db._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0005] [4129401325 2ms] dns: exchange failed for b._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0005] [4129401325 2ms] dns: exchange failed for b._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0005] [4129401325 2ms] dns: exchange failed for db._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
```

## Log: up-session1.log (redacted)

```
bench · sing-box 1.13.13 · session 1e0c7f8c
  routing: global
  tun: the whole machine is captured and sent through this session; apps need no proxy settings
Ctrl+C stops the core and gives the machine's traffic back.
[sing-box] ERROR[0000] [1917147813 14ms] dns: exchange failed for udp-txt.origin.bench.test. IN TXT: EOF
[sing-box] ERROR[0000] [2868511677 2ms] dns: exchange failed for lb._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0000] [2868511677 2ms] dns: exchange failed for b._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0000] [2868511677 2ms] dns: exchange failed for db._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0000] [2868511677 2ms] dns: exchange failed for b._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0000] [2868511677 2ms] dns: exchange failed for lb._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0000] [2868511677 2ms] dns: exchange failed for b._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0000] [2868511677 2ms] dns: exchange failed for lb._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0000] [2868511677 2ms] dns: exchange failed for lb._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0000] [2868511677 2ms] dns: exchange failed for lb._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0000] [2868511677 2ms] dns: exchange failed for b._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0000] [2868511677 2ms] dns: exchange failed for db._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0000] [2868511677 2ms] dns: exchange failed for db._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0000] [2868511677 2ms] dns: exchange failed for _dns.resolver.arpa. IN SVCB: EOF
[sing-box] ERROR[0000] [2868511677 2ms] dns: exchange failed for db._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0003] [241899002 2ms] dns: exchange failed for b._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0003] [241899002 2ms] dns: exchange failed for b._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0003] [241899002 2ms] dns: exchange failed for _dns.resolver.arpa. IN SVCB: EOF
[sing-box] ERROR[0003] [241899002 2ms] dns: exchange failed for db._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0003] [241899002 2ms] dns: exchange failed for lb._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0003] [241899002 2ms] dns: exchange failed for db._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0003] [241899002 2ms] dns: exchange failed for b._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0003] [241899002 2ms] dns: exchange failed for lb._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0003] [241899002 2ms] dns: exchange failed for lb._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0003] [241899002 2ms] dns: exchange failed for b._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0003] [241899002 2ms] dns: exchange failed for lb._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0003] [241899002 2ms] dns: exchange failed for db._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0003] [241899002 2ms] dns: exchange failed for lb._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0003] [241899002 2ms] dns: exchange failed for db._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0004] [2132687360 1ms] dns: exchange failed for venus.web.telegram.org. IN HTTPS: EOF
[sing-box] ERROR[0004] [2494644590 2ms] dns: exchange failed for db._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0004] [2494644590 2ms] dns: exchange failed for lb._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0004] [2494644590 2ms] dns: exchange failed for lb._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0004] [2494644590 2ms] dns: exchange failed for lb._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0004] [2494644590 2ms] dns: exchange failed for db._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0004] [2494644590 2ms] dns: exchange failed for lb._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0004] [2494644590 2ms] dns: exchange failed for b._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0004] [2494644590 2ms] dns: exchange failed for b._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0004] [2494644590 2ms] dns: exchange failed for b._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0004] [2494644590 2ms] dns: exchange failed for b._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0004] [2494644590 2ms] dns: exchange failed for db._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0004] [2494644590 2ms] dns: exchange failed for db._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0005] [3256805790 3ms] dns: exchange failed for venus.web.telegram.org. IN HTTPS: EOF
[sing-box] ERROR[0005] [2017203303 2ms] dns: exchange failed for lb._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0005] [2017203303 2ms] dns: exchange failed for lb._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0005] [2017203303 2ms] dns: exchange failed for b._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0005] [2017203303 2ms] dns: exchange failed for b._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0005] [2017203303 2ms] dns: exchange failed for b._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0005] [2017203303 2ms] dns: exchange failed for b._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0005] [2017203303 2ms] dns: exchange failed for db._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0005] [2017203303 2ms] dns: exchange failed for lb._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0005] [2017203303 2ms] dns: exchange failed for db._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0005] [2017203303 2ms] dns: exchange failed for lb._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0005] [2017203303 2ms] dns: exchange failed for db._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0005] [2017203303 2ms] dns: exchange failed for db._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0005] [2017203303 2ms] dns: exchange failed for lb._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
stopped.
```

