# legacy: mode 3 on darwin/arm64 against gate G14

Result: **PASS**. Scenario `legacy`, one of the design §6 scenarios; checks below are the evidence.

| Field | Value |
|---|---|
| Date | 2026-11-04 |
| Commit | `1f0076d` (branch cli); script `host/scripts/validate-tun-darwin.sh` sha256 `4c9a3efca3cefa377106778a69c66af9d7b44ead34d091fa1fabfe06012af83c`, scenarios file `host/scripts/validate-tun-darwin-scenarios.sh` sha256 `ad21a545be6755ff027cb5c55c1a209d8b635905693e7a6ecf51772b110b198a`, tracked files had uncommitted changes when it ran |
| Manifest digest | capture core sing-box 1.13.13, sha256 `b6056a1fa50e3abbe4d1c6bb85687396c6faf5c3d42f347e760191a5b218751d`, installed at `/Library/Application Support/noctis-dev/sing-box` (root:wheel 755) and passed as `--capture-digest` |
| Binaries | noctis `dc2dfc8660530ff2`, noctis-broker `51d9b03cd9520577` (first 16 hex of sha256, built from the commit above) |
| OS / arch | macOS 27.0.1 build 26A434, Darwin/arm64 |
| Bench | Vagrant bento/ubuntu-22.04 arm64 under VMware Fusion; sing-box 1.13.13 shadowsocks on :8388, HTTP origin on :8080 at synthetic 203.0.113.10 / 2001:db8::10 / 10.99.99.10, DNS responder at 1.1.1.1 (all VM loopback aliases) |
| Command | `sudo -n host/scripts/validate-tun-darwin.sh --scenario legacy` |
| Exit code | 0 (the scenario's own; the script exits with it) |
| Safety net | 120 s |
| pf after | Disabled, anchor empty |

## Baseline

No mode 3 running. The broker runs (so a refusal is not just 'no component'). A browser helper record is planted in the owner's registry for a live process, with surface browser and no tunAware field: what a helper older than mode 3 leaves.

## Fault

noctis up --system 3 is asked for with that helper alive. It must refuse before any OS mutation, naming the upgrade; a record whose owner is dead must not refuse (the registry is only ever a reason to refuse).

## Actual

- PASS: bench VM serves its origin directly at 192.168.47.131:8080
- noctis up --system 3 exit code 5; output: noctis: tun is unavailable: the browser helper is too old for mode 3; update the noctis extension's helper 
- PASS: the run was refused (non-zero exit)
- PASS: the refusal names the browser helper and the upgrade
- PASS: before any OS mutation: pf is still Disabled
- PASS: before any OS mutation: the anchor is empty
- PASS: before any OS mutation: no journal record, no capture core
- PASS: the poller was running and the broker never saw a mode-3 start (the journal never left none)
- PASS: control: with the helper's owner dead the same command is not refused
- PASS: control: mode 3 is then active
- PASS: pf is Disabled again
- PASS: anchor com.apple/noctis is empty
- PASS: no capture core is left
- PASS: traffic no longer routes through a utun (8.8.8.8 via en0)
- PASS: the main ruleset is identical to the one before the run

## control-up

```
bench · sing-box 1.13.13 · session 6f8bf7dc
  routing: global
  tun: the whole machine is captured and sent through this session; apps need no proxy settings
Ctrl+C stops the core and gives the machine's traffic back.
```

## Pcap summary

Captured on: en4 en5 en8 en1 en2 en3 bridge0 en0 vmenet0 bridge100 vmenet1 bridge101 vmenet2 vmenet3 (every en*, bridge* and vmnet* interface present; pf-blocked packets never reach these taps). Leak filter: `dst host 203.0.113.10 or dst host 2001:db8::10 or dst host 10.99.99.10`.

```
bridge0    total=0 origin-filter=0 ss(192.168.47.131:8388)=0 dns(port 53)=0
bridge100  total=52 origin-filter=0 ss(192.168.47.131:8388)=6 dns(port 53)=12
bridge101  total=28 origin-filter=0 ss(192.168.47.131:8388)=0 dns(port 53)=0
en0        total=469 origin-filter=0 ss(192.168.47.131:8388)=0 dns(port 53)=62
en1        total=0 origin-filter=0 ss(192.168.47.131:8388)=0 dns(port 53)=0
en2        total=0 origin-filter=0 ss(192.168.47.131:8388)=0 dns(port 53)=0
en3        total=0 origin-filter=0 ss(192.168.47.131:8388)=0 dns(port 53)=0
en4        total=0 origin-filter=0 ss(192.168.47.131:8388)=0 dns(port 53)=0
en5        total=0 origin-filter=0 ss(192.168.47.131:8388)=0 dns(port 53)=0
en8        total=0 origin-filter=0 ss(192.168.47.131:8388)=0 dns(port 53)=0
vmenet0    total=28 origin-filter=0 ss(192.168.47.131:8388)=0 dns(port 53)=0
vmenet1    total=28 origin-filter=0 ss(192.168.47.131:8388)=0 dns(port 53)=0
vmenet2    total=28 origin-filter=0 ss(192.168.47.131:8388)=0 dns(port 53)=0
vmenet3    total=49 origin-filter=0 ss(192.168.47.131:8388)=6 dns(port 53)=12
```

## Log: broker.log (redacted)

```
listening on /var/run/noctis/broker.sock, journalling into /Library/Application Support/Noctis, for uids [501]
```

## Log: up.log (redacted)

```
noctis: tun is unavailable: the browser helper is too old for mode 3; update the noctis extension's helper
```

