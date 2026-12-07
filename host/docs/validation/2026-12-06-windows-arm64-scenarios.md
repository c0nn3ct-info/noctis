# The CLI on windows/arm64: live scenarios

Machine: Windows 11 Enterprise arm64, build 26200 (Vagrant box `stromweld/windows-11` 202511.21.0, run by QEMU 11.1
with HVF on an M3 Mac — UTM's GUI blocked on the import, the box's own UTM config was replayed by hand: virt,
2 vCPU, 4 GiB, NVMe disk, virtio-net, UEFI, no TPM). Windows Defender Firewall on in every profile; IPv6 switched off by
the image (`DisabledComponents = 0xFF`). The tests ran over WinRM as the built-in administrator; sessions that must
outlive a WinRM call ran from Task Scheduler as the box's user.

Bench: a sing-box 1.13.13 vless server on the Mac (reached from the VM as 10.0.2.2:20001, which is the VM's LAN) and
a target `wan.test:8088` that exists only on the bench (hosts entry → the Mac's 127.0.0.1:8088, "wan-ok"), so a
fetch of it proves the request went through the proxy; the Mac's own uplink was unreliable and is not used.
Builds: `cli-windows` 157c3451 … 0d113b37; capture core sing-box 1.13.13 windows-arm64 (Wintun embedded).

## Modes 0–2

| Scenario | Result |
|---|---|
| `doctor` | PASS: cores, "Mode 3 on Windows" (BFE, service, Noctis filters, adapter, IPv6 off) |
| mode 0 `up` / `status` / `stop` | PASS: HTTP and SOCKS listeners fetch `wan.test` (~695 MB/s); `stop` from another process ends the session; no core left |
| mode 1 `env` | PASS: PowerShell syntax by default, `--shell cmd` gives `set` lines |
| mode 1 `run --server` | PASS: the child sees the proxy variables and reaches the proxy; a child's exit code (7) is the CLI's; no core left |
| mode 1 `run`, `noctis stop` from another process | PASS (F5a): a stop request ends the command's job at once (`TerminateJobObject`, exit 1, a killed command's) and `run` says so on stderr ("the command was ended at the request of pid …"); no console event is generated, so the batch script, sibling sessions and harness on the same console are untouched. The graceful stop is Ctrl+C typed in the command's window, which the console delivers to the command. Covered on the VM by `TestStopRequestEndsTheJob` (ended within 1 s, no Ctrl+C in a console of its own), `TestRunStoppedByRequest` and `TestRunStoppedByCommand`. Before F5a the request was a console-wide Ctrl+C (`GenerateConsoleCtrlEvent` group 0), removed after review B2 |
| mode 2 `up --system 2` | PASS: WinINet per-connection settings `http=…;https=…`, bypass merged (`<local>;localhost;127.*;[::1]` + the user's), PAC off; .NET fetch through the system proxy; `stop` restores exactly |
| mode 2, CLI killed | PASS: the core dies with it (Job Object); the proxy stays pointed at the dead port; `noctis recover` restores the user's corporate proxy, bypass list and PAC URL byte for byte |
| TUI | not tested (WinRM has no console) |

## Mode 3

| Scenario | Result |
|---|---|
| `service install` (elevated) | PASS: SCM service `noctis-broker` (LocalSystem, automatic, depends on BFE, restart on failure), owner = the user's SID, `sing-box.exe` readable only by SYSTEM and Administrators, `%ProgramData%\Noctis` SYSTEM + Administrators only, pipe `\\.\pipe\noctis-broker`; reinstall over a running older build works |
| first start on a machine with IPv6 off | **FAIL, fixed** (87b8d631): the core could not give the capture interface its v6 address ("set ipv6 address: Element not found"); the CLI now blocks IPv6 instead of proxying it where `DisabledComponents` switches it off, and `doctor` says so |
| baseline | PASS: `noctis0` 172.19.0.1 with the default route; names answered with fake addresses (198.18.0.x); user and LocalSystem processes reach `wan.test` through the capture; the LAN (10.0.2.2) refused under `respect-rules`; a socket bound to the physical address refused; 18 Noctis WFP filters (persistent, boot-time blocks, forward layer), 19 on the final build |
| inbound connection opened before the start | PASS: a WinRM command running across the start completed |
| `kill` of the capture core | PASS: session blocked, the CLI says so; names and the LAN refused; filters kept; `noctis stop` removes filters, adapter and routes, LAN open |
| next start after a killed core | **FAIL, fixed** (T3, 1d29bed8): the killed core's Wintun device stayed (non-present) and every later start was refused; it is now removed at start, teardown, recovery and unblock |
| restart of the service with a session | PASS (T3): the session resumes |
| power loss (QEMU `system_reset`) with a session | PASS: the filters are there from boot (persistent); the broker holds the network 60 s; a new `up` at boot + 25 s is captured in 1.2 s ("took over the capture held for …") |
| power loss, nobody comes back | PASS: at boot + 85 s no filters, LAN open, no Wintun device ("no session came back within the grace window") |
| another program deletes every Noctis filter | PASS: reloaded in ≈ 60 ms from the WFP change notification (T4, c3873ea7); the 5 s periodic check stays as the fallback; logged |
| `noctis-broker unblock` | PASS (T3): filters, device and journal removed |
| `service uninstall` | PASS: service, `Program Files\Noctis`, `ProgramData\Noctis` removed, no filters, network open; the running uninstaller is renamed and deleted at the next restart |
| final build 0d113b37, end to end | PASS: install, `up --system 3` captured in a scheduled task's session, `wan.test` through the capture, LAN refused, 19 filters; `stop`, `service uninstall`: no service, no folders, 0 filters, LAN open |

## Unit and integration tests on the VM

Every package's test binary (windows/arm64, `-count=1`, elevated) passes on 0d113b37: 28 of 28, including the live WFP
tests (test provider only), the SCM service tests, the named-pipe transport and the fake-core suites of the CLI, the
app and the engine. Skipped on Windows, each with the Windows path that covers it instead: chmod-based write-failure
cases (a mode is no guard there; seams cover the failure paths), unix layout and unix-socket tests, and the `run`
console Ctrl+C tests, which cannot run under WinRM (WinRM gives the test no console). The stop-request tests run there
since F5a, when a stop request stopped being a console event.

## Defects found on the real machine and fixed

Besides the two above: WFP error codes arrive sign-extended on arm64 (every "not found" check failed); the Go
`FWPM_FILTER0` was 8 bytes too long (weights read back as 0); the polite stop raced the core's console creation; a
denied pipe client deadlocked with the broker (no write buffer on a pipe); a stop while the service was still
starting was refused (T1, 43a44fdc); files written owner-only (backups with credentials, exported logs) kept their
folder's inherited rights, and a file standing where a state directory should be listed as an empty directory (T2). After two whole-branch reviews and a re-review of their fixes, also fixed: DHCP permits bound to the DHCP client's
account (a user socket on port 68 was let out); route cleanup only on the capture's own Wintun adapter; startup
recovery kept pending, visible and retried after a transient journal or flush failure; recovery and the grace window
independent of a squatted pipe name; emergency unblock ends only the service's own process with its restart held;
the UAC output channel checked on the handle; upgrades hold the service idle; pipe clients judged by the connection's
own token; an elevated first run no longer locks out unelevated commands; owner-only files private from creation; an
owner's start time read without opening the process; a stop request ends only the `run` command's job. Full list and
evidence in the SDD ledger.

## Not measured here

A machine with UAC on (the VM has `EnableLUA = 0`: the UAC prompt and a UAC-filtered token were exercised only
through a restricted token and seams), Windows on amd64 and a standard user's own interactive session (the test user
had no batch-logon right; the ACL and the WFP user condition were checked instead — the latter with real traffic by
T1): all three measured since on Linode, see `2026-12-06-amd64-linode.md`. Still not measured: WSL2/Hyper-V guests, a
real laptop's sleep and Wi-Fi changes.

## Known limits

A program running as administrator that deletes the Noctis filters while a capture runs leaves a window of about
60 ms (measured above) before the guard reloads them. In that window an IPv4 flow already routed out of a physical
interface, and allowed by the ordinary firewall, can leave directly: the capture core's own `strict_route` has no
general IPv4 block. An administrator is outside what the filters defend against: one can as well stop the service,
change the routes or uninstall Noctis.

Guests bridged onto an external Hyper-V switch are switched below the host's IP stack, where the filters (ALE connect
and IP forward) do not see them: they are outside the capture, as bridged guests are on Linux, where br_netfilter
is off.

`noctis service install` over a running service holds it idle with the uninstall's drain (the administrator-only
broker request that refuses new sessions until the SCM has stopped the service). A service whose broker predates
the drain cannot be held: its status is read instead, and its journals are compared again once it has stopped. A
capture it started in between leaves its journal behind (the stop keeps the capture fail-closed), so the upgrade is
undone and the old service started again; a proxy session it granted in between is given back by the stopping
broker and goes unseen. A service that cannot say whether it is idle is taken as busy; `--force` replaces it anyway.
