#!/bin/bash
# Helpers for the bench's handling of pf (sourced by bench-up.sh, bench-down.sh and
# bench-hostonly.sh). pf's state is the user's: it is recorded before the VM
# exists and put back exactly, and never switched off if somebody else switched it on.
PF_SNAPSHOT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/pf-before.txt"
PF_STOCK='scrub-anchor "com.apple/*" all fragment reassemble
anchor "com.apple/*" all
--
nat-anchor "com.apple/*" all
rdr-anchor "com.apple/*" all
--
dummynet-anchor "com.apple/*" all'
pf_flag() { sudo -n pfctl -s info 2>&1 | awk '/^Status:/{print $2}'; }
pf_main() { { sudo -n pfctl -s rules; echo --; sudo -n pfctl -s nat; echo --; sudo -n pfctl -s dummynet; } 2>/dev/null; }
# pf_snapshot records the enabled flag and whether the main ruleset is the stock one.
pf_snapshot() {
	local flag stock=no
	flag=$(pf_flag)
	[ "$(pf_main)" = "$PF_STOCK" ] && stock=yes
	printf 'flag=%s\nstock=%s\n' "$flag" "$stock" >"$PF_SNAPSHOT"
}
pf_snap() { sed -n "s/^$1=//p" "$PF_SNAPSHOT" 2>/dev/null; }
