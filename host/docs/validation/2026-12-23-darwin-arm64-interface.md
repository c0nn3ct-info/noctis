# The reworked terminal interface on macOS: modes 2 and 3 in a macOS 27.3.1 guest

Machine: a macOS 27.3.1 (26C91) guest on Virtualization.framework (4 CPU, 6 GB, NAT network 192.168.64.0/24) on an M3
host, installed for this from Apple's restore image. Bench on the host: a sing-box 1.13.13 vless server on
192.168.64.1:20001, a target `wan.test:8088` that only the server can reach, and one on 192.168.64.1:18088 that says who
asked. Builds: 96fdab5c, then the fixes below. Every session was started, switched and ended through the interface
(`noctis ui` in tmux, over SSH, as an administrator) with the keys a person presses. This closes what the
[amd64 record](2026-12-23-amd64-linode-interface.md) left open.

The guest's router is also its DNS server, as on a home network, which is what brought D1 out.

## Mode 2, over a corporate proxy that was already set

HTTP and HTTPS proxies, a SOCKS one switched off, three bypass entries, a PAC address and auto-discovery were set first.
"Restored" compares every `networksetup -get…` of the service and `scutil --proxy`.

| Way to end the session | Result |
|---|---|
| `x`; the core killed; the window closed; SIGTERM; `noctis stop` in another window; `q`, then `y` | PASS, all six: a program that follows the settings (URLSession) went through the server while connected; settings restored, no core left |
| a proxy with a user name (`HTTPUser`) | PASS: kept. The password was not tested: `networksetup` cannot store one from SSH |
| power loss with a session | PASS once noctis is opened: macOS keeps proxy settings across a restart, so until then programs that follow them have no network; opening the interface puts them back |

## Mode 3

| Scenario | Result |
|---|---|
| connected | PASS: the user's and root's traffic by the server, a name only the server knows, https by name on a fake address, a socket bound to en0 refused |
| `x`, window closed, SIGTERM, `noctis stop`, `q` then `y` | PASS after D1: pf, its references, both rule sets, static routes, resolvers and interfaces as before |
| the capture core killed | PASS: "Traffic is blocked", nothing leaves; Retry brings the capture back; killed again, Restore gives the network back after a confirmation |
| whole machine switched to local proxy while connected | PASS |
| power loss with a session | PASS: held from 10 s after the boot, given back 60 s later; the card explains it and says when it is over (after D2 also when it was opened first) |
| a new session within those 60 s | PASS: up at 18 s, still up after the minute, the network as before once disconnected |
| `service install` whose receipt cannot be written, first and as an update | PASS: a first install leaves nothing; an update leaves the previous receipt, version and running service |

## Found and fixed

| | Defect | Fix |
|---|---|---|
| D1 | macOS keeps a host route to the default gateway. When the router is also the DNS server the capture replaces it, and it did not come back afterwards. Invisible where the router is inside the subnet; with a /32 address the machine had no network after disconnecting until it joined the network again ("Could not connect to server") | The broker records the route before the capture and puts it back on every path that ends one ([ADR 0005](../adr/0005-resolvers-routed-into-the-capture.md), last amendment). Live: the same /32 network has its route and answers after disconnecting |
| D2 | An interface opened in the seconds between the boot and the service's start asked about a held network once, got no answer and went on saying "Not connected" for the whole minute | It asks again until the service answers, for at most a minute. Live: opened at 7 s, "The network is held closed" at 10 s, "The network is open again." at 70 s |

## Notes

- For about three seconds after a boot, between the network and the service, traffic leaves directly. launchd cannot order
  a daemon before the network; known since the [guest record of 2026-12-07](2026-12-07-darwin-arm64-guest.md).
- One https fetch in the first session failed because the bench's own lookup timed out on the host's Wi-Fi (the server's
  log says so); the repeats passed.

## Not measured here

Sleep and a change of Wi-Fi on a real Mac; a proxy password; Warp, Terminal.app and PyCharm's terminal.
