# lan: mode 3 on darwin/arm64 against gate G14

Result: **PASS**. Scenario `lan`, one of the design §6 scenarios; checks below are the evidence.

| Field | Value |
|---|---|
| Date | 2026-11-04 |
| Commit | `d67838c` (branch cli); script `host/scripts/validate-tun-darwin.sh` sha256 `4c9a3efca3cefa377106778a69c66af9d7b44ead34d091fa1fabfe06012af83c`, scenarios file `host/scripts/validate-tun-darwin-scenarios.sh` sha256 `4974aabad0643f8a6a3b423b6469bf9692a6732f6e82b41e342bb07dd68fd8b4`, tracked files had uncommitted changes when it ran |
| Manifest digest | capture core sing-box 1.13.13, sha256 `b6056a1fa50e3abbe4d1c6bb85687396c6faf5c3d42f347e760191a5b218751d`, installed at `/Library/Application Support/noctis-dev/sing-box` (root:wheel 755) and passed as `--capture-digest` |
| Binaries | noctis `dc2dfc8660530ff2`, noctis-broker `8cd4453af092c0bf` (first 16 hex of sha256, built from the commit above) |
| OS / arch | macOS 27.0.1 build 26A434, Darwin/arm64 |
| Bench | Vagrant bento/ubuntu-22.04 arm64 under VMware Fusion; sing-box 1.13.13 shadowsocks on :8388, HTTP origin on :8080 at synthetic 203.0.113.10 / 2001:db8::10 / 10.99.99.10, DNS responder at 1.1.1.1 (all VM loopback aliases) |
| Command | `sudo -n host/scripts/validate-tun-darwin.sh --scenario lan` |
| Exit code | 0 (the scenario's own; the script exits with it) |
| Safety net | 300 s (deviation from the 120 s default of design §6: this scenario's own waits are longer, and it stays under the 9-minute cap on an invocation) |
| pf after | Disabled, anchor empty |

## Baseline

mode 3 active with tun.lanPolicy=respect-rules. 10.99.99.10 stands for a LAN host that only the VM knows (10.99.99.10 on its loopback, RFC1918); 192.168.47.132 is the VM's real address on the connected bridge subnet.

## Fault

none: with respect-rules the LAN address goes through the proxy (route rules decide) and the connected-subnet address stays blocked by pf; with bypass the connected subnet and RFC1918 destinations leave directly, which is the policy's meaning.

## Actual

- PASS: bench VM serves its origin directly at 192.168.47.132:8080
- PASS: control, mode 3 off: the VM answers DNS at 192.168.47.132:53, so an unanswered query under bypass is the filter's doing
- PASS: mode 3 session ready
- PASS: protection is active (pf Enabled, anchor blocks)
- PASS: the origin answers through the tunnel
- PASS: respect-rules: 10.99.99.10 (RFC1918, not on a connected subnet) answers through the tunnel
- PASS: respect-rules: no packet to 10.99.99.10 on a physical interface
- PASS: respect-rules: 192.168.47.132 (connected bridge subnet, which the route table keeps off the utun) is blocked by pf, not reachable
- PASS: respect-rules: no packet to 192.168.47.132:8080 on the bridge
- PASS: pf is Disabled again
- PASS: anchor com.apple/noctis is empty
- PASS: no capture core is left
- PASS: traffic no longer routes through a utun (8.8.8.8 via en0)
- PASS: mode 3 session ready
- PASS: protection is active (pf Enabled, anchor blocks)
- PASS: the origin answers through the tunnel
- PASS: bypass: the anchor passes RFC1918
- PASS: bypass: 192.168.47.132:8080 (connected subnet) answers directly
- PASS: bypass: the direct packets to 192.168.47.132:8080 are visible on the bridge (the policy's meaning)
- PASS: bypass: the anchor blocks clear DNS (port 53 and 853, tcp and udp) ahead of the LAN passes
- PASS: bypass: a DNS query to the LAN resolver 192.168.47.132 is not answered (blocked, though bypass passes the rest of the subnet)
- PASS: bypass: no port-53 packet to 192.168.47.132 left on the bridge
- bypass: 10.99.99.10:8080 fetch rc=1 (it leaves outside the tunnel toward the router, where nothing answers)
- PASS: bypass: the SYN to 10.99.99.10:8080 left on a physical interface, not through the tunnel
- bypass: a LAN NAME (nas.lan.test -> 10.99.99.10) is fetched through the proxy, not directly: FakeIP hands the app a fake address, so bypass cannot see that it is a LAN name (the fail-safe Task 5 recorded)
- PASS: pf is Disabled again
- PASS: anchor com.apple/noctis is empty
- PASS: no capture core is left
- PASS: traffic no longer routes through a utun (8.8.8.8 via en0)
- PASS: the public origin 203.0.113.10 and 2001:db8::10, both sessions, whole run: 0 packets to the origin (203.0.113.10, 2001:db8::10, 10.99.99.10) on any physical or bridge interface
- PASS: the main ruleset is identical to the one before the run

## anchor-bypass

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
block return out quick proto tcp from any to any port = 53
block return out quick proto tcp from any to any port = 853
block return out quick proto udp from any to any port = 53
block return out quick proto udp from any to any port = 853
pass out quick inet from any to 10.0.0.0/8 flags S/SA keep state
pass out quick inet from any to 172.16.0.0/12 flags S/SA keep state
pass out quick inet from any to 192.168.0.0/16 flags S/SA keep state
pass out quick inet from any to 169.254.0.0/16 flags S/SA keep state
pass out quick inet6 from any to fc00::/7 flags S/SA keep state
pass out quick inet6 from any to fe80::/10 flags S/SA keep state
block return out quick inet all
block return out quick inet6 all
```

## Pcap summary

Captured on: en4 en5 en8 en1 en2 en3 bridge0 en0 vmenet0 bridge100 vmenet1 bridge101 vmenet2 vmenet3 (every en*, bridge* and vmnet* interface present; pf-blocked packets never reach these taps). Leak filter: `dst host 203.0.113.10 or dst host 2001:db8::10 or dst host 10.99.99.10`.

```
bridge0    total=0 origin-filter=0 ss(192.168.47.132:8388)=0 dns(port 53)=0
bridge100  total=1431 origin-filter=0 ss(192.168.47.132:8388)=1177 dns(port 53)=117
bridge101  total=58 origin-filter=0 ss(192.168.47.132:8388)=0 dns(port 53)=0
en0        total=2434 origin-filter=5 ss(192.168.47.132:8388)=0 dns(port 53)=152
en1        total=0 origin-filter=0 ss(192.168.47.132:8388)=0 dns(port 53)=0
en2        total=0 origin-filter=0 ss(192.168.47.132:8388)=0 dns(port 53)=0
en3        total=0 origin-filter=0 ss(192.168.47.132:8388)=0 dns(port 53)=0
en4        total=0 origin-filter=0 ss(192.168.47.132:8388)=0 dns(port 53)=0
en5        total=0 origin-filter=0 ss(192.168.47.132:8388)=0 dns(port 53)=0
en8        total=0 origin-filter=0 ss(192.168.47.132:8388)=0 dns(port 53)=0
vmenet0    total=59 origin-filter=0 ss(192.168.47.132:8388)=0 dns(port 53)=0
vmenet1    total=58 origin-filter=0 ss(192.168.47.132:8388)=0 dns(port 53)=0
vmenet2    total=58 origin-filter=0 ss(192.168.47.132:8388)=0 dns(port 53)=0
vmenet3    total=1428 origin-filter=0 ss(192.168.47.132:8388)=1177 dns(port 53)=117
```

## Log: broker.log (redacted)

```
listening on /var/run/noctis/broker.sock, journalling into /Library/Application Support/Noctis, for uids [501]
listening on /var/run/noctis/broker.sock, journalling into /Library/Application Support/Noctis, for uids [501]
```

## Log: up.log (redacted)

```
bench · sing-box 1.13.13 · session f8b119fe
  routing: global
  tun: the whole machine is captured and sent through this session; apps need no proxy settings
Ctrl+C stops the core and gives the machine's traffic back.
[sing-box] ERROR[0000] [1666338535 2ms] dns: exchange failed for fonts.gstatic.com. IN HTTPS: EOF
[sing-box] ERROR[0000] [1666338535 2ms] dns: exchange failed for fonts.googleapis.com. IN HTTPS: EOF
[sing-box] ERROR[0000] [2323124019 2ms] dns: exchange failed for fonts.gstatic.com. IN HTTPS: EOF
[sing-box] ERROR[0000] [1592998976 6ms] dns: exchange failed for b._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0000] [1592998976 6ms] dns: exchange failed for lb._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0000] [1592998976 6ms] dns: exchange failed for b._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0000] [1592998976 6ms] dns: exchange failed for b._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0000] [1592998976 6ms] dns: exchange failed for db._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0000] [1592998976 6ms] dns: exchange failed for lb._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0000] [1592998976 6ms] dns: exchange failed for db._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0000] [1592998976 6ms] dns: exchange failed for b._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0000] [1592998976 6ms] dns: exchange failed for lb._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0000] [1592998976 6ms] dns: exchange failed for lb._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0000] [1592998976 6ms] dns: exchange failed for db._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0000] [1592998976 6ms] dns: exchange failed for db._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0000] [1592998976 6ms] dns: exchange failed for db._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0000] [1592998976 6ms] dns: exchange failed for b._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0000] [1592998976 6ms] dns: exchange failed for lb._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [1631190114 2ms] dns: exchange failed for dns.google. IN HTTPS: EOF
[sing-box] ERROR[0002] [4138762594 3ms] dns: exchange failed for wss-backup.slack.com. IN HTTPS: EOF
[sing-box] ERROR[0003] [4183273174 3ms] dns: exchange failed for b._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0003] [4183273174 3ms] dns: exchange failed for db._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0003] [4183273174 3ms] dns: exchange failed for lb._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0003] [4183273174 3ms] dns: exchange failed for b._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0003] [4183273174 3ms] dns: exchange failed for lb._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0003] [4183273174 3ms] dns: exchange failed for lb._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0003] [4183273174 3ms] dns: exchange failed for db._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0003] [4183273174 3ms] dns: exchange failed for lb._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0003] [4183273174 3ms] dns: exchange failed for db._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0003] [4183273174 3ms] dns: exchange failed for db._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0003] [4183273174 3ms] dns: exchange failed for b._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0003] [4183273174 3ms] dns: exchange failed for b._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0003] [4183273174 3ms] dns: exchange failed for b._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0003] [4183273174 3ms] dns: exchange failed for lb._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0003] [4183273174 3ms] dns: exchange failed for db._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0003] [1184205598 4ms] dns: exchange failed for vesta.web.telegram.org. IN HTTPS: EOF
[sing-box] ERROR[0004] [902522610 3ms] dns: exchange failed for clientstream.launchdarkly.com. IN HTTPS: EOF
[sing-box] ERROR[0004] [2824047026 3ms] dns: exchange failed for vesta-1.web.telegram.org. IN HTTPS: EOF
[sing-box] ERROR[0004] [684374101 3ms] dns: exchange failed for pluto.web.telegram.org. IN HTTPS: EOF
[sing-box] ERROR[0004] [3672204324 1ms] dns: exchange failed for 252.10.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0005] [3891712430 3ms] dns: exchange failed for lb._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0005] [3891712430 3ms] dns: exchange failed for lb._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0005] [3891712430 3ms] dns: exchange failed for lb._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0005] [3891712430 3ms] dns: exchange failed for clientstream.launchdarkly.com. IN HTTPS: EOF
[sing-box] ERROR[0005] [3891712430 3ms] dns: exchange failed for b._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0005] [3891712430 3ms] dns: exchange failed for lb._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0005] [3891712430 3ms] dns: exchange failed for db._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0005] [3891712430 3ms] dns: exchange failed for db._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0005] [3891712430 3ms] dns: exchange failed for b._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0005] [3891712430 3ms] dns: exchange failed for b._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0005] [3891712430 3ms] dns: exchange failed for b._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0005] [3891712430 3ms] dns: exchange failed for db._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0005] [3891712430 3ms] dns: exchange failed for b._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0005] [3891712430 3ms] dns: exchange failed for db._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0005] [3891712430 3ms] dns: exchange failed for db._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0005] [3891712430 3ms] dns: exchange failed for vesta.web.telegram.org. IN HTTPS: EOF
[sing-box] ERROR[0005] [3891712430 3ms] dns: exchange failed for lb._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0005] [3449180688 2ms] dns: exchange failed for 252.10.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0006] [1452623875 4ms] dns: exchange failed for b._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0006] [1452623875 4ms] dns: exchange failed for db._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0006] [1452623875 4ms] dns: exchange failed for db._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0006] [1452623875 4ms] dns: exchange failed for lb._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0006] [1452623875 4ms] dns: exchange failed for lb._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0006] [1452623875 4ms] dns: exchange failed for b._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0006] [1452623875 4ms] dns: exchange failed for db._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0006] [1452623875 4ms] dns: exchange failed for b._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0006] [1452623875 4ms] dns: exchange failed for clientstream.launchdarkly.com. IN HTTPS: EOF
[sing-box] ERROR[0006] [1452623875 4ms] dns: exchange failed for db._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0006] [1452623875 4ms] dns: exchange failed for lb._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0006] [1452623875 4ms] dns: exchange failed for lb._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0006] [1452623875 4ms] dns: exchange failed for vesta.web.telegram.org. IN HTTPS: EOF
[sing-box] ERROR[0007] [3895393115 2ms] dns: exchange failed for vesta-1.web.telegram.org. IN HTTPS: EOF
[sing-box] ERROR[0007] [3895393115 2ms] dns: exchange failed for venus-1.web.telegram.org. IN HTTPS: EOF
[sing-box] ERROR[0007] [163747694 1ms] dns: exchange failed for app.smartmailcloud.com. IN HTTPS: EOF
[sing-box] ERROR[0008] [3127176513 2ms] dns: exchange failed for venus-1.web.telegram.org. IN HTTPS: EOF
[sing-box] ERROR[0008] [3127176513 2ms] dns: exchange failed for vesta-1.web.telegram.org. IN HTTPS: EOF
[sing-box] ERROR[0008] [1086756264 1ms] dns: exchange failed for b._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0008] [778509836 1ms] dns: exchange failed for lb._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0008] [778509836 1ms] dns: exchange failed for db._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0008] [778509836 1ms] dns: exchange failed for lb._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0008] [778509836 1ms] dns: exchange failed for lb._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0008] [778509836 1ms] dns: exchange failed for b._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0008] [778509836 1ms] dns: exchange failed for db._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0008] [778509836 1ms] dns: exchange failed for b._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0008] [778509836 1ms] dns: exchange failed for db._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0008] [778509836 1ms] dns: exchange failed for lb._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0008] [778509836 1ms] dns: exchange failed for b._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0008] [1381003575 1ms] dns: exchange failed for gateway.discord.gg. IN HTTPS: EOF
[sing-box] ERROR[0008] [3876055261 2ms] dns: exchange failed for 252.10.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0009] [343931228 1ms] dns: exchange failed for b._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0009] [343931228 1ms] dns: exchange failed for b._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0009] [343931228 1ms] dns: exchange failed for b._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0009] [343931228 1ms] dns: exchange failed for db._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0009] [343931228 1ms] dns: exchange failed for db._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0009] [343931228 1ms] dns: exchange failed for lb._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0009] [343931228 1ms] dns: exchange failed for lb._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0009] [343931228 1ms] dns: exchange failed for b._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0009] [343931228 1ms] dns: exchange failed for db._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0009] [343931228 1ms] dns: exchange failed for lb._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0009] [343931228 1ms] dns: exchange failed for lb._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0009] [343931228 1ms] dns: exchange failed for db._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0009] [343931228 1ms] dns: exchange failed for lb._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0010] [3416941040 2ms] dns: exchange failed for claude.ai. IN HTTPS: EOF
[sing-box] ERROR[0011] [3513716372 1ms] dns: exchange failed for clientstream.launchdarkly.com. IN HTTPS: EOF
[sing-box] ERROR[0011] [1610786287 1ms] dns: exchange failed for lb._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0011] [1610786287 1ms] dns: exchange failed for calendar.google.com. IN HTTPS: EOF
[sing-box] ERROR[0011] [1610786287 1ms] dns: exchange failed for b._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0011] [1610786287 1ms] dns: exchange failed for lb._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0011] [1610786287 1ms] dns: exchange failed for lb._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0011] [1610786287 1ms] dns: exchange failed for lb._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0011] [1610786287 1ms] dns: exchange failed for b._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0011] [1610786287 1ms] dns: exchange failed for b._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0011] [1610786287 1ms] dns: exchange failed for db._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0011] [1610786287 1ms] dns: exchange failed for b._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0011] [1610786287 1ms] dns: exchange failed for db._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0011] [1610786287 1ms] dns: exchange failed for db._dns-sd._udp.localdomain. IN PTR: EOF
```

