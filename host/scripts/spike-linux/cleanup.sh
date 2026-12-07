#!/bin/sh
# Dead-man and normal cleanup: everything the spike can leave behind.
pkill -9 -f '/tmp/spike/sing-box' 2>/dev/null
pkill -9 -x sing-box 2>/dev/null
nft delete table inet noctis 2>/dev/null
for fam in -4 -6; do while ip $fam rule del table 2022 2>/dev/null; do :; done; done
ip link del noctis0 2>/dev/null
if [ -f /tmp/spike/resolv.conf.orig ]; then cp -P /tmp/spike/resolv.conf.orig /etc/resolv.conf; fi
[ -f /tmp/spike/resolved-was-inactive ] && systemctl stop systemd-resolved 2>/dev/null
exit 0
