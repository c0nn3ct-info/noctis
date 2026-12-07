#!/bin/bash
# After `vagrant up` (which provisions over the NAT adapter), move the VM to
# host-only networking and make the Mac's pf what validate-tun-darwin.sh needs:
# Disabled, with the stock main ruleset.
#
# Why: on Apple Silicon, VMware Fusion's vmnet runs macOS InternetSharing, whose
# daemon (pfd) enables pf and adds `com.apple.internet-sharing` anchors to the
# main ruleset whenever a VM is up, in every network mode. The validation script
# refuses to start unless pf is Disabled and the main ruleset is stock, because
# its restore disables pf. A host-only VM needs neither NAT nor pf, so pf is put
# back after the VM is up; the VM then has no internet, which a scenario never
# needs. Run as the owner; uses sudo -n for pfctl. Writes bench.env.
set -euo pipefail
cd "$(dirname "$0")"
. ./pf-state.sh
# bench-up.sh recorded pf before the VM existed. Without that record, or with a
# firewall that was Enabled or non-stock then, this refuses rather than disabling
# anything: pf is somebody else's to switch off.
if [ ! -s "$PF_SNAPSHOT" ] || [ "$(pf_snap flag)" != Disabled ] || [ "$(pf_snap stock)" != yes ]; then
	echo "bench-hostonly: no record of pf as Disabled and stock from before the VM (run bench-up.sh); refusing to change pf" >&2
	exit 2
fi
VR="/Applications/VMware Fusion.app/Contents/Library/vmrun"
VMX=$(find "$PWD/.vagrant" -name '*.vmx' | head -1)
KEY=$(find "$PWD/.vagrant" -name private_key | head -1)
"$VR" -T fusion stop "$VMX" soft >/dev/null 2>&1 || true
sleep 8
sed -i '' 's/ethernet0.connectiontype = ".*"/ethernet0.connectiontype = "hostonly"/' "$VMX"
"$VR" -T fusion start "$VMX" nogui >/dev/null 2>&1
IP=$("$VR" -T fusion getGuestIPAddress "$VMX" -wait | tail -1)
sleep 3
sudo -n pfctl -d 2>&1 | grep -v ALTQ || true
sudo -n pfctl -f /etc/pf.conf 2>&1 | grep -v -e ALTQ -e flushing -e 'present in the main' -e 'See /etc' -e '^$' || true
printf 'VM_IP=%s\nVM_KEY=%s\n' "$IP" "$KEY" >bench.env
cat bench.env
sudo -n pfctl -s info 2>&1 | grep Status
