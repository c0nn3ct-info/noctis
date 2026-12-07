# wf

A copy of [github.com/tailscale/wf](https://github.com/tailscale/wf) at commit
`6fbb0a674ee67f6c9b99eb7ce8a4330bb0145ec9` (pseudo-version
`v0.0.0-20240214030419-6fbb0a674ee6`), BSD-3-Clause: see `LICENSE` and `AUTHORS`.
It controls the Windows Filtering Platform (WFP) for the noctis mode 3 guard
(`internal/broker/tun/wfp*.go`).

Kept: the library's Go sources. Left out: its tests (they need go-cmp), the
`cmd/wfpcli` tool, the generators, `generate.go` and `tooldeps.go` (staticcheck
as a module requirement).

Changed in noctis:

- Every Go file carries `//go:build windows`; `doc.go` keeps the package
  visible on other systems.
- `Session.Transaction(func() error) error`: one explicit
  `FwpmTransactionBegin0`/`Commit0` transaction, aborted (`FwpmTransactionAbort0`)
  when the function fails or panics.
- `Session.RulesFor(provider, layers...)`: the provider's rules through a
  `FWPM_FILTER_ENUM_TEMPLATE0` (providerKey, per layer, boot-time and disabled
  filters included), so other providers' filters are never parsed.
- A condition value the package cannot read (unknown field or data type)
  becomes a `*ValueError` in that rule's `Match.Value` instead of failing the
  whole listing; a layer field of an unknown type no longer fails `New`; an
  empty security descriptor no longer panics.
- `filterEnumFlags` hold the `FWP_FILTER_ENUM_FLAG_*` bit values of
  `fwptypes.h` (upstream numbered them 1 to 5); their generated `String` is
  gone.
- `zguids.go` spells its `windows.GUID` literals with field names, which
  `go vet` asks of another package's struct; the values are unchanged.
- A self-relative security descriptor (what `windows.SecurityDescriptorFromString`
  returns) is accepted as a condition value, and the blob's size is the copy's.
- `Session.SubscribeRuleChanges(provider, notify, layers...)` (`subscribe.go`):
  `FwpmFilterSubscribeChanges0`/`FwpmFilterUnsubscribeChanges0` with a
  `FWPM_FILTER_ENUM_TEMPLATE0` per layer restricted to the provider, so only
  that provider's adds and deletes call `notify`. All subscriptions share one
  `windows.NewCallback` (its slots are never freed); the context the engine
  passes back is an id, not a Go pointer. The two calls are hand-added to
  `zsyscall_windows.go` in mkwinsyscall's form, with the uint32 truncation.
