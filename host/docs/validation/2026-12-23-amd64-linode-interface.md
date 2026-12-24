# The reworked terminal interface on amd64: Ubuntu 26.04, Fedora 44, Windows 11

Machines: Linode (Washington), KVM, all amd64. Bench as in the [2026-12-06 record](2026-12-06-amd64-linode.md): a
sing-box 1.13.13 vless server on a fourth machine and a target `wan.test:8088` that only the server can reach. Builds:
e968b4fd, then the fixes below. Every session here was started, switched and ended through the interface (`noctis ui`
in tmux, on Windows over SSH and ConPTY) with the keys a person presses, not with `noctis up`.

## Mode 2, over a corporate proxy that was already set

A manual proxy, a bypass list and (Windows) a PAC address were set first; "restored" means the settings read back
the same, field by field.

| Way to end the session | Ubuntu, Fedora (GSettings) | Windows (WinINET) |
|---|---|---|
| `x` | PASS | PASS |
| the core killed | PASS, the card says the core stopped | PASS, the same |
| the window closed (SIGHUP; the ConPTY gone) | PASS | PASS |
| SIGTERM | PASS | – |
| `noctis stop` in another window | PASS | PASS after D3 |
| `q`, then `y` | PASS | PASS |

While connected a program that follows the settings reached `wan.test` through the server; no core was left after any
of the endings.

## Mode 3

| Scenario | Ubuntu, Fedora | Windows |
|---|---|---|
| connected | PASS: the user's and root's traffic by the server, names only the server knows, a socket bound to the physical interface refused | PASS: the same (user) |
| `x`, window closed, `noctis stop`, `q` then `y`; SIGTERM on linux | PASS: routes, rules, filters, resolver and adapters as before (`q` then `y` on Fedora) | PASS |
| the capture core killed | PASS: "Traffic is blocked", nothing leaves; Retry brings the capture back; killed again, Restore gives the network back after a confirmation | PASS |
| whole machine switched to local proxy while connected | PASS | PASS |
| power loss (`sysrq b`) or crash (NotMyFault) with a session | PASS: closed from boot, given back 60 s after the service started | PASS: the same |
| a new session within those 60 s | PASS (Ubuntu): takes the capture over | PASS: up in 3 s, nothing left in between, still up after the minute |
| `service install` whose receipt cannot be written, first and as an update | PASS after D1: a first install leaves nothing; an update leaves the previous receipt, version and running service | PASS |

## Test programs

linux/amd64 (Ubuntu 24.04): all packages pass. windows/amd64, elevated, four at a time: 28 of 28 after D4.

## Found and fixed

| | Defect | Fix |
|---|---|---|
| D1 | Undoing a first install on linux reported "the previous service did not start again" where there had been none | a6ecccab. Live: Ubuntu, Fedora, Windows |
| D2 | The card said "traffic blocked" while the list went on saying "connected" about the same server | f60ad999. Live: Ubuntu, Fedora, Windows |
| D3 | On Windows a file that one noctis was reading could be neither replaced nor removed by another. `noctis stop` once waited out its 30 s and reported a finished session as "has not finished yet" (1 of about 40); a write under a reader failed with "Access is denied" at the first try of a test | 5c6031a6: readers share the file for deletion, a replace or a removal waits up to a second for a program that does not. The service's version directory and receipt go the same way |
| D4 | Tests written on macOS and Linux that could not pass on Windows: the naive ones (since 2026-12-17), one of `unblock`, and two packages sharing one throwaway service name | 78ebdf99. Tests only |
| D5 | For up to a minute after a power loss nothing leaves the machine, and the interface opened then said only "Not connected" | 5b1c6fc4: the card says the network is held closed, why, and that it opens by itself within a minute, then says when it has. Live: Ubuntu, Fedora, Windows |

## Notes

- Windows on Linode: `install.wim` of the evaluation image applied to a raw disk from Linux (wimlib), booted through
  GRUB and wimboot into WinPE for `bcdboot`; full virtualisation, direct disk. A restart from inside is a power-off
  there, and the watchdog boots the machine again only a few times in a row.
- The first whole-machine connection after new binaries are put in place took 11 s (Defender reads them), the next
  ones 2–3 s. The card counts the seconds and offers Cancel meanwhile.

## Not measured here

macOS modes 2 and 3 through the interface: done the same day, [its record](2026-12-23-darwin-arm64-interface.md). Hyper-V, WSL2, a laptop's sleep.
