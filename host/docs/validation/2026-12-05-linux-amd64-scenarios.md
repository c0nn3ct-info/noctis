# Mode 3 on linux/amd64: live scenarios (Task 13)

Result: **mode 3 works on Linux end to end**; six product defects found live and fixed on this branch; the
follow-up at the end closes the open items (one more defect fixed: open SSH sessions reset at start) and
measures DHCP renewal and reboot. Arch (Omarchy), kernel 6.18.60, nftables 1.1.7, sing-box 1.13.13,
systemd; machine reached over SSH from its default gateway (172.16.0.1, on the connected /30).

Builds: `noctis` and `noctis-broker` cross-compiled from this branch (`GOOS=linux GOARCH=amd64 CGO_ENABLED=0`),
installed with `noctis service install`. Every run under a `systemd-run --on-active` safety unit that stops the
service, removes `inet noctis`, every `lookup 2022` rule and resolved's `noctis0` settings.

Test bench note: the proxy servers ran on the same machine. Under mode 3 their own egress is captured like any
other process (a loop), so the bench server ran with the gateway group and `bind_interface: eth0` for both its
outbound and its DNS — the shape of a remote server. Not a product behaviour.

## Install, upgrade, uninstall

| Scenario | Result |
|---|---|
| `noctis service install` on a clean machine | PASS: unit `info.c0nn3ct.noctis.broker.service` with `--capture-uid 960`, `Type=notify` (ready after recovery), `Before=network-pre.target`, `RuntimeDirectoryPreserve=restart`; user+group `noctis-gw` (960/959) created; version dir root 755; `/run/noctis/capture` 0700 |
| re-install a newer build | PASS: new version dir, old one pruned, service restarted |
| `noctis service uninstall` | PASS (after fix 13a): unit, `/usr/local/libexec/noctis`, user and group `noctis-gw`, `/var/lib/noctis` removed; `doctor` back to "not installed" |
| `noctis doctor` before install | PASS: nft path, systemd, foreign policy-routing table of the host (3543352056), Docker limitation |

## Mode 3

| Scenario | Result |
|---|---|
| baseline (`noctis up --system 3 --mode global`) | PASS: table `inet noctis`, 5 `lookup 2022` rules, `noctis0`, capture core as noctis-gw; user and root HTTPS through the capture (server saw the proxied connections); names answered with fake addresses; IP literals work; root `curl --interface eth0` refused; a new SSH connection during mode 3 works |
| `sudo nft flush ruleset` while active | PASS: table back after 0.04 s; broker logs that it was loaded again |
| `kill -9` of the capture core | PASS: session `blocked`, traffic refused at once (no leak), root eth0 bypass refused, SSH still reachable; CLI says how to give the network back |
| Ctrl+C from `blocked` | PASS: the 5 rules the killed core left removed, table removed, network back |
| the session's own core dies | PASS: CLI notices, tears down, network back |
| systemd-resolved in charge (`/etc/resolv.conf -> ../run/…/stub-resolv.conf`, link DNS on eth0) | PASS: `noctis0` gets DNS 172.19.0.2, domain `~.`, names resolve through the capture; after stop resolved answers via eth0 again |
| `systemctl restart` of the broker while active | PASS: capture core survives (`KillMode=process`), session stays `captured`, traffic flows; no orphaned `nft monitor` (after fix 13b) |
| Ctrl+C | PASS: table, rules, link, core gone; direct traffic works |

## Defects found live and fixed

1. `tunBuilt` was darwin-only — mode 3 refused on Linux (12d).
2. The unit's capability bounding set lacked `CAP_DAC_OVERRIDE`: root could not write the config into the core's 0700 dir (13c).
3. Uninstall's "network is back" check was pf/scutil-only and failed on Linux (13a).
4. Every broker stop orphaned its `nft monitor` child (13b).
5. systemd removes `/run/noctis` when the service stops, breaking uninstall recovery (10b round 4).
6. The capture dir under the 0700 state dir was unreachable for the core's user; a second broker start refused the dir the core owned (10b rounds 1–2).

## Follow-up (same day): the open items

The first run left three open items and two unmeasured scenarios. Results on the same machine, builds up to
`dc01e564`; the linux test binaries of `internal/broker/tun`, `cmd/noctis-broker`, `internal/service`,
`internal/app` and `cmd/noctis` pass on the machine.

| Item | Result |
|---|---|
| UDP through the session | **Environment, not a defect.** The hosting network blocks DNS-over-HTTPS to 1.1.1.1, 8.8.8.8 and Quad9 with mode 3 off too, and the session's remote DNS is DoH to 1.1.1.1, so the session's own DNS (and the TXT queries forwarded to it) failed. UDP ASSOCIATE through the session socks port works when checked directly. The earlier `connection refused` lines came from that path failing upstream. |
| Existing SSH sessions reset at mode-3 start | **Fixed** (`3c6d06e9`, `0bf49672`, `dc01e564`). Cause: no ruleset on the machine used conntrack, so the kernel was not tracking; loading `inet noctis` (which matches `ct direction reply`) switched tracking on mid-session, the open inbound SSH flow was picked up from its next outbound packet as a new *original*-direction flow, and the final reject dropped it. The broker now keeps tracking on from its start with its own one-rule table `inet noctis-ct` (prerouting, `ct state invalid counter`) and loads it again before every filter load. After the fix 3 of 3 starts from an open SSH session survived (before: about half reset). |
| DHCP renewal | **PASS.** Bench: dnsmasq in a network namespace behind a veth pair, dhcpcd on the other end, lease 120 s. Under mode 3 every renewal (T1) and a forced rebind were ACKed, the table stayed, HTTPS through the capture kept working. A second default route on the DHCP link (a bench artifact) did not disturb the capture. |
| Orderly reboot with mode 3 active | **PASS.** systemd stops the user's session first; the CLI gets SIGTERM and stops mode 3 through the broker before the broker stops. After boot: no table, no rules, network open, nothing to recover. |
| CLI killed with `kill -9` | **PASS.** The broker sees the owner gone and gives the network back within seconds. |
| Power loss with mode 3 active (`echo b > /proc/sysrq-trigger`) | **PASS.** The broker starts before the network (`Before=network-pre.target`), finds the journal, loads the filter and holds: phase `blocked`, user and root traffic refused, inbound SSH still answered. At boot + 60 s (the grace) nobody claimed the session; table and rules removed, network back. Gap found: both steps were silent in the service log; fixed by logging them (T15). |

Residual, seen once after the fix: an SSH session opened *before* `noctis service install` (on a host where
nothing else uses conntrack) is reset by the first mode-3 start. The keeper switches tracking on at install, so
that session is picked up mid-stream from its next outbound packet as an original-direction flow; nothing can
correct the entry afterwards. Sessions opened after install, after a reboot (the broker starts before sshd) or
after a foreign `nft flush ruleset` (4 of 4) survive.

Regression after the macOS port (`96dc8d27`, `518be3b1`, build `488a0b9b`): linux test binaries pass; `nft flush
ruleset` reloaded at once and logged; power loss again held the network (blocked) and gave it back at +60 s with
both log lines.

## Host firewalls and containers

Build `5bd37afa` (capture on sing-box's gvisor stack on linux); comparison runs on `f8b1bd4b` (system stack).

| Scenario | Result |
|---|---|
| ufw enabled (Omarchy default: deny incoming, allow 22/tcp), system stack | **FAIL, fixed.** No TCP through the capture for user or root: `[UFW BLOCK] IN=noctis0 SRC=172.19.0.2 DST=172.19.0.1 … SYN` — the system stack hands each captured connection to the kernel as a new inbound one. A temporary `iptables -I INPUT -i noctis0 -j ACCEPT` made it work, confirming the cause. |
| ufw enabled, gvisor stack | PASS: user and root HTTPS (v4), root `--interface eth0` refused, new SSH during mode 3, `ufw reload` leaves `inet noctis` alone, `kill -9` of the core → blocked and refused, Ctrl+C → network back; no v4 UFW BLOCK on `noctis0`. |
| Throughput (bench server on the same machine) | system ≈ 300–400 MB/s (as direct), gvisor ≈ 120–160 MB/s |
| firewalld 2.5.2 (zone public, nftables backend), gvisor | PASS: user/root HTTPS, eth0 bypass refused, `firewall-cmd --reload` leaves `inet noctis` alone |
| Docker, `tun.lanPolicy=respect-rules` (default), both stacks | container → internet works through the capture (fake-IP answers); host → container, published `127.0.0.1:8080`, container ↔ container refused (the forward/output LAN rules) |
| Docker, `tun.lanPolicy=bypass`, both stacks | PASS: all four |
| Docker after `2bf357b3` (local bridges always pass), `respect-rules`, gvisor | PASS: host → container, published `127.0.0.1:8080`, container ↔ container, LAN peer (netns over veth) → published port, container → internet through the capture (fake-IP 198.18.0.2); still refused: host → LAN peer, root `--interface eth0`; container → LAN peer goes to the capture (closed) |
| Inbound from a peer behind the default route (netns 198.51.100.5 via veth, default route moved to it) | PASS on both stacks: replies of an accepted socket carry their source address, so sing-box's rules (`from 0.0.0.0 iif lo`, `not iif lo`) skip them and they use the main table |

| ufw with IPv6, gvisor (build `3995d209`) | PASS: `curl -6` to three sites as user and root, default curl over IPv6 (`fc00::2` fake address), `ufw reload`, 0 UFW BLOCK on `noctis0`. The machine's kernel is instabox's (no module support, no `rt`/`hl` matches, kexec disabled on its command line), so the 25 rules of `/etc/ufw/before6.rules` that use `-m rt`/`-m hl` (RH0 drop, ND hop-limit checks) were removed for the run and the file restored after; the rest of ufw6, including the ESTABLISHED accept and deny incoming, was loaded. |

Environment notes: the stock ufw6 rules do not load on this kernel (see the IPv6 row); the machine hands containers DNS 172.17.0.1 (resolved, masked here), so container checks used
`--dns 1.1.1.1`.

## Debian 13 (trixie)

Same day, build `f29172cb`, a fresh instabox machine: Debian 13, the same kernel (6.18.60-instabox, no module
support, no `rt`/`hl` matches), nftables 1.1.3, Docker 29.8 (iptables-nft) running from boot, plain
`/etc/resolv.conf` (no systemd-resolved). Ubuntu was not available on this hosting's plan; Debian shares its
packaging of ufw, firewalld and Docker. The six linux test binaries pass on the machine.

| Scenario | Result |
|---|---|
| install, `doctor` (nft found under `/usr/sbin`, outside the user's PATH) | PASS |
| baseline | PASS: user and root HTTPS through the capture (fake addresses), root `--interface eth0` refused, an IP literal through the capture, new SSH during mode 3 |
| `nft delete table inet noctis` | PASS: back after 0.08 s, logged |
| `kill -9` of the capture core, then Ctrl+C | PASS: blocked and refused (SSH answered), then network back |
| Docker, `respect-rules` | PASS: host → container and container ↔ container on `docker0` and on a user network (`br-*`), published port from the host and from a LAN peer, container → internet through the capture; host and container → LAN peer refused |
| ufw (Debian's default config, rt/hl rules removed for the run as on Arch, file restored after) | PASS: user and root over v4 and v6 (`fc00::` fake addresses), eth0 bypass refused, `ufw reload`, container → internet, 0 UFW BLOCK on `noctis0`, new SSH |
| firewalld 2.x with Docker (Docker in its `docker` zone) | PASS: every Docker row above, eth0 bypass refused; `firewall-cmd --reload` and a Docker restart leave `inet noctis` alone |
| power loss (`sysrq b`) with firewalld enabled | PASS: `inet noctis` loaded before firewalld's table, blocked, released at boot + 62 s, both log lines |
| machine paused and resumed by the hosting (Firecracker pause, not a kernel suspend) | PASS: session still captured, traffic flows, bypass refused |
| uninstall | PASS: unit, files, user and group, state removed; network open |

## Ubuntu 24.04 and Fedora 43 (linux/arm64, VMware Fusion on an M3 Mac)

Same day, build `346833c0` cross-compiled for linux/arm64; Vagrant boxes `bento/ubuntu-24.04` (kernel 6.8.0-86,
systemd-networkd + systemd-resolved via netplan, ufw installed) and `bento/fedora-43` (Server, kernel 6.17.7,
NetworkManager + systemd-resolved, firewalld zone FedoraServer, SELinux enforcing). Stock kernels: modules, `rt`
and `hl` present. The six linux test binaries pass on both.

Bench change: the Mac's own uplink was unreliable (its own TUN; the Mac's `curl` failed intermittently), so the
checks use a local target instead of the internet: a network namespace `wan` serving `203.0.113.10` behind a veth
whose route only the bench server's socket sees (a rule `oif wo0 lookup 100`); for every other program the target
is reachable only by the default route, so it goes through the capture. `wan.test` resolves to it on the bench
server, so `curl -6 http://wan.test/` exercises a fake IPv6 address through `noctis0` with no IPv6 upstream.
Internet checks were kept as a second signal and retried. VMware's NAT DNS answers AAAA with ICMP port
unreachable, which fails sing-box's paired exchange; the bench resolver is v4-only.

| Scenario | Ubuntu 24.04 | Fedora 43 |
|---|---|---|
| install, doctor, SELinux | PASS | PASS: broker runs `unconfined_service_t`, 0 AVC across install, sessions, power loss |
| baseline (v4 local target, names via resolved on `noctis0`, root bypass refused) | PASS | PASS |
| IPv6 through the capture (`wan.test` over `fc00::`) | PASS | **FAIL**: see defect 2 |
| `nft delete table inet noctis` | PASS (59 ms, logged) | PASS (10 ms, logged) |
| `kill -9` of the core, Ctrl+C | PASS | PASS |
| stock ufw (all 25 `rt`/`hl` rules load) | PASS: v4, v6, `ufw reload`, 0 UFW BLOCK on `noctis0`, new SSH | n/a |
| Docker 29.1 under ufw / podman 5.8 under firewalld | PASS (docker0) | PASS (podman1, a user network) |
| DHCP renew (`networkctl renew`) / link down 4 s and up | PASS / PASS (core logs "missing default interface", keeps running) | n/a |
| `systemctl restart systemd-networkd`, `networkctl reconfigure`, `netplan apply` | **FAIL**: see defect 1 | n/a |
| `systemctl restart NetworkManager`, `nmcli connection up`, `nmcli device reapply` | n/a | PASS |
| power loss (`sysrq b`) | PASS (released at +63 s) | PASS (released at +64 s) |
| SSH session opened before `service install` | reset by the first start (the known residual; sessions opened after install survive 3 of 3) | not seen (firewalld already uses conntrack) |

Defect 1 (Ubuntu, any systemd-networkd host): networkd removes routing policy rules it does not own when it
starts or reconfigures a link (`ManageForeignRoutingPolicyRules=yes` is the default), so a networkd restart, a
`networkctl reconfigure` or a `netplan apply` deletes sing-box's `lookup 2022` rules. The broker sees the default
route leave `noctis0`, blocks (no leak) and stays blocked until Ctrl+C. Verified fix: the drop-in
`/etc/systemd/networkd.conf.d/*.conf` with `[Network] ManageForeignRoutingPolicyRules=no`; with it all three
actions leave the session captured. The same happens on unattended upgrades of systemd.

Defect 2 (Fedora, any firewalld with `IPv6_rpfilter` strict or loose, the default): firewalld's reverse-path
check (`fib saddr . mark . iif oif missing drop`) looks the reply's source up with `iif lo` and source
`fdfe:dcba:9876::1`; sing-box's v6 rules send that lookup past its own `from fdfe:dcba:9876::/126 iif lo lookup
2022` (rule 9001 `from 8000::/1 iif lo goto 9010` comes first), main has no v6 default route, and every IPv6
reply on `noctis0` is dropped. v4 is unaffected. `IPv6_rpfilter=no` makes it pass. Verified fix: one more rule
ahead of the goto, `pref 8990 from fdfe:dcba:9876::/126 iif lo lookup 2022` (the rule sing-box means); the
rule was gone after a normal stop.

Both fixed and re-measured on the same machines (build `ee6d6e76`, all six linux test binaries pass on both):
`52d3aa26` adds the IPv6 reply rule after every capture start (Fedora, strict rpfilter: user and root IPv6
through the capture 3 of 3, internet over IPv6 3 of 3; the rule is gone after a stop and after `kill -9` + stop;
0 AVC). `ee6d6e76` makes `service install` write `/etc/systemd/networkd.conf.d/noctis.conf` and restart networkd
once when networkd runs (Ubuntu: the restart kept the installing SSH session; afterwards a networkd restart, a
`networkctl reconfigure` and a `netplan apply` each left the session captured; `doctor` shows the line;
uninstall removes the file; Fedora, without networkd, gets nothing).

### The remaining G14 scenarios, on the same two machines (builds `8382b310` to `05ae21cc`)

| Scenario | Result |
|---|---|
| state after a session (nft ruleset without counters, `ip rule`/`ip -6 rule`, all route tables, resolv.conf, resolvectl, links) | after a normal stop: identical to before. After `kill -9` of the core + stop: sing-box's rules that do not point at table 2022 (`not dport 53 lookup main suppress_prefixlength 0`, `iif noctis0 goto 9010`, v6 `from ::/1` and `from 8000::/1 iif lo goto 9010`, `nop` at 9010) stayed. Harmless, but not the machine's state. **Fixed** (`cc2352f3`: the cleaner removes exactly those shapes between priorities 9000 and 9010); afterwards identical on both, and the leftovers of earlier runs were swept |
| kill-broker (`kill -9` of the broker, owner alive) | PASS: systemd back in 2.6 s; the new broker kills the left-over core, holds the filter, the session's owner takes it back; traffic flows again; root bypass refused throughout |
| hung-broker (`kill -STOP`) | PASS, fail-closed: traffic keeps flowing through the running core; Ctrl+C returns after ~35 s with the filter still loaded; after `kill -CONT` the broker tears down by itself. The CLI said only `stopped.` though the network was still blocked — **fixed** (`05ae21cc`): "The network may still be blocked: the privileged component did not confirm that it gave it back (… i/o timeout). It does once it answers; if it stays blocked, run: …" (shared with macOS) |
| precapture (a connection opened directly before mode 3) | PASS: after mode 3 is up it sends nothing more (0 bytes in 6 s) and is reset |
| browser (the extension stand-in `nmdrive.py` drives `noctis-host`; core sing-box, xray, mihomo; the proxy on the other VM, so a direct dial is a refused LAN dial) | PASS for all three: the helper restarts the core through the broker's gateway ("dialling through the broker's gateway"), it fetches within the first second, and after mode 3 it dials directly again within 1 s. `noctis-host` has no Linux installer yet (README), so this is not a shipped path |
| browser-late (the browser cores started under mode 3) | PASS for all three |
| mode-3 session against a server on another machine, by IPv4 and by IPv6 (ULA) | PASS: user, root and IPv6 through the capture; the other machine's bench saw the connections |
| NetworkManager disconnect / connect of the uplink (Fedora; the Wi-Fi drop analogue) | PASS: no route while down (fail-closed), session captured again after the connect, rules in place |
| session core xray or mihomo in mode 3 | not applicable: refused by design ("TUN is not qualified for xray in this version"); only browser cores follow mode 3 |
| real kernel suspend (s2idle via `/sys/power/state`) | **not measurable here**: the VMware arm64 guest froze and nothing woke it (RTC alarm `rtc-efi`, network, VM suspend/resume, keyboard); a hard reset then gave one more power-loss PASS (filter held at boot + 3 s) |
| the kernel's suspend sequence held 60 s (`pm_test=devices`, `pm_test_delay=60`, then `freeze`) | PASS on both: user space frozen and devices suspended for 60 s; afterwards captured, 5 rules, user, root and IPv6 through the capture |
| hibernation (Fedora: swap file, `resume=`/`resume_offset=`, `systemctl hibernate`, VM powered on again) | **not measurable here**: the image is written and the VM powers off; on power-on the image is read and control passes to the restored kernel, which then hangs (no tools heartbeat; VMware Fusion arm64 resets only one vCPU) and the host ends the VM after 20 s. `test_resume` (restore without power-off) hangs the same way. The hibernation setup was reverted |

A new session right after a power loss (Fedora): before `7a481f2f` the broker held the filter for the dead
session for the whole grace and refused a new `noctis up --system 3` with "tun is unavailable: internal: the
capture belongs to another session". Now the journal records the kernel's boot id; after a restart (a different
boot id) a new session takes the held capture over at once under the same filter. Live: power loss with mode 3
on, the broker held the network at boot + 4 s, a new `noctis up` at boot + 15 s was captured within 1 s ("session
ca79bb1f took over the capture held for 0a66ca09, which was running before the machine restarted"), user and
root through the capture, bypass refused, no grace end. Without a restart (a broker crash with the CLI alive) only
the held session may resume, and another one is refused with "mode 3 is held for another session that was running
when the privileged component restarted; the network is given back in N s if it does not return".

Install now prints, on a host that did not track connections before it, that sessions opened before the install
may be cut at the first mode 3 start (`8382b310`), and `uninstall` no longer reports a failure removing the
conntrack table on a machine without nft.

Not measured here: a real kernel suspend.
