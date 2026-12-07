#!/bin/bash
# Destroy the VM and put pf back exactly as bench-up.sh recorded it (Disabled, with
# the stock main ruleset: bench-up refuses to record anything else).
#
# pf is restored even if `vagrant destroy` fails, and the failure is the exit
# status. pf is left alone, with a warning, if somebody else has enabled it: after
# the VM is gone the only holder of pf's enable reference that is the bench's is
# pfd, macOS Internet Sharing's daemon (it enabled pf because of the VM); a token
# held by anything else is somebody's firewall, and not the bench's to switch off.
set -uo pipefail
cd "$(dirname "$0")"
. ./pf-state.sh
VMX=$(find "$PWD/.vagrant" -name '*.vmx' 2>/dev/null | head -1 || true)
[ -n "$VMX" ] && "/Applications/VMware Fusion.app/Contents/Library/vmrun" -T fusion stop "$VMX" hard >/dev/null 2>&1
vagrant destroy -f
DESTROY_RC=$?
[ "$DESTROY_RC" = 0 ] || echo "bench-down: vagrant destroy failed ($DESTROY_RC); restoring pf anyway" >&2
if [ ! -s "$PF_SNAPSHOT" ]; then
	echo "bench-down: no record from bench-up.sh; leaving pf as it is" >&2
	exit "$DESTROY_RC"
fi
# Internet Sharing lets go of pf a little after the VM is gone.
for _ in 1 2 3 4 5 6 7 8 9 10; do
	[ "$(pf_flag)" = Disabled ] && break
	sleep 2
done
if [ "$(pf_flag)" = Enabled ]; then
	# Tokens: "PID Process-name TOKEN ..." lines under TOKENS:. Only pfd's are the bench's.
	others=$(sudo -n pfctl -s References 2>/dev/null | awk '$1 ~ /^[0-9]+$/ && $2 != "pfd"' | wc -l | tr -d ' ')
	if [ "$others" != 0 ]; then
		echo "bench-down: WARNING pf is Enabled by something other than the bench ($others token(s) not pfd's); leaving pf alone" >&2
		rm -f "$PF_SNAPSHOT"
		exit "$DESTROY_RC"
	fi
	sudo -n pfctl -d 2>&1 | grep -v ALTQ
fi
# Recorded: Disabled and stock. Disabled is the state now; the main ruleset is made
# stock if the VM left its anchors in it.
if [ "$(pf_main)" != "$PF_STOCK" ]; then
	sudo -n pfctl -f /etc/pf.conf 2>&1 | grep -v -e ALTQ -e flushing -e 'present in the main' -e 'See /etc' -e '^$'
fi
echo "pf now: $(pf_flag), main ruleset $([ "$(pf_main)" = "$PF_STOCK" ] && echo stock || echo NOT stock); recorded before: flag=$(pf_snap flag) stock=$(pf_snap stock)"
rm -f "$PF_SNAPSHOT"
exit "$DESTROY_RC"
