# Mode 3 on macOS: the open checks of the linux round, in a macOS 27.2.1 guest

Machine: a macOS 27.2.1 (26B131) guest on Virtualization.framework (VirtualMac2,1, 4 CPU, 6 GB, NAT network
192.168.64.0/24) on an M3 host, run headless from the restore image; tester an administrator with sudo. Bench on the
host: a sing-box 1.13.13 vless server on 192.168.64.1:20001 and a target `wan.test:8088` that exists only behind it,
so a fetch of it proves the request went through the proxy; a LAN target on 192.168.64.1:8090. Build: `cli` d78b42a3,
then the fix below. Each session was one script in the guest (start, checks, stop, state diff), because the first run
showed that mode 3 cut the SSH it was started from.

These are the three checks spec §11 (2026-12-05-linux-mode3-design.md) left for a Mac, plus the linux round's D2.

| Scenario | Result |
|---|---|
| baseline, both LAN policies | PASS: `wan.test` as the user and as root, HTTPS to a real site over v4 and v6, names answered with fake addresses (198.18.0.0/15, fc00::/7); `--interface en0` refused; the LAN target reached through the capture (`respect-rules`) or directly (`bypass`) |
| power loss with a session (hard stop of the VM) | PASS: SSH answered for a few seconds of the boot (the LaunchDaemon cannot be ordered before the network, a known limit), then the broker loaded the anchor, switched pf on and held the network: "a session was running when the broker last stopped; the filter is up and holds the network for 1m0s"; 69 s after the boot "no session came back within the grace window; the network is given back", pf Disabled, no references, anchor empty |
| `sudo pfctl -d` during a session | PASS: pf Enabled again within 6 s, "the packet filter was switched off by another program and has been switched on again" |
| `sudo pfctl -a com.apple/noctis -F rules` | PASS: the anchor loaded again within 7 s, "the firewall table was removed by another program and has been loaded again"; `wan.test` still through the capture |
| `kill -9` of the capture core | PASS: `blocked`, nothing leaves (`wan.test` and `--interface en0` both fail); Ctrl+C gives the network back |
| state after a stop | PASS: pf status, references, rules, routes, DNS and interfaces as before the session (the only difference once was the gateway's cloned host route, made again on use) |
| inbound connections (§11 hypothesis) | **FAIL, then fixed**: see below |
| `service uninstall` (D2 of the linux round) | PASS: `/var/run/noctis`, `/usr/local/libexec/noctis`, the `noctis-gw` group, `/Library/Application Support/Noctis` and the LaunchDaemon gone; pf Disabled, anchor empty |

## Inbound connections

Under either LAN policy, while a session ran, no inbound connection got an answer: SSH from the host, and a
`nc -l 9999` the host connected to, answered only at the moment the guard check switched pf off. The SSH session the
session was started from was cut at the start, and so was any other open one.

Cause: every pass of the anchor is outbound, and a tcp pass keeps state only from a SYN (`flags S/SA`). The stock
pf.conf passes nothing, so an inbound SYN goes through without state, and the reply SYN-ACK matches no pass and meets
`block return out quick`. A flow open before the filter came up has no state either. The linux spike's note that "on
macOS pf's state passes them" (L8) assumed a state nothing creates.

Fix: the anchor gets one inbound rule, `pass in all flags any keep state`, right after the stateless loopback and utun
passes. It matches no outbound packet, so no connection this machine opens leaves by it (the linux table's
`ct direction reply accept`); `flags any` lets an open flow pick its state up from its next inbound packet; it is not
quick, so an inbound rule of the user's own later in the ruleset still decides. `VerifyLoaded` wants it read back
exactly once and in that form. Measured first from a separate anchor, then with the built broker, both policies:
`nc` and a new SSH answered at once, the SSH session open since before the start ran through the whole session
(start, guard checks, killed core, stop), and the rest of the table above was unchanged.

## Not measured here

A real Mac's sleep and Wi-Fi changes; inbound connections from beyond the local subnet (their replies follow the
default route into the utun, as on linux). Two fetches in twenty failed in the guest with no session at all (the
host's own VPN), so a single failed fetch in these runs is not evidence.
