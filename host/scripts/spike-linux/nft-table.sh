#!/bin/sh
# Renders the fail-closed table of spec §6.1 by hand (no Go code exists yet).
# usage: nft-table.sh <iface|""> <gid> <respect-rules|bypass> [spike-safety-peer]
iface=$1 gid=$2 lan=$3 peer=$4
cat <<HEAD
table inet noctis {}
delete table inet noctis
table inet noctis {
	chain output {
		type filter hook output priority filter; policy accept;
		oif "lo" accept
HEAD
[ -n "$peer" ] && printf '\t\tip daddr %s tcp sport 22 accept\n' "$peer"
[ -n "$iface" ] && printf '\t\toifname "%s" accept\n' "$iface"
cat <<MID
		meta skgid $gid accept
		udp sport 68 udp dport 67 accept
		ip6 daddr { fe80::/10, ff02::/16 } udp sport 546 udp dport 547 accept
		ip6 daddr { fe80::/10, ff02::/16 } icmpv6 type { nd-router-solicit, nd-neighbor-solicit, nd-neighbor-advert } accept
		ip6 daddr ff02::16 icmpv6 type mld2-listener-report accept
		ip daddr 224.0.0.22 ip protocol igmp accept
		ip daddr 224.0.0.251 udp dport 5353 accept
		ip6 daddr ff02::fb udp dport 5353 accept
MID
if [ "$lan" = bypass ]; then cat <<LAN
		meta l4proto { tcp, udp } th dport { 53, 853 } reject
		ip daddr { 10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16, 169.254.0.0/16 } accept
		ip6 daddr { fc00::/7, fe80::/10 } accept
LAN
fi
cat <<OUT
		meta l4proto tcp reject with tcp reset
		reject with icmpx admin-prohibited
	}
	chain forward {
		type filter hook forward priority filter; policy accept;
OUT
[ -n "$iface" ] && printf '\t\toifname "%s" accept\n\t\tiifname "%s" ct state established,related accept\n' "$iface" "$iface"
if [ "$lan" = bypass ]; then cat <<LAN
		ip daddr { 10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16, 169.254.0.0/16 } accept
		ip6 daddr { fc00::/7, fe80::/10 } accept
LAN
fi
cat <<TAIL
		meta l4proto tcp reject with tcp reset
		reject with icmpx admin-prohibited
	}
}
TAIL
