# n2: the first-lookup stall of the system resolver, mode 3 on darwin/arm64

This is a ledger of measurements, not a scenario record: nothing here is a script's
output unless it says so. It exists because the cause of the stall was first written
down only in the report of fix round 2, and the stated trigger was wider than the
data (re-review 2, R6). Machine: macOS 27.0.1 (26A434), Darwin/arm64, the real Wi-Fi
network (default gateway 10.50.0.1; resolvers 8.8.8.8, 192.168.1.1, 1.1.1.1, 10.1.10.1).
"Hijack" below is a query to the capture's own resolver (`dig @203.0.113.53`);
"system lookup" is the first lookup by name through mDNSResponder (`dscacheutil`,
or `curl` of a fresh name).

## What the stall is

The first system lookup after a capture came up took about 20 s, four resolvers at
five seconds each, while the capture's own resolver answered at once. So it is
mDNSResponder's state, not sing-box's FakeIP or DNS, not the gateway's first dial and
not the routes added for the resolvers.

## Measurements

Hand-run in fix round 2 (by `networksetup -setdnsservers`, `killall -HUP mDNSResponder`,
`dscacheutil` and `curl`, one capture start each). No raw log was kept for these; the
figures are those written in the round-2 report at the time.

| Priming before the start | Flush at the start | System lookup | Hijack |
|---|---|---|---|
| DNS change, then a hand HUP | no | 20.1 to 20.4 s (about four resolvers at 5 s), reproduced each time | 0.0 s |
| DNS change alone | no | 0.0 s | 0.0 s |
| a hand HUP alone | no | 0.0 s | 0.0 s |
| two hand HUPs, no change | no | 0.0 s | 0.0 s |
| none | no | 0.0 s | 0.0 s |
| none, three starts in a row | yes | 0.0 to 0.1 s each | n/a |

Removing the resolvers' routes from the capture changed nothing either way. The
curl by name that followed the stalled lookup took 0.1 s (the cache was warm).

Scenario records (script output, `host/docs/validation/`), same machine:

| Record | What preceded the start | First lookup |
|---|---|---|
| dns-router, round 2 | DNS servers changed to the VM's address about 3 s before the start; the start flushed (a HUP) | answered within a 10 s curl; the protected window was 2.5 s in all |
| router-gw-dns, round 3 | DNS servers changed to the gateway, then the start (flush on start) | 0.0 s (the wait allowed 30 s) |
| dns, round 3, first run | the lan scenario's teardown flush, no DNS change | 4.1 s by curl (curl waited at most 5 s, so the check passed); the record was overwritten by the rerun |
| dns, round 3, rerun | the same | 0.0 s; the capture's own resolver 0.0 s; the first lookup after the teardown 0.1 s |
| dns, round 2, after router-gw-dns | a DNS-changing scenario just before | 5.1 s once; 0.0 s on the next run |
| dns, round 1 | the preceding scenario's state | 14 s in one run, curl by name failing three times at 5 s in another |

## What the data supports

- **Measured trigger:** a DNS configuration change followed by a HUP of mDNSResponder,
  both issued before a start that does not itself flush, then the first system
  lookup. That gave 20 s every time it was tried (the first row).
- **Not the trigger, as measured:** a change alone, a HUP alone, two HUPs, nothing, and
  starts with the flush and no DNS change.
- **Contradicted as a general rule:** "a DNS change followed by a HUP precedes the
  start". The dns-router and router-gw-dns scenarios do exactly a change and then the
  start's own HUP, and the first lookup did not stall (dns-router: answered within
  10 s with a 2.5 s window; router-gw-dns: 0.0 s). What differs from the stalled case
  is not known: the HUP's own timing after the change (about 3 s in dns-router, a hand
  HUP in the stalled case), or whether the HUP came before or after the capture.
- **Unexplained:** the 4.1 s first lookup of the round-3 dns run, and the 5.1 s and
  14 s earlier ones, none of which had a DNS change just before them (the 5.1 s and
  14 s had a DNS-changing scenario before them). Only the 4.1 s run has a record of
  its conditions; the immediate rerun measured 0.0 s, with the capture's own
  resolver at 0.0 s in both.

So the stated trigger is "a DNS configuration change and then a HUP, both before the
start", and nothing wider. A network switch followed by the broker's teardown flush
could meet something like it; that is not measured. The broker's flush at start, retry,
resume and teardown stays: it is what removes stale fake addresses, and no measurement
shows it causing the stall.

## Open

- No controlled repeat of the first row with raw logs exists. A scripted matrix (change
  and HUP timings, before and after the start) would settle the HUP-timing question; it
  was not run in this round.
- The dns check's threshold is what curl is given (5 s). Its label said 3 s until fix
  round 3; the time is reported in every dns and router-gw-dns record.
