# macOS pf spike: gid rule, anchor, tokens, established flows, loopback

Design §3.1. Questions 1–6 answered on the machine below; every later task assumes Q1 and Q2. This is the third run; the first (dc1edb8, Q1–Q4 only) and the second (script 8fbdc71) are superseded, with the same Q1–Q6 outcomes. The second run exposed a restore defect (a dead-pipe write made the script skip `pfctl -d` and leave pf Enabled), fixed in 1ba1a01.

| Field | Value |
|---|---|
| Date | 2026-11-03 |
| Script | `host/scripts/spike-pf-darwin.sh`, sha256 `b237fb75aac179a5608409ff1b43cfc084c30c9340af1fa3868822281cde48f3`, committed in `1ba1a01`; the tree had no other change to the script when it ran |
| Broker rules | `RenderAnchor("", 380, "respect-rules")` (`pass out quick on lo0 all no state` first), written to a file and loaded by Q2/Q4/Q5 through `ANCHOR_FILE` |
| OS | macOS 27.0.1, build 26A434, darwin/arm64 |
| Command | `bash -c 'set -o pipefail; sudo -n env SAFETY=200 ANCHOR_FILE=/tmp/noctis-anchor-rendered.conf READBACK_OUT=/tmp/noctis-readback.txt host/scripts/spike-pf-darwin.sh 2>&1 \| tee spike-3.log; echo "exit=${PIPESTATUS[0]}"'` |
| Exit code | 0 (`exit=0` is the last line of the log) |
| pf before | `Status: Disabled`, stock main ruleset |
| pf after | `Status: Disabled`, main ruleset identical to before (`cmp` of the filter, nat and dummynet listings) |

Results:

```
Q1 PASS group noctis-gw passes egid 380 root fetch (http 200), plain root blocked (rc=28)
Q2 PASS anchor com.apple/noctis reached via stock pf.conf (anchor com.apple/* present): gid 380 http=200, plain root rc=7
Q3 PASS after pfctl -X <our token> (rc=0) pf is still Enabled with the foreign token held
Q4 PASS bypass=yes (established flow answered through our anchor: yes); pfctl -k 0.0.0.0/0 -k ::/0 stops it
Q5 PASS established loopback TCP survives anchor load and pfctl -k with the stateless lo0 rule (controls: stateful rule round=1, no lo0 rule round=1; 0 = survived, 1 = reset)
Q6 PASS pf Enabled after pfctl -e, -E, -X <ours> (rc=0): status chain Disabled -> Enabled -> Enabled -> Enabled
```

How each was measured: the probe ran as uid 0 with egid 380 through `perl -e '$(=380; $)="380 380"; exec @ARGV'` (`sudo -g` has no runas group here). Perl sets the egid and the supplementary group list together, so the probe does not separate the two. The probe prints `uid=0 egid=380` from inside the process; the `groups=` list on that line is directory-service membership for root and not the credential's list, which is why it does not contain 380. A fetch of https://example.com (pre-resolved with `--resolve`, since the block rules also stop mDNSResponder) is compared with the same fetch as plain root. A control fetch with no rules passed for both.

- Q1 used the group rules as the main ruleset, so nothing but the rule was under test. Q2 loaded the stock `/etc/pf.conf` and the broker-rendered rules into `com.apple/noctis`.
- pf reads the rendered anchor back as `pass out quick on lo0 all no state`, `pass out quick proto tcp all group = 380 flags S/SA keep state`, `pass out quick proto udp all group = 380 keep state`, … `block return out quick inet all`, `block return out quick inet6 all`. `VerifyLoaded` accepts this real read-back (checked with the file the script wrote), and the stock main ruleset passes `Hooked`'s test (`anchor "com.apple/*" all`).
- icmp: with the anchor loaded, `ping` as egid 380 failed (rc=2), so a group rule does not cover icmp.
- Q3: two `pfctl -E` tokens taken, ours released, pf stayed Enabled.
- Q4: foreign main ruleset `pass out all keep state` + `anchor "com.apple/*"`. A connection to example.com:80 was `ESTABLISHED:ESTABLISHED` before our anchor loaded (the script reports ERROR if it is not), half a request was sent, our anchor loaded, the rest sent. The server answered (`HTTP/1.1 200 OK`) while a new root connection was refused (rc=7): an established state bypasses the anchor. After `pfctl -k 0.0.0.0/0` and `pfctl -k ::/0` a second such connection got no answer.
- Q5: same foreign main ruleset; a TCP connection on 127.0.0.1 (perl listener, `nc` client; state `ESTABLISHED:ESTABLISHED`) carried a first byte, the anchor was loaded, all states killed, a second byte sent. With the stateless lo0 rule the second byte arrived. With the old stateful rule, and with no lo0 rule, it did not (round=1). The earlier first attempt used `nc -l` as listener and gave unusable results (its file lacked data it had printed); the listener was replaced, and the probe now shows both outcomes.
- Q6: all tokens released, then plain `pfctl -e`, `-E`, `-X <our token>`. pfctl itself said "1 more pf enable reference(s) remaining, pf still enabled": the plain `-e` holds a reference, so pf stays Enabled. At the end the script's restore releases its tokens and, because pf was Disabled before, runs `pfctl -d`.

Also: `SPIKE_SELFTEST=1 host/scripts/spike-pf-darwin.sh` (no root, stub pfctl) prints `selftest PASS`: a dead-pipe write followed by cleanup calls `pfctl -d`; the same test fails against the earlier restore. The read-back the script wrote (`READBACK_OUT`) is byte-identical to `host/internal/broker/tun/testdata/readback-darwin.txt`, the fixture `VerifyLoaded` is tested against.

Full log:

```
pf state before: Disabled
main ruleset before:
  scrub-anchor "com.apple/*" all fragment reassemble
  anchor "com.apple/*" all
  --
  nat-anchor "com.apple/*" all
  rdr-anchor "com.apple/*" all
  --
  dummynet-anchor "com.apple/*" all
group: PrimaryGroupID: 380
example.com -> 172.66.147.243
control, no rules for the probe:
  probe ids: uid=0 egid=380 groups=0 1 2 3 4 5 8 9 12 20 29 61 80 101 702 703 701 33 98 100 204 250 395 398 399 400
  gid 380: rc=0 http=200; plain root: rc=0 http=200
tokens: foreign=9362210809632786986 ours=4631919166070641066
Q1 ruleset:
  pass out quick on lo0 all flags S/SA keep state
  pass out quick proto tcp all group = 380 flags S/SA keep state
  pass out quick proto udp all group = 380 keep state
  block drop out quick all
  probe ids: uid=0 egid=380 groups=0 1 2 3 4 5 8 9 12 20 29 61 80 101 702 703 701 33 98 100 204 250 395 398 399 400
  gid 380: rc=0 http=200; plain root: rc=28 http=000
Q1 PASS group noctis-gw passes egid 380 root fetch (http 200), plain root blocked (rc=28)
stock main ruleset:
  scrub-anchor "com.apple/*" all fragment reassemble
  anchor "com.apple/*" all
pfctl: Use of -f option, could result in flushing of rules
present in the main ruleset added by the system at startup.
See /etc/pf.conf for further details.

anchor rules:
  pass out quick on lo0 all no state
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
  probe ids: uid=0 egid=380 groups=0 1 2 3 4 5 8 9 12 20 29 61 80 101 702 703 701 33 98 100 204 250 395 398 399 400
  gid 380: rc=0 http=200; plain root: rc=7 http=000
Q2 PASS anchor com.apple/noctis reached via stock pf.conf (anchor com.apple/* present): gid 380 http=200, plain root rc=7
  INFO icmp as egid 380 with the anchor loaded: ping rc=2 (0 = icmp passed, nonzero = blocked)
Q3 PASS after pfctl -X <our token> (rc=0) pf is still Enabled with the foreign token held
Q6 PASS pf Enabled after pfctl -e, -E, -X <ours> (rc=0): status chain Disabled -> Enabled -> Enabled -> Enabled
foreign main ruleset:
  pass out all flags S/SA keep state
  anchor "com.apple/*" all
Q4 round 1: no state kill
  state before our anchor:
    ALL tcp 10.50.10.252:55419 -> 172.66.147.243:80       ESTABLISHED:ESTABLISHED
  control (new root connection after anchor): rc=7 http=000
  nc output: HTTP/1.1 200 OK  Date: Tue, 03 Nov 2026 06:29:03 GMT  Conten
Q4 round 2: pfctl -k like KillStates("foreign")
  state before our anchor:
    ALL tcp 10.50.10.252:55419 -> 172.66.147.243:80       FIN_WAIT_2:FIN_WAIT_2
    ALL tcp 10.50.10.252:55444 -> 172.66.147.243:80       ESTABLISHED:ESTABLISHED
  control (new root connection after anchor): rc=7 http=000
  pfctl -k 0.0.0.0/0: killed 15 states from 1 sources and 0 destinations
  pfctl -k 0.0.0.0/0 rc=0
  pfctl -k ::/0: killed 1 states from 1 sources and 0 destinations
  pfctl -k ::/0 rc=0
  state after kill:
  nc output: 
Q4 PASS bypass=yes (established flow answered through our anchor: yes); pfctl -k 0.0.0.0/0 -k ::/0 stops it
Q5 round: loopback connection, anchor loaded, states killed
  loopback state before our anchor:
    ALL tcp 127.0.0.1:55520 -> 127.0.0.1:20894       ESTABLISHED:ESTABLISHED
  pfctl -k 0.0.0.0/0: killed 18 states from 1 sources and 0 destinations
  pfctl -k 0.0.0.0/0 rc=0
  pfctl -k ::/0: killed 5 states from 1 sources and 0 destinations
  pfctl -k ::/0 rc=0
  server received: one two 
  checks: first byte rc=0, pf state line: yes, second byte rc=0
Q5 control: same with a stateful lo0 rule (the old rule text)
  loopback state before our anchor:
    ALL tcp 127.0.0.1:55566 -> 127.0.0.1:20894       ESTABLISHED:ESTABLISHED
  pfctl -k 0.0.0.0/0: killed 17 states from 1 sources and 0 destinations
  pfctl -k 0.0.0.0/0 rc=0
  pfctl -k ::/0: killed 2 states from 1 sources and 0 destinations
  pfctl -k ::/0 rc=0
  server received: one 
  checks: first byte rc=0, pf state line: yes, second byte rc=1
Q5 control: same with no lo0 rule at all
  loopback state before our anchor:
    ALL tcp 127.0.0.1:55612 -> 127.0.0.1:20894       ESTABLISHED:ESTABLISHED
  pfctl -k 0.0.0.0/0: killed 25 states from 1 sources and 0 destinations
  pfctl -k 0.0.0.0/0 rc=0
  pfctl -k ::/0: killed 5 states from 1 sources and 0 destinations
  pfctl -k ::/0 rc=0
  server received: one 
  checks: first byte rc=0, pf state line: yes, second byte rc=1
Q5 PASS established loopback TCP survives anchor load and pfctl -k with the stateless lo0 rule (controls: stateful rule round=1, no lo0 rule round=1; 0 = survived, 1 = reset)
--- summary ---
Q1 PASS group noctis-gw passes egid 380 root fetch (http 200), plain root blocked (rc=28)
Q2 PASS anchor com.apple/noctis reached via stock pf.conf (anchor com.apple/* present): gid 380 http=200, plain root rc=7
Q3 PASS after pfctl -X <our token> (rc=0) pf is still Enabled with the foreign token held
Q6 PASS pf Enabled after pfctl -e, -E, -X <ours> (rc=0): status chain Disabled -> Enabled -> Enabled -> Enabled
Q4 PASS bypass=yes (established flow answered through our anchor: yes); pfctl -k 0.0.0.0/0 -k ::/0 stops it
Q5 PASS established loopback TCP survives anchor load and pfctl -k with the stateless lo0 rule (controls: stateful rule round=1, no lo0 rule round=1; 0 = survived, 1 = reset)
  restore: disable request successful. 1 more pf enable reference(s) remaining, pf still enabled.
  restore: pf disabled
  restore: restore: pf is Disabled after the restore
pf state after: Disabled
main ruleset after:
  scrub-anchor "com.apple/*" all fragment reassemble
  anchor "com.apple/*" all
  --
  nat-anchor "com.apple/*" all
  rdr-anchor "com.apple/*" all
  --
  dummynet-anchor "com.apple/*" all
main ruleset identical to before: yes
exit=0
```
