#!/bin/bash
# Runs inside the VM as root. Synthetic endpoints only:
#   203.0.113.10 / 2001:db8::10 / 10.99.99.10  origin (HTTP :8080) on lo
#   1.1.1.1                                    DNS responder (dnsmasq) on lo
#   :8388                                      shadowsocks (sing-box 1.13.13)
set -euo pipefail
export DEBIAN_FRONTEND=noninteractive
SB=1.13.13

cat >/etc/systemd/system/bench-addrs.service <<'UNIT'
[Unit]
Description=synthetic bench addresses
After=network-online.target
[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=/bin/sh -c 'for a in 203.0.113.10/32 10.99.99.10/32 1.1.1.1/32 2001:db8::10/128; do ip addr add $a dev lo 2>/dev/null || true; done'
[Install]
WantedBy=multi-user.target
UNIT
systemctl daemon-reload && systemctl enable --now bench-addrs.service

cat >>/etc/hosts <<'HOSTS'
203.0.113.10 origin.bench.test
2001:db8::10 origin.bench.test
10.99.99.10 nas.lan.test
HOSTS

apt-get update -y
apt-get install -y dnsmasq curl tcpdump
cat >/etc/dnsmasq.d/bench.conf <<'DNS'
# bind-dynamic: also answers on whatever address eth0 has or gains (the
# dns-router scenario adds one on the connected subnet).
listen-address=1.1.1.1
interface=eth0
bind-dynamic
no-resolv
address=/origin.bench.test/203.0.113.10
address=/origin.bench.test/2001:db8::10
address=/nas.lan.test/10.99.99.10
txt-record=origin.bench.test,"noctis-bench-txt"
DNS
systemctl restart dnsmasq

cd /tmp
curl -fL -o sb.tgz "https://github.com/SagerNet/sing-box/releases/download/v${SB}/sing-box-${SB}-linux-arm64.tar.gz"
tar -xzf sb.tgz
install -m 755 "sing-box-${SB}-linux-arm64/sing-box" /usr/local/bin/sing-box
mkdir -p /etc/sing-box
cat >/etc/sing-box/server.json <<'CFG'
{"log":{"level":"warn"},
 "inbounds":[{"type":"shadowsocks","tag":"ss","listen":"::","listen_port":8388,"method":"aes-128-gcm","password":"bench-synthetic-pw"}],
 "outbounds":[{"type":"direct","tag":"direct"}]}
CFG
cat >/etc/systemd/system/bench-ss.service <<'UNIT'
[Unit]
Description=bench shadowsocks
After=bench-addrs.service
[Service]
ExecStart=/usr/local/bin/sing-box run -c /etc/sing-box/server.json
Restart=always
[Install]
WantedBy=multi-user.target
UNIT
install -m 755 /tmp/origin.py /usr/local/bin/bench-origin.py
cat >/etc/systemd/system/bench-origin.service <<'UNIT'
[Unit]
Description=bench origin
After=bench-addrs.service
[Service]
ExecStart=/usr/bin/python3 /usr/local/bin/bench-origin.py
Restart=always
[Install]
WantedBy=multi-user.target
UNIT
systemctl daemon-reload
systemctl enable --now bench-ss.service bench-origin.service
sleep 2
curl -s http://203.0.113.10:8080/ && ss -ltn | grep -E ':(8388|8080)' && echo provisioned
# The VM resolves names with its own dnsmasq (wildcard for *.origin.bench.test),
# so a scenario can use a fresh name per run.
sed -i 's/^#\?DNS=.*/DNS=1.1.1.1/' /etc/systemd/resolved.conf
grep -q '^DNS=' /etc/systemd/resolved.conf || echo 'DNS=1.1.1.1' >>/etc/systemd/resolved.conf
systemctl restart systemd-resolved
