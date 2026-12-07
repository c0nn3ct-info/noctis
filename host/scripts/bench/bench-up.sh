#!/bin/bash
# The whole bring-up: record pf, vagrant up, host-only network. Run as the owner.
#
# pf is recorded BEFORE the VM exists. If it is Enabled (somebody else's firewall,
# a VPN kill switch, Internet Sharing) or its main ruleset is not the stock one,
# this REFUSES: the bench would have to turn that off to satisfy the validation
# script, and a firewall somebody else enabled is not the bench's to disable.
set -euo pipefail
cd "$(dirname "$0")"
. ./pf-state.sh
pf_snapshot
if [ "$(pf_snap flag)" != Disabled ] || [ "$(pf_snap stock)" != yes ]; then
	echo "bench-up: pf is $(pf_snap flag) with a $([ "$(pf_snap stock)" = yes ] && echo stock || echo non-stock) main ruleset before the VM exists; refusing to touch it" >&2
	rm -f "$PF_SNAPSHOT"
	exit 2
fi
vagrant up --provider vmware_desktop
./bench-hostonly.sh
