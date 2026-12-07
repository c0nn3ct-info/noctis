#!/bin/bash
# Root run for gate G14 (design §6): mode 3 on macOS against the Vagrant bench.
#
#   sudo host/scripts/validate-tun-darwin.sh --scenario NAME [--safety SECONDS]
#
# Scenarios, in design §6 order:
#   baseline precapture kill-capture kill-broker owner-death recover dns ipv6 lan
#   browser browser-late legacy
# plus two extras: broker-slow-restart (N2) and hung-broker (N1, N3)
# Each prints  SCENARIO <name> PASS|FAIL|SKIP <evidence path>  and writes the
# evidence file host/docs/validation/<date>-darwin-arm64-<name>.md.
#
# Fully autonomous: it asks nothing. While mode 3 is active or blocked the
# machine's own network is cut off, so a root safety net is started before
# anything is changed: after SAFETY seconds (a per-scenario default unless
# --safety is given) it flushes the anchor, kills the broker, the capture core and
# every process of the noctis-gw group, disables pf, and ends this script.
#
# Requirements (host/scripts/bench/README.md says how to get them):
#   * the bench VM is up and host/scripts/bench/bench.env exists (bench-env.sh)
#   * /tmp/noctis-bench/bin holds noctis, noctis-broker, noctis-host, tundrive and
#     embed/ (the cores), built from host/ at the commit being validated
#   * the capture core is installed root:wheel 755 under
#     "/Library/Application Support/noctis-dev/sing-box"
#   * pf is Disabled and the main ruleset is the stock one (refused otherwise,
#     because the restore disables pf and loads nothing back)
#
# The safety net follows the pattern the pf spike settled on (Task 3): decisions
# use grep -q and never `[ "$(...)" = ... ]`; cleanup first clears bash's output
# buffer; probe bytes go through /usr/bin/printf; the timer is killed only after
# the restore; pf is disabled whenever it was Disabled before.
set -u

ANCHOR=com.apple/noctis
DNS_KEY=State:/Network/Service/NoctisTun/DNS   # the broker's DNS override (ADR 0006)
DNS_TARGET=172.19.0.2
GID=380
O4=203.0.113.10        # the origin, v4 (VM loopback alias; reachable only through the proxy)
O6=2001:db8::10        # the origin, v6
LANIP=10.99.99.10      # an RFC1918 "LAN" host that only the proxy side knows
OPORT=8080
SSPORT=8388
BIN=/tmp/noctis-bench/bin
CORE_DIR="/Library/Application Support/noctis-dev"
CORE="$CORE_DIR/sing-box"
STATE_DIR="/Library/Application Support/Noctis"
BH=/tmp/noctis-bench-home            # the owner's HOME for noctis: keeps the real profile out of the run
SCRIPT_DIR=$(cd "$(dirname "$0")" && pwd)
REPO=$(cd "$SCRIPT_DIR/.." && pwd)   # host/
EVDIR=${EVDIR:-$REPO/docs/validation}
DATE=$(date +%Y-%m-%d)
MAINPID=$$
SCEN=""
SAFETY_OPT=""

while [ $# -gt 0 ]; do
	case "$1" in
	--scenario) SCEN=${2:-}; shift 2 ;;
	--safety) SAFETY_OPT=${2:-}; shift 2 ;;
	-h | --help) sed -n 2,14p "$0"; exit 0 ;;
	*) echo "validate-tun-darwin: unknown argument $1" >&2; exit 2 ;;
	esac
done
[ -n "$SCEN" ] || { echo "validate-tun-darwin: --scenario NAME is required" >&2; exit 2; }
if [ "$(id -u)" != 0 ]; then
	echo "validate-tun-darwin: needs root (sudo)" >&2
	exit 2
fi
# The owner is whoever ran sudo; there is no default, because the broker is told
# to obey that uid and a wrong guess would hand it to someone else.
OWNER=${SUDO_USER:-}
if [ -z "$OWNER" ] || [ "$OWNER" = root ]; then
	echo "validate-tun-darwin: SUDO_USER is unset or root; run it as: sudo -n host/scripts/validate-tun-darwin.sh ..." >&2
	exit 2
fi
OWNER_UID=$(id -u "$OWNER")
CMDLINE="sudo -n host/scripts/validate-tun-darwin.sh --scenario $SCEN${SAFETY_OPT:+ --safety $SAFETY_OPT}"

# ---- bench environment -------------------------------------------------------
# shellcheck disable=SC1091
. "$SCRIPT_DIR/bench/bench.env" || { echo "no bench.env: run host/scripts/bench/bench-hostonly.sh" >&2; exit 2; }
SSH="ssh -i $VM_KEY -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o LogLevel=ERROR -o ConnectTimeout=5 vagrant@$VM_IP"

# The safety net defaults to 120 s (design §6). Scenarios whose own waits are
# longer carry an override, stated in their record as a deviation; none exceeds
# the 9-minute cap on an invocation.
SAFETY_DEFAULT=120
case "$SCEN" in
baseline) SAFETY=200 ;;
precapture) SAFETY=200 ;;
kill-capture) SAFETY=330 ;;
kill-broker) SAFETY=330 ;;
owner-death) SAFETY=$SAFETY_DEFAULT ;;
recover) SAFETY=300 ;;
dns) SAFETY=240 ;;
dns-router) SAFETY=240 ;;
router-gw-dns | router-gw-dns-dhcp | router-gw-dns-bypass) SAFETY=240 ;;
ipv6) SAFETY=300 ;;
lan) SAFETY=300 ;;
browser) SAFETY=420 ;;
browser-late) SAFETY=420 ;;
legacy) SAFETY=$SAFETY_DEFAULT ;;
hung-broker) SAFETY=400 ;;
broker-slow-restart) SAFETY=300 ;;
*) SAFETY=$SAFETY_DEFAULT ;;
esac
[ -n "$SAFETY_OPT" ] && SAFETY=$SAFETY_OPT

W=/tmp/noctis-bench/run-$SCEN
rm -rf "$W"; mkdir -p "$W"; chown "$OWNER" "$W"
STATE=$W/saved; mkdir -p "$STATE"
EVFILE=$EVDIR/$DATE-darwin-arm64-$SCEN.md
CHK=$W/checks.md; : >"$CHK"
FAILN=0; PASSN=0
PHASEN=0; PHASELOG=$W/phases-0.log
FINISHED=0; DONE=0; KILLER=""; RESTORED_BY_NET=0
PCAPS=""

# ---- small helpers -----------------------------------------------------------
now() { perl -MTime::HiRes=time -e 'printf "%.3f\n", time'; }
tmo() { local s=$1; shift; perl -e 'alarm shift; exec @ARGV' "$s" "$@"; }
as_owner() { sudo -n -u "$OWNER" env HOME="$BH" SINGBOX_BIN="$BIN/sing-box-user" PATH=/usr/bin:/bin:/usr/sbin:/sbin "$@"; }
pass() { PASSN=$((PASSN + 1)); echo "- PASS: $*" >>"$CHK"; echo "  ok   $*"; }
fail() { FAILN=$((FAILN + 1)); echo "- FAIL: $*" >>"$CHK"; echo "  FAIL $*"; }
info() { echo "- $*" >>"$CHK"; echo "  info $*"; }
chk() { local d=$1; shift; if eval "$*"; then pass "$d"; else fail "$d"; fi; }
pf_enabled() { pfctl -s info 2>&1 | grep -q '^Status: Enabled'; }
pf_status() { pfctl -s info 2>&1 | awk '/^Status:/{print $2}'; }
anchor_rules() { pfctl -a "$ANCHOR" -s rules 2>/dev/null; }
anchor_empty() { ! anchor_rules | grep -q .; }
dns_same() { scutil --dns 2>&1 | cmp -s - "$STATE/dns-before"; }
dns_key_gone() { printf 'show %s\n' "$DNS_KEY" | scutil 2>&1 | grep -q 'No such key'; }
# The first resolver of the unscoped section, which is what a lookup tries first.
dns_first() { scutil --dns | awk '/for scoped queries/{exit} /^resolver #1/{f=1;next} /^resolver #2/{exit} f && /nameserver\[/{printf "%s ", $3}'; }
dns_overridden() { dns_first | grep -qx "$DNS_TARGET "; }
main_dump() { { pfctl -s rules; echo --; pfctl -s nat; echo --; pfctl -s dummynet; } 2>/dev/null; }
route_if() { route -n get "$@" 2>/dev/null | awk '/interface:/{print $2}'; }
# wait_for SECONDS COMMAND...: poll every 0.2 s.
wait_for() {
	local end t=$1; shift
	end=$(perl -MTime::HiRes=time -e "printf '%.3f', time+$t")
	while :; do
		if "$@" >/dev/null 2>&1; then return 0; fi
		perl -MTime::HiRes=time -e "exit(time > $end ? 0 : 1)" && return 1
		sleep 0.2
	done
}
curl_o() { as_owner curl -s -m "${CURL_T:-6}" "$@"; }
ssh_vm() { tmo 15 $SSH "$@" 2>/dev/null; }

# ---- the restore the safety net and the cleanup share --------------------------
kill_all() {
	pkill -9 -f "$BIN/noctis-broker" 2>/dev/null
	pkill -9 -f "^$CORE run" 2>/dev/null
	pkill -9 -f "$BIN/tundrive" 2>/dev/null
	pkill -9 -f "$BIN/noctis up" 2>/dev/null
	pkill -9 -f "$BIN/noctis-host" 2>/dev/null
	pkill -9 -f "nmdrive.py" 2>/dev/null
	pkill -9 -f "$BIN/sing-box-user" 2>/dev/null
	pkill -9 -f "$BIN/embed/" 2>/dev/null
	pkill -9 -f "curl .*$O4:$OPORT/stream" 2>/dev/null
	# Whatever still holds the gateway gid (a core re-parented by the kill).
	ps -axo pid=,gid= 2>/dev/null | awk -v g="$GID" '$2==g{print $1}' | while read -r p; do kill -9 "$p" 2>/dev/null; done
}
# restore_dns puts the DNS servers of the service the dns-router scenario changed
# back exactly as they were (saved in files, so the timer's forked copy sees them).
restore_dns() {
	[ -s "$STATE/dns-service" ] || return 0
	local svc; svc=$(cat "$STATE/dns-service")
	if [ -s "$STATE/dns-original" ]; then
		networksetup -setdnsservers "$svc" $(cat "$STATE/dns-original") >>"$STATE/restore.log" 2>&1
	else
		networksetup -setdnsservers "$svc" Empty >>"$STATE/restore.log" 2>&1
	fi
	rm -f "$STATE/dns-service"
}
restore() {
	kill_all
	# The broker's own entry in the dynamic store goes first, then the anchor: with
	# the filter lifted and the key in place, lookups would leave in clear text.
	# (The key is the broker's alone; removing a missing one is a no-op.)
	printf 'remove %s\n' "$DNS_KEY" | scutil >>"$STATE/restore.log" 2>&1
	pfctl -a "$ANCHOR" -F all >/dev/null 2>&1
	route -n delete -host $O4 >/dev/null 2>&1
	route -n delete -host $LANIP >/dev/null 2>&1
	route -n delete -inet6 -host $O6 >/dev/null 2>&1
	restore_dns
	# Decided with grep on a file, never `[ "$(...)" = ... ]`: bytes of a failed
	# builtin write stay in bash 3.2's stdout buffer and the next command
	# substitution flushes them into its result. pf was Disabled before (the
	# script refuses otherwise), so -d is unconditional.
	if grep -qx Disabled "$STATE/was" 2>/dev/null; then
		pfctl -d >>"$STATE/restore.log" 2>&1
	fi
}
stop_pcap() {
	pkill -INT -f "tcpdump .* -w $W/pcap-" 2>/dev/null
	sleep 1
	pkill -9 -f "tcpdump .* -w $W/pcap-" 2>/dev/null
}

cleanup() {
	local rc=$?
	# A builtin write that fails with EPIPE leaves its bytes in bash's stdout
	# buffer; a successful write discards them, so nothing stale reaches a later
	# command substitution.
	echo -n >/dev/null
	[ "$DONE" = 1 ] && return
	DONE=1
	stop_pcap
	local dirty=0
	pf_enabled && dirty=1
	anchor_empty || dirty=1
	restore
	# The safety net goes only after the restore, so a restore that dies half way
	# still has the timer behind it.
	# The timer first, then its sleep: the other way round lets the subshell run on
	# into restore and a TERM of this script while it exits cleanly.
	[ -n "$KILLER" ] && { kill "$KILLER" 2>/dev/null; pkill -P "$KILLER" 2>/dev/null; }
	if [ "$dirty" = 1 ]; then
		RESTORED_BY_NET=1
		echo "cleanup: the machine was not clean at exit; the safety restore ran"
	fi
	echo "pf after: $(pf_status)"
	if main_dump | cmp -s - "$STATE/main-before" 2>/dev/null; then echo "main ruleset identical to before: yes"; else echo "main ruleset identical to before: NO"; fi
	if [ "$FINISHED" = 0 ]; then
		FAILN=$((FAILN + 1)); echo "- FAIL: the run did not finish (exit $rc: safety net or signal); the machine was restored" >>"$CHK"
		write_evidence 1
		echo "SCENARIO $SCEN FAIL $EVFILE"
	fi
	rm -rf "$STATE"
}
trap 'cleanup' EXIT
trap 'cleanup; exit 130' INT
trap 'cleanup; exit 143' TERM

# ---- preflight: refuse unless this is the machine state the restore assumes ---
pf_status >"$STATE/was"
main_dump >"$STATE/main-before"
# The system's DNS as it stands, for the diff every scenario ends with: mode 3
# points it at the capture while it holds the machine (ADR 0006) and must put it
# back exactly.
scutil --dns >"$STATE/dns-before" 2>&1
cat >"$STATE/stock" <<'STOCK'
scrub-anchor "com.apple/*" all fragment reassemble
anchor "com.apple/*" all
--
nat-anchor "com.apple/*" all
rdr-anchor "com.apple/*" all
--
dummynet-anchor "com.apple/*" all
STOCK
if ! cmp -s "$STATE/main-before" "$STATE/stock"; then
	echo "validate-tun-darwin: the main ruleset is not the stock /etc/pf.conf one; refusing" >&2
	FINISHED=1; trap - EXIT; exit 2
fi
if ! grep -qx Disabled "$STATE/was"; then
	echo "validate-tun-darwin: pf is $(cat "$STATE/was") at start; refusing, the restore disables pf" >&2
	FINISHED=1; trap - EXIT; exit 2
fi
if ! anchor_empty; then
	echo "validate-tun-darwin: anchor $ANCHOR is not empty at start; refusing" >&2
	FINISHED=1; trap - EXIT; exit 2
fi
if pgrep -f "$BIN/noctis-broker" >/dev/null 2>&1 || pgrep -f "^$CORE run" >/dev/null 2>&1; then
	echo "validate-tun-darwin: a bench broker or capture core is already running; refusing" >&2
	FINISHED=1; trap - EXIT; exit 2
fi

# Safety net, started before anything is changed. It also ends this script.
(
	sleep "$SAFETY"
	echo "SAFETY NET fired after ${SAFETY}s" >>"$W/safety.log"
	restore
	kill -TERM "$MAINPID" 2>/dev/null
) >/dev/null 2>&1 </dev/null &
KILLER=$!

# The state directory and the capture core's directory chain, as VerifyCore and
# the broker's own check want them. Created only if missing.
[ -d "$STATE_DIR" ] || { mkdir -p "$STATE_DIR" && chown root:wheel "$STATE_DIR" && chmod 755 "$STATE_DIR"; }
DIGEST=$(shasum -a 256 "$CORE" | awk '{print $1}')
[ -f "$CORE" ] || { echo "capture core missing at $CORE" >&2; exit 2; }
rm -f "$STATE_DIR/tun.json"

# ---- pcap ------------------------------------------------------------------
start_pcap() {
	local i
	PCAPS=""
	for i in $(ifconfig -l); do
		case "$i" in en* | bridge* | vmnet* | vmenet*) ;; *) continue ;; esac
		tcpdump -i "$i" -n -U -s 0 -w "$W/pcap-$i.pcap" >/dev/null 2>&1 &
		PCAPS="$PCAPS $i"
	done
	sleep 1
}
# pk FILTER [AFTER_TS [BEFORE_TS]]: matching packets with AFTER_TS < timestamp <
# BEFORE_TS, one per line, prefixed by the interface.
pk() {
	local f i
	for f in "$W"/pcap-*.pcap; do
		[ -e "$f" ] || continue
		i=${f##*pcap-}; i=${i%.pcap}
		tcpdump -nr "$f" -tt "$1" 2>/dev/null | awk -v t="${2:-0}" -v e="${3:-9999999999}" -v i="$i" '$1+0>t && $1+0<e{print i": "$0}'
	done
}
pkn() { pk "$@" | grep -c .; }
ORIGIN_FILTER="dst host $O4 or dst host $O6 or dst host $LANIP"

# ---- the broker, the session ------------------------------------------------
phase_poller() {
	# One file per session: a later bring_up must not overwrite the journal
	# timestamps of an earlier one (review I2).
	PHASEN=$((PHASEN + 1)); PHASELOG=$W/phases-$PHASEN.log
	perl -MTime::HiRes=time,sleep -e '
		$|=1; $f=shift; $l="";
		while(1){ if(open F,"<",$f){ local $/; $d=<F>; close F; ($p)=$d=~/"Phase"\s*:\s*"([^"]*)"/; $p//="?" } else { $p="none" }
			if($p ne $l){ printf "%.3f %s\n",time,$p; $l=$p } sleep 0.005 }' "$STATE_DIR/tun.json" >"$PHASELOG" 2>/dev/null &
	PHASEPID=$!
}
start_broker() {
	# $1: log suffix
	"$BIN/noctis-broker" --owner "$OWNER_UID" --gateway-gid "$GID" --capture-core "$CORE" --capture-digest "$DIGEST" >>"$W/broker${1:-}.log" 2>&1 &
	BROKER=$!
	wait_for 10 grep -q "listening on" "$W/broker${1:-}.log"
}
broker_pid() { pgrep -f "$BIN/noctis-broker" | head -1; }
capture_pid() { pgrep -f "^$CORE run" | head -1; }
owner_pid() { pgrep -u "$OWNER_UID" -f "$BIN/(noctis up|tundrive)" | head -1; }
# up_session LOGFILE [tundrive|up]: the owner's session in the background.
up_session() {
	local log=$1 how=${2:-up}
	: >"$log"
	if [ "$how" = tundrive ]; then
		as_owner "$BIN/tundrive" "${SERVER:-bench}" >"$log" 2>&1 &
	else
		as_owner "$BIN/noctis" up --system 3 --mode global "${SERVER:-bench}" >"$log" 2>&1 &
	fi
	SESSWRAP=$!
}
session_ready() { grep -q -e 'session ' -e '^READY' "$1"; }
phase_has() { grep -q " $1\$" "$PHASELOG"; }
phase_ts() { awk -v p="$1" '$2==p{print $1; exit}' "$PHASELOG"; }
# stop_session: the owner's own stop (SIGINT), then wait for it and the filter.
stop_session() {
	local pid; pid=$(owner_pid)
	[ -n "$pid" ] && kill -INT "$pid" 2>/dev/null
	wait_for 25 clean_net
}
clean_net() {
	! pf_enabled && anchor_empty && [ "$(route_if 8.8.8.8)" != "" ] && ! route_if 8.8.8.8 | grep -q '^utun' && ! pgrep -f "^$CORE run" >/dev/null
}
curl_origin() { CURL_T=${CURL_T:-6} curl_o "http://$O4:$OPORT/${1:-}"; }
origin_ok() { curl_origin "" | grep -q noctis-origin-ok; }

# Bring mode 3 up the normal way and return when the session says ready (or not).
bring_up() {
	# $1 how (up|tundrive); the broker is started fresh
	rm -f "$STATE_DIR/tun.json"
	# What the system's first resolver is before the session changes it, for the
	# label of the check that it was pointed at the capture.
	dns_first >"$STATE/dns-first-before"
	phase_poller
	start_broker
	up_session "$W/up.log" "${1:-up}"
	wait_for 45 session_ready "$W/up.log"
}
tear_down_all() {
	stop_session >/dev/null 2>&1
	[ -n "${PHASEPID:-}" ] && kill "$PHASEPID" 2>/dev/null
	pkill -INT -f "$BIN/noctis-broker" 2>/dev/null
	sleep 1
	kill_all
}

# ---- evidence ------------------------------------------------------------------
redact() {
	sed -E -e 's/bench-synthetic-pw/<password>/g' -e 's/[A-Za-z0-9]{32}/<secret32>/g' \
		-e 's/(Token[ :=]+)[0-9]+/\1<token>/g' -e 's/"(Pass|User|Password|Username)": *"[^"]*"/"\1":"<redacted>"/g'
}
FAULT=""; BASELINE=""
write_evidence() {
	local rc=$1 res
	[ "$rc" = 0 ] && res=PASS || res=FAIL
	mkdir -p "$EVDIR"
	{
		echo "# $SCEN: mode 3 on darwin/arm64 against gate G14"
		echo
		echo "Result: **$res**. Scenario \`$SCEN\`, one of the design §6 scenarios; checks below are the evidence."
		echo
		echo "| Field | Value |"
		echo "|---|---|"
		echo "| Date | $DATE |"
		echo "| Commit | \`$(git -C "$REPO" rev-parse --short HEAD)\` (branch cli); script \`host/scripts/validate-tun-darwin.sh\` sha256 \`$(shasum -a 256 "$0" | awk '{print $1}')\`, scenarios file \`host/scripts/validate-tun-darwin-scenarios.sh\` sha256 \`$(shasum -a 256 "$SCRIPT_DIR/validate-tun-darwin-scenarios.sh" | awk '{print $1}')\`$(git -C "$REPO" status --porcelain --untracked-files=no -- . 2>/dev/null | grep -q . && echo ', tracked files had uncommitted changes when it ran') |"
		echo "| Manifest digest | capture core sing-box 1.13.13, sha256 \`$DIGEST\`, installed at \`$CORE\` (root:wheel 755) and passed as \`--capture-digest\` |"
		echo "| Binaries | noctis \`$(shasum -a 256 "$BIN/noctis" | cut -c1-16)\`, noctis-broker \`$(shasum -a 256 "$BIN/noctis-broker" | cut -c1-16)\` (first 16 hex of sha256, built from the commit above) |"
		echo "| OS / arch | macOS $(sw_vers -productVersion) build $(sw_vers -buildVersion), $(uname -s)/$(uname -m) |"
		echo "| Bench | Vagrant bento/ubuntu-22.04 arm64 under VMware Fusion; sing-box 1.13.13 shadowsocks on :$SSPORT, HTTP origin on :$OPORT at synthetic $O4 / $O6 / $LANIP, DNS responder at 1.1.1.1 (all VM loopback aliases) |"
		echo "| Command | \`$CMDLINE\` |"
		echo "| Exit code | $rc (the scenario's own; the script exits with it) |"
		echo "| Safety net | ${SAFETY} s$([ "$SAFETY" != "$SAFETY_DEFAULT" ] && echo " (deviation from the ${SAFETY_DEFAULT} s default of design §6: this scenario's own waits are longer, and it stays under the 9-minute cap on an invocation)") |"
		echo "| pf after | $(pf_status), anchor $(anchor_empty && echo empty || echo NOT empty)$([ "$RESTORED_BY_NET" = 1 ] && echo ', restored by the safety net, not by the product') |"
		echo
		echo "## Baseline"; echo; echo "${BASELINE:-see the checks}"; echo
		echo "## Fault"; echo; echo "${FAULT:-none for this scenario}"; echo
		echo "## Actual"; echo; cat "$CHK"; echo
		for f in "$W"/extra-*.txt; do
			[ -e "$f" ] || continue
			echo "## $(basename "$f" .txt | sed 's/^extra-//')"; echo; echo '```'; redact <"$f" | head -80; echo '```'; echo
		done
		echo "## Pcap summary"; echo
		echo "Captured on:${PCAPS:- (none)} (every en*, bridge* and vmnet* interface present; pf-blocked packets never reach these taps). Leak filter: \`$ORIGIN_FILTER\`."
		echo
		echo '```'
		for f in "$W"/pcap-*.pcap; do
			[ -e "$f" ] || continue
			i=${f##*pcap-}; i=${i%.pcap}
			printf '%-10s total=%s origin-filter=%s ss(%s:%s)=%s dns(port 53)=%s\n' "$i" \
				"$(tcpdump -nr "$f" 2>/dev/null | grep -c .)" \
				"$(tcpdump -nr "$f" "$ORIGIN_FILTER" 2>/dev/null | grep -c .)" \
				"$VM_IP" "$SSPORT" "$(tcpdump -nr "$f" "host $VM_IP and tcp port $SSPORT" 2>/dev/null | grep -c .)" \
				"$(tcpdump -nr "$f" 'port 53' 2>/dev/null | grep -c .)"
		done
		echo '```'
		echo
		for f in broker.log up.log up-session1.log phases-*.log; do
			[ -s "$W/$f" ] || continue
			echo "## Log: $f (redacted)"; echo; echo '```'; redact <"$W/$f" | head -120; echo '```'; echo
		done
	} >"$EVFILE"
	chown "$OWNER" "$EVFILE" 2>/dev/null
}

finish() {
	local rc=0
	chk "the main ruleset is identical to the one before the run" 'main_dump | cmp -s - "$STATE/main-before"'
	# configd publishes a moment after the store changes: wait for it.
	chk "the DNS configuration (scutil --dns) is identical to the one before the run" 'wait_for 20 dns_same'
	chk "the broker's DNS entry is gone from the dynamic store" 'dns_key_gone'
	[ "$FAILN" = 0 ] || rc=1
	FINISHED=1
	stop_pcap
	write_evidence "$rc"
	if [ "$rc" = 0 ]; then echo "SCENARIO $SCEN PASS $EVFILE"; else echo "SCENARIO $SCEN FAIL $EVFILE"; fi
	exit "$rc"
}
skip() {
	FINISHED=1
	{ echo "# $SCEN: SKIP"; echo; echo "$1"; } >"$EVFILE"
	echo "SCENARIO $SCEN SKIP $EVFILE ($1)"
	exit 0
}

# ---- bench sanity (used by every scenario) -------------------------------------
bench_ok() {
	curl -s -m 5 "http://$VM_IP:$OPORT/" | grep -q noctis-origin-ok
}
protected_active() { pf_enabled && anchor_rules | grep -q 'block'; }
net_restored_checks() {
	chk "pf is Disabled again" '! pf_enabled'
	chk "anchor $ANCHOR is empty" 'anchor_empty'
	chk "no capture core is left" '! pgrep -f "^$CORE run" >/dev/null'
	chk "traffic no longer routes through a utun (8.8.8.8 via $(route_if 8.8.8.8))" '! route_if 8.8.8.8 | grep -q "^utun"'
}

# The owner's noctis profile for the run: one server, the bench VM's shadowsocks.
# Re-added every time so a changed VM address cannot go stale.
setup_profile() {
	local u
	mkdir -p "$BH"; chown "$OWNER" "$BH"
	u=$(/usr/bin/printf 'aes-128-gcm:bench-synthetic-pw' | base64)
	as_owner "$BIN/noctis" rm bench >/dev/null 2>&1
	as_owner "$BIN/noctis" add "ss://$u@$VM_IP:$SSPORT#bench" >/dev/null 2>&1
	as_owner "$BIN/noctis" config set tun.lanPolicy "${LAN_POLICY:-respect-rules}" >/dev/null 2>&1
	as_owner "$BIN/noctis" config set tun.ipv6Policy "${IPV6_POLICY:-proxy}" >/dev/null 2>&1
}

echo "== $SCEN (safety ${SAFETY}s) =="
setup_profile
chk "bench VM serves its origin directly at $VM_IP:$OPORT" bench_ok
[ "$FAILN" = 0 ] || { BASELINE="bench not reachable"; finish; }
. "$SCRIPT_DIR/validate-tun-darwin-scenarios.sh"
FN="scenario_$(echo "$SCEN" | tr - _)"
if [ "$(type -t "$FN")" != function ]; then
	echo "validate-tun-darwin: unknown scenario $SCEN" >&2; FINISHED=1; exit 2
fi
"$FN"
finish
