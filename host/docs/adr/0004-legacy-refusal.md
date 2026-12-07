# 0004. A browser helper that cannot join mode 3 is refused before anything changes

Status: accepted (2026-11-03). Design §2 ("noctis-host helper"), §4 ("Legacy").
Evidence: `host/docs/validation/2026-11-03-darwin-arm64-legacy.md`, and the
browser scenarios (`...-browser.md`, `...-browser-late.md`).

## Context

While mode 3 is active the broker's filter lets nothing leave a physical
interface except the gateway's group. A browser core that still binds its
outbounds to the physical adapter (`bind_interface`, the helper's behaviour
before mode 3) is blocked by that filter, and the browser stops working with
nothing on screen saying why. A helper that follows mode 3 dials through the
broker's gateway instead, and restarts its core when the capture's generation
changes.

## Decision

Mode 3 refuses to start, before any OS mutation, while a live browser helper
that does not follow mode 3 is registered. The test is the registry record the
helper writes (`~/.../run/sessions/<id>.json`): `surface` is `browser` and
`tunAware` is absent or false, and the record's owner is a running process. The
refusal names the upgrade: "the browser helper is too old for mode 3; update the
noctis extension's helper". It happens in `modeThreeRefusal`, ahead of the
broker call, so no scope is leased, no anchor loaded, no pf reference taken.

The registry is only ever a reason to refuse, never a source of allow. A record
whose owner is dead is stale and does not refuse (Entry.Alive). A registry that
cannot be read is no evidence either way, and mode 3 goes on.

What it cannot see: a helper older than the registry record writes none, so a
browser running one looks like no browser. There is no other trace of it to look
for, and none is invented. That residue is the cost of the refusal being
cheap and local; the filter still fails closed for such a browser, which stops
rather than leaks.

## Measured

On macOS 27.0.1 (arm64), with the broker running and a record for a live process
with `surface: browser` and no `tunAware`: `noctis up --system 3` exited 5 with
that message; pf stayed Disabled, the anchor stayed empty, no `tun.json` journal
appeared and the broker's journal never left `none`. With the record's owner
dead, the same command started mode 3 and the capture came up. The helper that
does follow mode 3 (all three cores, sing-box, xray and mihomo) was started
before mode 3 (it restarted through the gateway: "mode 3: dialling through the
broker's gateway") and after it (it launched through the gateway), kept
fetching, and went back to dialling directly when mode 3 ended.

## Consequences

The one-time cost of an old helper is a message and an upgrade. A real browser
extension was not driven in this bench (the extension's native-messaging side
was stood in for by `host/scripts/bench/nmdrive.py`), so the registry write on
the extension's real start path rests on the helper's own tests.
