# browser: mode 3 on darwin/arm64 against gate G14

Result: **PASS**. Scenario `browser`, one of the design §6 scenarios; checks below are the evidence.

| Field | Value |
|---|---|
| Date | 2026-11-04 |
| Commit | `1f0076d` (branch cli); script `host/scripts/validate-tun-darwin.sh` sha256 `4c9a3efca3cefa377106778a69c66af9d7b44ead34d091fa1fabfe06012af83c`, scenarios file `host/scripts/validate-tun-darwin-scenarios.sh` sha256 `ad21a545be6755ff027cb5c55c1a209d8b635905693e7a6ecf51772b110b198a`, tracked files had uncommitted changes when it ran |
| Manifest digest | capture core sing-box 1.13.13, sha256 `b6056a1fa50e3abbe4d1c6bb85687396c6faf5c3d42f347e760191a5b218751d`, installed at `/Library/Application Support/noctis-dev/sing-box` (root:wheel 755) and passed as `--capture-digest` |
| Binaries | noctis `dc2dfc8660530ff2`, noctis-broker `51d9b03cd9520577` (first 16 hex of sha256, built from the commit above) |
| OS / arch | macOS 27.0.1 build 26A434, Darwin/arm64 |
| Bench | Vagrant bento/ubuntu-22.04 arm64 under VMware Fusion; sing-box 1.13.13 shadowsocks on :8388, HTTP origin on :8080 at synthetic 203.0.113.10 / 2001:db8::10 / 10.99.99.10, DNS responder at 1.1.1.1 (all VM loopback aliases) |
| Command | `sudo -n host/scripts/validate-tun-darwin.sh --scenario browser` |
| Exit code | 0 (the scenario's own; the script exits with it) |
| Safety net | 420 s (deviation from the 120 s default of design §6: this scenario's own waits are longer, and it stays under the 9-minute cap on an invocation) |
| pf after | Disabled, anchor empty |

## Baseline

The extension stand-in (nmdrive.py over native messaging) starts noctis-host and a browser core (sing-box, xray, mihomo in turn) bound to nothing, as with no mode 3: its SOCKS port fetches the origin through the shadowsocks proxy directly.

## Fault

mode 3 is raised under the running browser core. The helper's watch must restart the core through the broker's gateway (the helper says so in its events); it must keep working with zero packets to the origin on physical interfaces; when mode 3 ends it must go back to dialling directly.

## Actual

- PASS: bench VM serves its origin directly at 192.168.47.131:8080
- PASS: sing-box: helper and core started (socks port 60570)
- PASS: sing-box: baseline fetch through the browser core with no mode 3
- PASS: sing-box: mode 3 session ready
- PASS: sing-box: the browser core follows mode 3 and still fetches (within 40 s)
- sing-box: mode 3 ready to the first fetch through the browser core: 4.4 s
- PASS: sing-box: the helper restarted the core through the broker's gateway (its event says so)
- PASS: sing-box: a second fetch
- PASS: sing-box: traffic reached the proxy through the gateway: packets to 192.168.47.131:8388
- PASS: sing-box: after mode 3 ends the helper says the capture is gone and restarts the core
- PASS: sing-box: after mode 3 ends the browser core still fetches (direct again)
- sing-box: end of mode 3 to the first direct fetch: 0.0 s
- PASS: pf is Disabled again
- PASS: anchor com.apple/noctis is empty
- PASS: no capture core is left
- PASS: traffic no longer routes through a utun (8.8.8.8 via en0)
- PASS: xray: helper and core started (socks port 60849)
- PASS: xray: baseline fetch through the browser core with no mode 3
- PASS: xray: mode 3 session ready
- PASS: xray: the browser core follows mode 3 and still fetches (within 40 s)
- xray: mode 3 ready to the first fetch through the browser core: 4.8 s
- PASS: xray: the helper restarted the core through the broker's gateway (its event says so)
- PASS: xray: a second fetch
- PASS: xray: traffic reached the proxy through the gateway: packets to 192.168.47.131:8388
- PASS: xray: after mode 3 ends the helper says the capture is gone and restarts the core
- PASS: xray: after mode 3 ends the browser core still fetches (direct again)
- xray: end of mode 3 to the first direct fetch: 0.1 s
- PASS: pf is Disabled again
- PASS: anchor com.apple/noctis is empty
- PASS: no capture core is left
- PASS: traffic no longer routes through a utun (8.8.8.8 via en0)
- PASS: mihomo: helper and core started (socks port 61016)
- PASS: mihomo: baseline fetch through the browser core with no mode 3
- PASS: mihomo: mode 3 session ready
- PASS: mihomo: the browser core follows mode 3 and still fetches (within 40 s)
- mihomo: mode 3 ready to the first fetch through the browser core: 4.6 s
- PASS: mihomo: the helper restarted the core through the broker's gateway (its event says so)
- PASS: mihomo: a second fetch
- PASS: mihomo: traffic reached the proxy through the gateway: packets to 192.168.47.131:8388
- PASS: mihomo: after mode 3 ends the helper says the capture is gone and restarts the core
- PASS: mihomo: after mode 3 ends the browser core still fetches (direct again)
- mihomo: end of mode 3 to the first direct fetch: 0.0 s
- PASS: pf is Disabled again
- PASS: anchor com.apple/noctis is empty
- PASS: no capture core is left
- PASS: traffic no longer routes through a utun (8.8.8.8 via en0)
- PASS: origin, all three browser cores through every mode-3 session: 0 packets to the origin (203.0.113.10, 2001:db8::10, 10.99.99.10) on any physical or bridge interface
- PASS: the main ruleset is identical to the one before the run

## helper-mihomo

```
<- {"event": "log", "payload": {"line": "mode 3: the capture is active; restarting the core on port 61016", "stream": "helper"}, "type": "event"}
<- {"event": "log", "payload": {"line": "mode 3: dialling through the broker's gateway (capture generation 2)", "stream": "helper"}, "type": "event"}
<- {"event": "log", "payload": {"line": "mode 3: no capture is up; restarting the core on port 61016", "stream": "helper"}, "type": "event"}
```

## helper-sing-box

```
<- {"event": "log", "payload": {"line": "mode 3: the capture is active; restarting the core on port 60570", "stream": "helper"}, "type": "event"}
<- {"event": "log", "payload": {"line": "mode 3: dialling through the broker's gateway (capture generation 2)", "stream": "helper"}, "type": "event"}
<- {"event": "log", "payload": {"line": "mode 3: no capture is up; restarting the core on port 60570", "stream": "helper"}, "type": "event"}
```

## helper-xray

```
<- {"event": "log", "payload": {"line": "mode 3: the capture is active; restarting the core on port 60849", "stream": "helper"}, "type": "event"}
<- {"event": "log", "payload": {"line": "mode 3: dialling through the broker's gateway (capture generation 2)", "stream": "helper"}, "type": "event"}
<- {"event": "log", "payload": {"line": "mode 3: no capture is up; restarting the core on port 60849", "stream": "helper"}, "type": "event"}
```

## Pcap summary

Captured on: en4 en5 en8 en1 en2 en3 bridge0 en0 vmenet0 bridge100 vmenet1 bridge101 vmenet2 vmenet3 (every en*, bridge* and vmnet* interface present; pf-blocked packets never reach these taps). Leak filter: `dst host 203.0.113.10 or dst host 2001:db8::10 or dst host 10.99.99.10`.

```
bridge0    total=0 origin-filter=0 ss(192.168.47.131:8388)=0 dns(port 53)=0
bridge100  total=1245 origin-filter=0 ss(192.168.47.131:8388)=959 dns(port 53)=148
bridge101  total=88 origin-filter=0 ss(192.168.47.131:8388)=0 dns(port 53)=0
en0        total=3343 origin-filter=0 ss(192.168.47.131:8388)=0 dns(port 53)=261
en1        total=0 origin-filter=0 ss(192.168.47.131:8388)=0 dns(port 53)=0
en2        total=0 origin-filter=0 ss(192.168.47.131:8388)=0 dns(port 53)=0
en3        total=0 origin-filter=0 ss(192.168.47.131:8388)=0 dns(port 53)=0
en4        total=0 origin-filter=0 ss(192.168.47.131:8388)=0 dns(port 53)=0
en5        total=0 origin-filter=0 ss(192.168.47.131:8388)=0 dns(port 53)=0
en8        total=0 origin-filter=0 ss(192.168.47.131:8388)=0 dns(port 53)=0
vmenet0    total=88 origin-filter=0 ss(192.168.47.131:8388)=0 dns(port 53)=0
vmenet1    total=88 origin-filter=0 ss(192.168.47.131:8388)=0 dns(port 53)=0
vmenet2    total=88 origin-filter=0 ss(192.168.47.131:8388)=0 dns(port 53)=0
vmenet3    total=1236 origin-filter=0 ss(192.168.47.131:8388)=959 dns(port 53)=148
```

## Log: broker.log (redacted)

```
listening on /var/run/noctis/broker.sock, journalling into /Library/Application Support/Noctis, for uids [501]
listening on /var/run/noctis/broker.sock, journalling into /Library/Application Support/Noctis, for uids [501]
listening on /var/run/noctis/broker.sock, journalling into /Library/Application Support/Noctis, for uids [501]
```

## Log: up.log (redacted)

```
bench · sing-box 1.13.13 · session 5f5e1826
  routing: global
  tun: the whole machine is captured and sent through this session; apps need no proxy settings
Ctrl+C stops the core and gives the machine's traffic back.
[sing-box] ERROR[0001] [946319872 3ms] dns: exchange failed for lb._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [946319872 3ms] dns: exchange failed for b._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [946319872 3ms] dns: exchange failed for lb._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [946319872 3ms] dns: exchange failed for lb._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [946319872 3ms] dns: exchange failed for lb._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [946319872 3ms] dns: exchange failed for db._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [946319872 3ms] dns: exchange failed for db._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [946319872 3ms] dns: exchange failed for b._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [946319872 3ms] dns: exchange failed for lb._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0001] [946319872 3ms] dns: exchange failed for db._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [946319872 3ms] dns: exchange failed for db._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [946319872 3ms] dns: exchange failed for b._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0001] [946319872 3ms] dns: exchange failed for b._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [946319872 3ms] dns: exchange failed for b._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0001] [946319872 3ms] dns: exchange failed for db._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0002] [1330657619 7ms] dns: exchange failed for vesta.web.telegram.org. IN HTTPS: EOF
[sing-box] ERROR[0002] [3978611787 7ms] dns: exchange failed for db._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0002] [3978611787 7ms] dns: exchange failed for db._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0002] [3978611787 7ms] dns: exchange failed for b._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0002] [3978611787 7ms] dns: exchange failed for db._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0002] [3978611787 7ms] dns: exchange failed for b._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0002] [3978611787 7ms] dns: exchange failed for b._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0002] [3978611787 7ms] dns: exchange failed for lb._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0002] [3978611787 7ms] dns: exchange failed for b._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0002] [3978611787 7ms] dns: exchange failed for lb._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0002] [3978611787 7ms] dns: exchange failed for db._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0002] [3978611787 7ms] dns: exchange failed for lb._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0002] [3978611787 7ms] dns: exchange failed for lb._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0002] [3978611787 7ms] dns: exchange failed for db._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0004] [3457998555 4ms] dns: exchange failed for b._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0004] [3457998555 4ms] dns: exchange failed for db._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0004] [3457998555 4ms] dns: exchange failed for lb._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0004] [3457998555 4ms] dns: exchange failed for lb._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0004] [3457998555 4ms] dns: exchange failed for lb._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0004] [3457998555 4ms] dns: exchange failed for lb._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0004] [3457998555 4ms] dns: exchange failed for db._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0004] [3457998555 4ms] dns: exchange failed for db._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0004] [3457998555 4ms] dns: exchange failed for db._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0004] [3457998555 4ms] dns: exchange failed for b._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0004] [3457998555 4ms] dns: exchange failed for db._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0004] [3457998555 4ms] dns: exchange failed for b._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0004] [3457998555 4ms] dns: exchange failed for b._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0004] [2499391145 2ms] dns: exchange failed for 252.10.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0005] [3047447776 3ms] dns: exchange failed for dns.google. IN HTTPS: EOF
[sing-box] ERROR[0005] [4152578836 7ms] dns: exchange failed for lb._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0005] [4152578836 7ms] dns: exchange failed for b._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0005] [4152578836 7ms] dns: exchange failed for b._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0005] [4152578836 7ms] dns: exchange failed for db._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0005] [4152578836 7ms] dns: exchange failed for db._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0005] [4152578836 7ms] dns: exchange failed for lb._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0005] [4152578836 7ms] dns: exchange failed for lb._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0005] [4152578836 7ms] dns: exchange failed for db._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0005] [4152578836 7ms] dns: exchange failed for lb._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0005] [4152578836 7ms] dns: exchange failed for b._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0005] [4152578836 7ms] dns: exchange failed for db._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0005] [4152578836 7ms] dns: exchange failed for b._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0006] [1948494757 5ms] dns: exchange failed for venus.web.telegram.org. IN HTTPS: EOF
[sing-box] ERROR[0006] [970733572 3ms] dns: exchange failed for db._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0006] [970733572 3ms] dns: exchange failed for b._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0006] [970733572 3ms] dns: exchange failed for lb._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0006] [970733572 3ms] dns: exchange failed for lb._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0006] [970733572 3ms] dns: exchange failed for db._dns-sd._udp.0.0.50.10.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0006] [970733572 3ms] dns: exchange failed for lb._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0006] [970733572 3ms] dns: exchange failed for b._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0006] [970733572 3ms] dns: exchange failed for b._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0006] [970733572 3ms] dns: exchange failed for db._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0006] [970733572 3ms] dns: exchange failed for b._dns-sd._udp.0.248.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0006] [970733572 3ms] dns: exchange failed for b._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0006] [970733572 3ms] dns: exchange failed for db._dns-sd._udp.0.0.19.172.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0006] [970733572 3ms] dns: exchange failed for lb._dns-sd._udp.localdomain. IN PTR: EOF
[sing-box] ERROR[0006] [970733572 3ms] dns: exchange failed for lb._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
[sing-box] ERROR[0006] [970733572 3ms] dns: exchange failed for db._dns-sd._udp.0.47.168.192.in-addr.arpa. IN PTR: EOF
stopped.
```

