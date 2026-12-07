# router-gw-dns-dhcp: mode 3 on darwin/arm64 against gate G14

Result: **PASS**. Scenario `router-gw-dns-dhcp`, one of the design §6 scenarios; checks below are the evidence.

| Field | Value |
|---|---|
| Date | 2026-11-04 |
| Commit | `c66fb991` (branch cli); script `host/scripts/validate-tun-darwin.sh` sha256 `f902bc233ff3ed6e7f5d450bf40f3db1ebfd62712bfdde421979bad9acd1c2aa`, scenarios file `host/scripts/validate-tun-darwin-scenarios.sh` sha256 `422fbb16aa53f80057ab2cb2d3d5e8c407366c9ff75ad682690df1017d8d5a47`, tracked files had uncommitted changes when it ran |
| Manifest digest | capture core sing-box 1.13.13, sha256 `b6056a1fa50e3abbe4d1c6bb85687396c6faf5c3d42f347e760191a5b218751d`, installed at `/Library/Application Support/noctis-dev/sing-box` (root:wheel 755) and passed as `--capture-digest` |
| Binaries | noctis `a815b189f8491617`, noctis-broker `ed63953d59d93f95` (first 16 hex of sha256, built from the commit above) |
| OS / arch | macOS 27.0.1 build 26A434, Darwin/arm64 |
| Bench | Vagrant bento/ubuntu-22.04 arm64 under VMware Fusion; sing-box 1.13.13 shadowsocks on :8388, HTTP origin on :8080 at synthetic 203.0.113.10 / 2001:db8::10 / 10.99.99.10, DNS responder at 1.1.1.1 (all VM loopback aliases) |
| Command | `sudo -n host/scripts/validate-tun-darwin.sh --scenario router-gw-dns-dhcp` |
| Exit code | 0 (the scenario's own; the script exits with it) |
| Safety net | 240 s (deviation from the 120 s default of design §6: this scenario's own waits are longer, and it stays under the 9-minute cap on an invocation) |
| pf after | Disabled, anchor empty |

## Baseline

The Mac's real default gateway 172.20.10.1 (on en0) is a resolver by DHCP: the manual DNS servers of its network service are cleared (recorded, restored by the safety net) so the list DHCP gave (172.20.10.1) is the system's, and nothing is changed after that: the router's ARP entry is there when the capture starts. tun.lanPolicy=respect-rules. Control, mode 3 off: the gateway answers DNS and the Mac's query packets to 172.20.10.1:53 are seen on en0.

## Fault

mode 3 with the default gateway's own address routed into the capture as the resolver. The gateway's direct dial must still reach the internet through the default gateway (a connection from the gateway's SOCKS to a real address answers, and its packets are seen on en0), DNS must be answered by the capture's hijack, connections through the proxy must work, and no packet may go directly to the origin or to port 53.

## Actual

- PASS: bench VM serves its origin directly at 192.168.47.136:8080
- PASS: the network service of en0 was found (Wi-Fi) and the default gateway is 172.20.10.1
- default gateway 172.20.10.1; original DNS servers of Wi-Fi: 8.8.8.8 192.168.1.1 1.1.1.1 10.1.10.1 
- PASS: the system resolver list is DHCP's and names 172.20.10.1
- system resolvers now: 172.20.10.1 172.20.10.1 
- a system lookup before the start, mode 3 off, took 0.6 s
- PASS: control, mode 3 off: the gateway answers DNS for a real name
- PASS: control, mode 3 off: the pcap sees the Mac's query packets to 172.20.10.1:53 on en0 (the sensor works)
- PASS: control, mode 3 off: a DNS query to 172.20.10.1:53 bound to en0 (as the system resolver's scoped lookups are) is answered
- PASS: the router's ARP entry is there when the capture starts (the scoped lookup of 172.20.10.1 answers LLINFO)
- PASS: mode 3 session ready
- PASS: protection is active (pf Enabled, anchor blocks)
- PASS: the origin answers through the tunnel
- PASS: the system's DNS points at the capture: the first resolver of scutil --dns is 172.19.0.2 (it was: 172.20.10.1 )
- route to 172.20.10.1 while protected: utun6 (gateway 172.19.0.1)
- PASS: the scoped route for 172.20.10.1 (172.20.10.1/32 on en0, ifscope) exists while protected
- PASS: the capture's own host route for 172.20.10.1 is still the one unscoped lookups find (it goes through a utun)
- PASS: the default route is untouched (still via 172.20.10.1 on en0)
- PASS: DNS asked of the gateway is answered by the capture's hijack (a fake address): 198.18.0.9
- the gateway's direct dial to 1.1.1.1:80 answered http 301
- PASS: the gateway's direct dial still goes out through the default gateway (a real address answers through the SOCKS gateway)
- PASS: its packets were seen on en0 itself (the legitimate path of gid 380; counted on en0 alone, not on every tap)
- PASS: by name through the system resolver (the gateway): curl http://u1793772548.origin.bench.test:8080/ answers through the proxy (within 30 s)
- the first lookup by name of the session answered after 0.0 s (the wait allows 30 s, so a stall of mDNSResponder's would show here; docs/validation/2026-11-04-darwin-arm64-n2-first-lookup-stall.md)
- PASS: the origin answers through the tunnel, again
- scoped query to 172.20.10.1:53 on en0 while protected: unanswered
- PASS: a DNS query to 172.20.10.1:53 bound to en0, as a non-gateway process, is not answered by the router while protected (unanswered, or answered by the hijack)
- PASS: traffic reached the proxy through the gateway: packets to 192.168.47.136:8388
- PASS: 0 packets to the origin on any physical or bridge interface while protected
- PASS: 0 port-53 or port-853 packets from the Mac to any resolver, the gateway 172.20.10.1 included, leave directly while protected (tun.lanPolicy=respect-rules)
- PASS: the DHCP-mode DNS configuration after the stop is identical to the one before the start (scutil --dns, the manual servers still cleared; only the reach flags are left out)
- PASS: pf is Disabled again
- PASS: anchor com.apple/noctis is empty
- PASS: no capture core is left
- PASS: traffic no longer routes through a utun (8.8.8.8 via en0)
- PASS: the scoped route for 172.20.10.1 is gone after the restore (the broker removed what it added)
- PASS: no route for 172.20.10.1/32 is left at all (the listing has none)
- PASS: the default route is unchanged (the same 'default' lines of netstat -rn as before)
- PASS: the original DNS servers were put back
- PASS: the main ruleset is identical to the one before the run
- PASS: the DNS configuration (scutil --dns) is identical to the one before the run
- PASS: the broker's DNS entry is gone from the dynamic store

## arp-before

```
   route to: 172.20.10.1
destination: 172.20.10.1
  interface: en0
      flags: <UP,HOST,DONE,LLINFO,WASCLONED,IFSCOPE,IFREF,ROUTER>
 recvpipe  sendpipe  ssthresh  rtt,msec    rttvar  hopcount      mtu     expire
       0         0         0         0         0         0      1500      1144 
```

## Pcap summary

Captured on: en4 en5 en8 en1 en2 en3 bridge0 en0 vmenet0 bridge100 vmenet1 bridge101 vmenet2 vmenet3 (every en*, bridge* and vmnet* interface present; pf-blocked packets never reach these taps). Leak filter: `dst host 203.0.113.10 or dst host 2001:db8::10 or dst host 10.99.99.10`.

```
bridge0    total=0 origin-filter=0 ss(192.168.47.136:8388)=0 dns(port 53)=0
bridge100  total=1018 origin-filter=0 ss(192.168.47.136:8388)=579 dns(port 53)=288
bridge101  total=30 origin-filter=0 ss(192.168.47.136:8388)=0 dns(port 53)=0
en0        total=10015 origin-filter=0 ss(192.168.47.136:8388)=0 dns(port 53)=268
en1        total=0 origin-filter=0 ss(192.168.47.136:8388)=0 dns(port 53)=0
en2        total=0 origin-filter=0 ss(192.168.47.136:8388)=0 dns(port 53)=0
en3        total=0 origin-filter=0 ss(192.168.47.136:8388)=0 dns(port 53)=0
en4        total=0 origin-filter=0 ss(192.168.47.136:8388)=0 dns(port 53)=0
en5        total=0 origin-filter=0 ss(192.168.47.136:8388)=0 dns(port 53)=0
en8        total=0 origin-filter=0 ss(192.168.47.136:8388)=0 dns(port 53)=0
vmenet0    total=31 origin-filter=0 ss(192.168.47.136:8388)=0 dns(port 53)=0
vmenet1    total=30 origin-filter=0 ss(192.168.47.136:8388)=0 dns(port 53)=0
vmenet2    total=30 origin-filter=0 ss(192.168.47.136:8388)=0 dns(port 53)=0
vmenet3    total=1013 origin-filter=0 ss(192.168.47.136:8388)=579 dns(port 53)=288
```

## Log: broker.log (redacted)

```
listening on /var/run/noctis/broker.sock, journalling into /Library/Application Support/Noctis, for uids [501]
```

## Log: up.log (redacted)

```
bench · sing-box 1.13.13 · session d24e0876
  routing: global
  tun: the whole machine is captured and sent through this session; apps need no proxy settings
Ctrl+C stops the core and gives the machine's traffic back.
[sing-box] ERROR[0000] [899262432 9ms] dns: exchange failed for venus-1.web.telegram.org. IN HTTPS: EOF
[sing-box] ERROR[0000] [899262432 9ms] dns: exchange failed for venus.web.telegram.org. IN HTTPS: EOF
[sing-box] ERROR[0001] [2306387253 12ms] dns: exchange failed for lb._dns-sd._udp.0.10.20.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [2306387253 12ms] dns: exchange failed for db._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [2306387253 12ms] dns: exchange failed for lb._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [2306387253 12ms] dns: exchange failed for db._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [2306387253 12ms] dns: exchange failed for lb._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [2306387253 12ms] dns: exchange failed for db._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [2306387253 12ms] dns: exchange failed for lb._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [2306387253 12ms] dns: exchange failed for b._dns-sd._udp.0.10.20.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [2306387253 12ms] dns: exchange failed for b._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [2306387253 12ms] dns: exchange failed for b._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [2306387253 12ms] dns: exchange failed for b._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [2306387253 12ms] dns: exchange failed for db._dns-sd._udp.0.10.20.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0002] [3603566757 9ms] dns: exchange failed for b._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0002] [3603566757 9ms] dns: exchange failed for db._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0002] [3603566757 9ms] dns: exchange failed for db._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0002] [3603566757 9ms] dns: exchange failed for lb._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0002] [3603566757 9ms] dns: exchange failed for db._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0002] [3603566757 9ms] dns: exchange failed for lb._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0002] [3603566757 9ms] dns: exchange failed for b._dns-sd._udp.0.10.20.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0002] [3603566757 9ms] dns: exchange failed for b._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0002] [3603566757 9ms] dns: exchange failed for b._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0002] [3603566757 9ms] dns: exchange failed for lb._dns-sd._udp.0.10.20.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0002] [3603566757 9ms] dns: exchange failed for lb._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0002] [3603566757 9ms] dns: exchange failed for db._dns-sd._udp.0.10.20.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0003] [987256232 12ms] dns: exchange failed for b._dns-sd._udp.0.10.20.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0003] [987256232 12ms] dns: exchange failed for db._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0003] [987256232 12ms] dns: exchange failed for db._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0003] [987256232 12ms] dns: exchange failed for b._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0003] [987256232 12ms] dns: exchange failed for b._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0003] [987256232 12ms] dns: exchange failed for lb._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0003] [987256232 12ms] dns: exchange failed for b._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0003] [987256232 12ms] dns: exchange failed for lb._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0003] [987256232 12ms] dns: exchange failed for db._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0003] [987256232 12ms] dns: exchange failed for lb._dns-sd._udp.0.10.20.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0003] [987256232 12ms] dns: exchange failed for lb._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0003] [987256232 12ms] dns: exchange failed for db._dns-sd._udp.0.10.20.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0004] [2844392225 7ms] dns: exchange failed for 2.10.20.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0005] [3289013617 4ms] dns: exchange failed for db._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0005] [3289013617 4ms] dns: exchange failed for lb._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0005] [3289013617 4ms] dns: exchange failed for b._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0005] [3289013617 4ms] dns: exchange failed for b._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0005] [3289013617 4ms] dns: exchange failed for lb._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0005] [3289013617 4ms] dns: exchange failed for db._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0005] [3289013617 4ms] dns: exchange failed for lb._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0005] [3289013617 4ms] dns: exchange failed for db._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0007] [169165452 8ms] dns: exchange failed for _dns.resolver.arpa. IN SVCB: EOF
[sing-box] ERROR[0007] [3245519299 2ms] dns: exchange failed for pluto.web.telegram.org. IN HTTPS: EOF
[sing-box] ERROR[0007] [1449943361 5ms] dns: exchange failed for 2.10.20.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0007] [1449943361 5ms] dns: exchange failed for b._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0007] [1449943361 5ms] dns: exchange failed for db._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0007] [1449943361 5ms] dns: exchange failed for db._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0007] [1449943361 5ms] dns: exchange failed for lb._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0007] [1449943361 5ms] dns: exchange failed for b._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0007] [1449943361 5ms] dns: exchange failed for lb._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0007] [1449943361 5ms] dns: exchange failed for lb._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0007] [1449943361 5ms] dns: exchange failed for db._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0007] [1449943361 5ms] dns: exchange failed for b._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0008] [1915664256 10ms] dns: exchange failed for pluto.web.telegram.org. IN HTTPS: EOF
[sing-box] ERROR[0008] [1449872569 3ms] dns: exchange failed for db._dns-sd._udp.0.10.20.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0008] [1449872569 3ms] dns: exchange failed for lb._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0008] [1449872569 3ms] dns: exchange failed for db._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0008] [1449872569 3ms] dns: exchange failed for db._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0008] [1449872569 3ms] dns: exchange failed for b._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0008] [1449872569 3ms] dns: exchange failed for 2.10.20.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0008] [1449872569 3ms] dns: exchange failed for b._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0008] [1449872569 3ms] dns: exchange failed for lb._dns-sd._udp.0.10.20.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0008] [1449872569 3ms] dns: exchange failed for lb._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0008] [1449872569 3ms] dns: exchange failed for b._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0008] [1449872569 3ms] dns: exchange failed for db._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0008] [1449872569 3ms] dns: exchange failed for lb._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
stopped.
```

