#!/bin/bash
# Manual mode-3 checks on the owner's own Mac and network (plan Task 13 Step 4):
# sleep/wake, a Wi-Fi bounce, a switch to another network, and coexistence with
# the Happ VPN. Unlike validate-tun-darwin.sh this runs on the real network,
# through the owner's selected server, and asks the owner to act only where a
# script cannot (joining another Wi-Fi network; Happ when scutil cannot drive it).
#
#   host/scripts/manual-tun-darwin.sh                       # build, then sudo, then every check
#   host/scripts/manual-tun-darwin.sh --only sleep-short,happ-after
#   host/scripts/manual-tun-darwin.sh --restore             # put the machine back after a crash
#
# Checks: sleep-short sleep-long wifi-bounce wifi-switch happ-before happ-after
#
# Run without sudo: it builds noctis and noctis-broker as the owner, then
# re-runs itself under sudo (one password prompt). Evidence goes to
# /tmp/noctis-manual/run-<time>/; the pcaps hold real traffic and are never
# committed. summary.md there is what the validation records are written from.
set -u

ANCHOR=com.apple/noctis
DNS_KEY=State:/Network/Service/NoctisTun/DNS   # the broker's DNS override (ADR 0006)
DNS_TARGET=172.19.0.2
GID=380
CORE="/Library/Application Support/noctis-dev/sing-box"
STATE_DIR="/Library/Application Support/Noctis"
ROOT=/tmp/noctis-manual
BIN=$ROOT/bin
SAVED=$ROOT/saved                     # what the restore needs, kept across a crash
TRACE_IP=https://1.1.1.1/cdn-cgi/trace           # exit IP without a DNS lookup
TRACE_NAME=https://www.cloudflare.com/cdn-cgi/trace  # the same through DNS
SAFETY=${SAFETY:-3600}                # the whole run's cap, seconds
OBSERVE=${OBSERVE:-75}                # seconds watched after each event
ALL="sleep-short sleep-long wifi-bounce wifi-switch happ-before happ-after"
SCRIPT_DIR=$(cd "$(dirname "$0")" && pwd)
SCRIPT="$SCRIPT_DIR/$(basename "$0")"
REPO=$(cd "$SCRIPT_DIR/.." && pwd)    # host/

ONLY=""; RESTORE_ONLY=0; STAGE=build
while [ $# -gt 0 ]; do
	case "$1" in
	--only) ONLY=$(echo "${2:-}" | tr ',' ' '); shift 2 ;;
	--restore) RESTORE_ONLY=1; shift ;;
	--stage-run) STAGE=run; shift ;;
	-h | --help) sed -n 2,19p "$0"; exit 0 ;;
	*) echo "manual-tun-darwin: unknown argument $1" >&2; exit 2 ;;
	esac
done
TESTS=${ONLY:-$ALL}
for t in $TESTS; do
	case " $ALL " in *" $t "*) ;; *) echo "manual-tun-darwin: unknown check $t (known: $ALL)" >&2; exit 2 ;; esac
done

say() { printf '\n\033[1m%s\033[0m\n' "$*"; }
note() { printf '  %s\n' "$*"; }

# ---- stage 1: build as the owner, then re-run under sudo ------------------------
if [ "$STAGE" = build ] && [ "$RESTORE_ONLY" = 0 ]; then
	if [ "$(id -u)" = 0 ]; then
		echo "manual-tun-darwin: run it without sudo; it builds as you and asks for sudo itself" >&2
		exit 2
	fi
	say "Сборка noctis и noctis-broker из $(git -C "$REPO" rev-parse --short HEAD)"
	mkdir -p "$BIN" || exit 1
	(cd "$REPO" && go build -o "$BIN/noctis" ./cmd/noctis && go build -o "$BIN/noctis-broker" ./cmd/noctis-broker) || exit 1
	rm -rf "$BIN/embed"; cp -R "$REPO/embed" "$BIN/embed" && cp "$REPO/embed/sing-box" "$BIN/sing-box-user" || exit 1
	say "Нужен пароль sudo (broker, pf и DNS требуют root)"
	exec sudo "$SCRIPT" --stage-run ${ONLY:+--only "$(echo "$ONLY" | tr ' ' ',')"}
fi
if [ "$(id -u)" != 0 ]; then
	echo "manual-tun-darwin: --restore needs root: sudo $0 --restore" >&2
	exit 2
fi

# ---- helpers -----------------------------------------------------------------------
now() { date +%s; }
nowf() { perl -MTime::HiRes=time -e 'printf "%.3f\n", time'; }
pf_status() { pfctl -s info 2>&1 | awk '/^Status:/{print $2}'; }
anchor_n() { pfctl -a "$ANCHOR" -s rules 2>/dev/null | grep -c .; }
dns_key_gone() { printf 'show %s\n' "$DNS_KEY" | scutil 2>&1 | grep -q 'No such key'; }
dns_first() { scutil --dns | awk '/for scoped queries/{exit} /^resolver #1/{f=1;next} /^resolver #2/{exit} f && /nameserver\[/{printf "%s,", $3}'; }
route_if() { route -n get "$1" 2>/dev/null | awk '/interface:/{print $2}'; }
phase() { [ -f "$STATE_DIR/tun.json" ] && grep -o '"Phase" *: *"[^"]*"' "$STATE_DIR/tun.json" | sed 's/.*"\([^"]*\)"$/\1/' || echo none; }
main_dump() { { pfctl -s rules; echo --; pfctl -s nat; echo --; pfctl -s dummynet; } 2>/dev/null; }
wait_for() {
	local end=$(($(now) + $1)); shift
	while :; do
		"$@" >/dev/null 2>&1 && return 0
		[ "$(now)" -ge "$end" ] && return 1
		sleep 1
	done
}
ask() { # ask PROMPT: waits for Enter, returns the line typed
	local a; printf '\n\033[1;33m>>> %s\033[0m\n' "$1" >/dev/tty; read -r a </dev/tty; echo "$a"
}
happ_name() { scutil --nc list 2>/dev/null | awk -F'"' 'tolower($0) ~ /happ/ {print $2; exit}'; }
happ_state() { scutil --nc status "$HAPP" 2>/dev/null | head -1; }
wifi_dev() { networksetup -listallhardwareports | awk '/Hardware Port: Wi-Fi/{getline; print $2; exit}'; }

# ---- the restore ---------------------------------------------------------------------
kill_all() {
	pkill -INT -f "$BIN/noctis up" 2>/dev/null; sleep 2
	pkill -9 -f "$BIN/noctis up" 2>/dev/null
	pkill -INT -f "$BIN/noctis-broker" 2>/dev/null; sleep 1
	pkill -9 -f "$BIN/noctis-broker" 2>/dev/null
	pkill -9 -f "^$CORE run" 2>/dev/null
	pkill -9 -f "$BIN/sing-box-user" 2>/dev/null
	pkill -9 -f "$BIN/embed/" 2>/dev/null
	ps -axo pid=,gid= 2>/dev/null | awk -v g="$GID" '$2==g{print $1}' | while read -r p; do kill -9 "$p" 2>/dev/null; done
}
restore() {
	kill_all
	# The broker's DNS entry first, then the anchor: with the filter lifted and the
	# key still in place, lookups would go to a dead capture in clear text.
	printf 'remove %s\n' "$DNS_KEY" | scutil >/dev/null 2>&1
	pfctl -a "$ANCHOR" -F all >/dev/null 2>&1
	grep -qx Disabled "$SAVED/pf-was" 2>/dev/null && pfctl -d >/dev/null 2>&1
	grep -qx 1 "$SAVED/sleep-disabled" 2>/dev/null && pmset -a disablesleep 1 >/dev/null 2>&1
	[ -s "$SAVED/wifi" ] && networksetup -setairportpower "$(cat "$SAVED/wifi")" on >/dev/null 2>&1
	dscacheutil -flushcache; killall -HUP mDNSResponder 2>/dev/null
}
if [ "$RESTORE_ONLY" = 1 ]; then
	restore
	# With no broker left, a journal short of done is a record nobody will finish
	# (an earlier run's). It is moved aside, not deleted, so it can still be read.
	case "$(phase)" in
	none | done) ;;
	*)
		J="$STATE_DIR/tun.json.stale-$(date +%Y%m%d-%H%M%S)"
		mv "$STATE_DIR/tun.json" "$J" && echo "moved a stale journal (phase $(grep -o '"Phase" *: *"[^"]*"' "$J" | sed 's/.*"\([^"]*\)"$/\1/')) to $J"
		;;
	esac
	echo "restored: pf $(pf_status), anchor rules $(anchor_n), DNS key $(dns_key_gone && echo gone || echo PRESENT)"
	exit 0
fi

OWNER=${SUDO_USER:-}
if [ -z "$OWNER" ] || [ "$OWNER" = root ]; then echo "manual-tun-darwin: run it as yourself, not as root" >&2; exit 2; fi
OWNER_UID=$(id -u "$OWNER")
OWNER_HOME=$(dscl . -read "/Users/$OWNER" NFSHomeDirectory | awk '{print $2}')
as_owner() { sudo -n -u "$OWNER" env HOME="$OWNER_HOME" SINGBOX_BIN="$BIN/sing-box-user" PATH=/usr/bin:/bin:/usr/sbin:/sbin "$@"; }
probe() { as_owner curl -s -m 10 "$1" 2>/dev/null | awk -F= '/^ip=/{print $2}'; }

RUN=$ROOT/run-$(date +%Y%m%d-%H%M%S)
mkdir -p "$RUN" "$SAVED"; chown "$OWNER" "$RUN"
SUMMARY=$RUN/summary.md
MARKS=$RUN/marks.log; : >"$MARKS"
mark() { echo "$(nowf) $1 $2" >>"$MARKS"; }
mts() { awk -v t="$1" -v l="$2" '$2==t && $3==l{v=$1} END{print v}' "$MARKS"; }

# ---- preflight ---------------------------------------------------------------------
say "Подготовка"
[ -x "$BIN/noctis" ] && [ -x "$BIN/noctis-broker" ] || { echo "no binaries in $BIN: run the script without sudo" >&2; exit 2; }
[ -f "$CORE" ] || { echo "capture core missing at $CORE (host/scripts/bench/README.md, 'Host side')" >&2; exit 2; }
# This script runs its own broker on the service's socket; an installed service
# would collide with it and be restarted by launchd under it.
[ -f /Library/LaunchDaemons/info.c0nn3ct.noctis.broker.plist ] && { echo "the privileged component is installed as a service; remove it first: noctis service uninstall" >&2; exit 2; }
DIGEST=$(shasum -a 256 "$CORE" | awk '{print $1}')
if pgrep -f "noctis-broker" >/dev/null || pgrep -f "^$CORE run" >/dev/null; then
	echo "a broker or capture core is already running; stop it or run --restore" >&2; exit 2
fi
case "$(phase)" in none | done) ;; *) echo "the journal $STATE_DIR/tun.json is at phase $(phase) with no broker running; run: sudo $SCRIPT --restore" >&2; exit 2 ;; esac

HAPP=$(happ_name)
HAPP_WAS=""
if [ -n "$HAPP" ]; then
	HAPP_WAS=$(happ_state)
	if [ "$HAPP_WAS" = Connected ]; then
		note "Happ («${HAPP}») включён: выключаю на время проверок, в конце включу обратно"
		scutil --nc stop "$HAPP"
		wait_for 20 sh -c "scutil --nc status '$HAPP' | head -1 | grep -qx Disconnected" || {
			ask "Не получилось выключить Happ скриптом. Выключи его сам и нажми Enter" >/dev/null; }
	fi
fi

pf_status >"$SAVED/pf-was"
grep -qx Disabled "$SAVED/pf-was" || { echo "pf is $(cat "$SAVED/pf-was"); the restore disables pf, so the run needs it Disabled" >&2; exit 2; }
[ "$(anchor_n)" = 0 ] || { echo "anchor $ANCHOR is not empty; run --restore" >&2; exit 2; }
pmset -g | awk '/SleepDisabled/{print $2}' >"$SAVED/sleep-disabled"
WIFI=$(wifi_dev)
main_dump >"$RUN/pf-main-before"

ISP_IP=$(probe "$TRACE_IP")
[ -n "$ISP_IP" ] || { echo "no direct connectivity (the Cloudflare trace did not answer); fix the network first" >&2; exit 2; }
SEL=$(as_owner "$BIN/noctis" --json ls | /usr/bin/python3 -I -c 'import json,sys; print(next((s["host"] for s in json.load(sys.stdin) if s.get("selected")), ""))')
[ -n "$SEL" ] || { echo "no server is selected: noctis use <server>" >&2; exit 2; }
UPSTREAM=$(dscacheutil -q host -a name "$SEL" | awk '/ip_address:|ipv6_address:/{print $2}' | tr '\n' ' ')
case "$SEL" in *[!0-9.]*) ;; *) UPSTREAM=$SEL ;; esac
note "сервер: $SEL ($UPSTREAM), прямой IP провайдера записан"
HAPP_IP=""

# ---- safety net, trap ---------------------------------------------------------------
cleanup() {
	echo -n >/dev/null
	[ -n "${OBSPID:-}" ] && kill "$OBSPID" 2>/dev/null
	[ -n "${PHPID:-}" ] && kill "$PHPID" 2>/dev/null
	pkill -INT -f "tcpdump .*-w $RUN/" 2>/dev/null
	pkill -f "caffeinate -u -t" 2>/dev/null
	restore
	if [ "$HAPP_WAS" = Connected ] && [ "$(happ_state)" != Connected ]; then scutil --nc start "$HAPP" >/dev/null 2>&1; fi
	[ -n "${KILLER:-}" ] && { kill "$KILLER" 2>/dev/null; pkill -P "$KILLER" 2>/dev/null; }
	chown -R "$OWNER" "$RUN" 2>/dev/null
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
(
	sleep "$SAFETY"
	echo "SAFETY NET fired after ${SAFETY}s" >>"$RUN/safety.log"
	restore
	kill -TERM $$ 2>/dev/null
) >/dev/null 2>&1 </dev/null &
KILLER=$!

# ---- observer and pcap ----------------------------------------------------------------
(
	# A line carries the time its probes STARTED: a probe begun before the
	# capture and answered after it must not count against the session. The two
	# probes run side by side; through a chained server one takes 2-8 s.
	while :; do
		t=$(nowf)
		probe "$TRACE_IP" >"$RUN/.pi" & probe "$TRACE_NAME" >"$RUN/.pn" & wait
		ip=$(cat "$RUN/.pi"); nm=$(cat "$RUN/.pn")
		echo "$t ph=$(phase) ip=${ip:--} name=${nm:--} dns=$(dns_first) anchor=$(anchor_n) via=$(route_if 8.8.8.8)"
		sleep 1
	done
) >>"$RUN/observe.log" 2>/dev/null &
OBSPID=$!
# The journal's phase to the millisecond: the pcap is judged from the moment the
# filter went up to the moment it came down, not from the coarser marks.
perl -MTime::HiRes=time,sleep -e '
	$|=1; $f=shift; $l="";
	while(1){ if(open F,"<",$f){ local $/; $d=<F>; close F; ($p)=$d=~/"Phase"\s*:\s*"([^"]*)"/; $p//="?" } else { $p="none" }
		if($p ne $l){ printf "%.3f %s\n",time,$p; $l=$p } sleep 0.005 }' "$STATE_DIR/tun.json" >"$RUN/phases.log" 2>/dev/null &
PHPID=$!
for i in $(ifconfig -l); do
	case "$i" in en* | bridge*) ;; *) continue ;; esac
	tcpdump -i "$i" -Q out -n -U -s 200 -w "$RUN/pcap-$i.pcap" >/dev/null 2>&1 &
done

# ---- the broker and the session ---------------------------------------------------------
ensure_broker() {
	pgrep -f "$BIN/noctis-broker" >/dev/null && return 0
	"$BIN/noctis-broker" --owner "$OWNER_UID" --gateway-gid "$GID" --capture-core "$CORE" --capture-digest "$DIGEST" >>"$RUN/broker.log" 2>&1 &
	wait_for 10 grep -q "listening on" "$RUN/broker.log"
}
owner_pid() { pgrep -u "$OWNER_UID" -f "$BIN/noctis up" | head -1; }
up_session() { # global routing, so every probe must leave through the tunnel
	as_owner "$BIN/noctis" up --system 3 --mode global >"$1" 2>&1 &
	wait_for 60 grep -q '· session ' "$1"
}
stop_session() {
	local p; p=$(owner_pid)
	[ -n "$p" ] && kill -INT "$p" 2>/dev/null
	wait_for 30 sh -c "! pgrep -u $OWNER_UID -f '$BIN/noctis up'"
}
net_clean() { [ "$(anchor_n)" = 0 ] && dns_key_gone && ! dns_first | grep -q "$DNS_TARGET"; }

# ---- events -------------------------------------------------------------------------------
sleep_for() { # sleep_for SECONDS: put the Mac to sleep and wake it by a scheduled wake
	local s=$1 a b slept=0 end
	[ "$(cat "$SAVED/sleep-disabled")" = 1 ] && pmset -a disablesleep 0
	pmset relative wake "$s" >/dev/null 2>&1
	note "Mac засыпает на ${s} с и должен проснуться сам. Если через $((s + 60)) с экран всё ещё тёмный, нажми любую клавишу."
	sleep 2; pmset sleepnow >/dev/null
	end=$(($(now) + 45))
	while [ "$(now)" -lt "$end" ]; do
		a=$(now); sleep 1; b=$(now)
		[ $((b - a)) -gt 10 ] && { slept=1; break; }
	done
	if [ "$slept" = 0 ]; then
		ask "Mac не уснул сам. Закрой крышку, подожди минуту, открой и нажми Enter" >/dev/null
	fi
	caffeinate -u -t 120 >/dev/null 2>&1 &
	[ "$(cat "$SAVED/sleep-disabled")" = 1 ] && pmset -a disablesleep 1
	note "проснулся"
}
ev_sleep_short() { sleep_for 60; }
ev_sleep_long() { sleep_for 300; }
ev_wifi_bounce() {
	note "Wi-Fi выключается на 10 с и включается обратно"
	echo "$WIFI" >"$SAVED/wifi"
	networksetup -setairportpower "$WIFI" off; sleep 10
	networksetup -setairportpower "$WIFI" on
	wait_for 45 sh -c "ipconfig getifaddr $WIFI | grep -q ." || note "Wi-Fi не получил адрес за 45 с"
	: >"$SAVED/wifi"
}
ev_wifi_switch() {
	local a
	a=$(ask "Переключи Wi-Fi на ДРУГУЮ сеть (например, хотспот iPhone) в меню Wi-Fi. Когда подключится, нажми Enter. Если второй сети нет, введи s и Enter")
	[ "$a" = s ] && { SKIPPED=1; return; }
	wait_for 30 sh -c "ipconfig getifaddr $WIFI | grep -q ."
}
ev_happ_on() {
	note "включаю Happ"
	scutil --nc start "$HAPP" >/dev/null 2>&1
	wait_for 30 sh -c "scutil --nc status '$HAPP' | head -1 | grep -qx Connected" ||
		ask "Не получилось включить Happ скриптом. Включи его сам и нажми Enter" >/dev/null
}
ev_happ_off() {
	note "выключаю Happ"
	scutil --nc stop "$HAPP" >/dev/null 2>&1
	wait_for 30 sh -c "scutil --nc status '$HAPP' | head -1 | grep -qx Disconnected" ||
		ask "Не получилось выключить Happ скриптом. Выключи его сам и нажми Enter" >/dev/null
}
ev_happ_after() { ev_happ_on; sleep 30; mark happ-after happ-on; ev_happ_off; }

# ---- analysis -----------------------------------------------------------------------------
analyze() { # analyze TEST: prints a verdict line and details into the test's dir
	local t=$1 d=$RUN/$1 r e s
	r=$(mts "$t" ready); e=$(mts "$t" event-end); s=$(mts "$t" stop)
	awk -v r="$r" -v e="$e" -v s="$s" -v isp="$ISP_IP" -v happ="$HAPP_IP" -v pre="$(mts "$t" event-start)" '
	function f(k,   i,a) { for (i = 2; i <= NF; i++) { split($i, a, "="); if (a[1] == k) return a[2] } return "" }
	$1 >= r && $1 <= s {
		ip = f("ip"); ph = f("ph"); nm = f("name")
		if (ph != lastph) { phases = phases (phases ? " → " : "") ph; lastph = ph }
		if (ip == isp) leak++
		if (happ != "" && ip == happ) viahappip++
		if ($1 < pre && ((ip != "-" && ip != isp) || (nm != "-" && nm != isp))) before++
		if ($1 >= e) {
			if (ip != "-" && ip != isp && ip != happ && rec == "") rec = int($1 - e + 0.5)
			if (nm != "-" && nm != isp && nm != happ && recn == "") recn = int($1 - e + 0.5)
			if (ph == "blocked") blocked = 1
			last = $0
		}
	}
	END {
		if (leak) v = "FAIL: утечка, " leak " проб ушли с IP провайдера"
		else if (viahappip) v = "FAIL: " viahappip " проб ушли через Happ мимо noctis"
		else if (!before) v = "WARN: до события не было ни одной пробы через прокси"
		else if (rec != "") v = "OK: трафик снова через прокси через " rec " с после события" (recn != "" ? ", DNS через " recn " с" : ", DNS НЕ заработал")
		else if (blocked) v = "OK (fail-closed): blocked, сети нет до retry/restore"
		else v = "WARN: сети нет и фаза не blocked"
		print v
		print "фазы: " phases > "/dev/stderr"
		print "последнее наблюдение: " last > "/dev/stderr"
	}' "$RUN/observe.log" 2>"$d/phases.txt"
	# Outbound packets on a physical interface while the session was up that are
	# not to the server: to be read by a person (Happ's own server shows here).
	local f filt="not arp and not (udp port 67 or udp port 68 or udp port 5353 or udp port 1900) and not ether multicast and not ether broadcast"
	for u in $UPSTREAM; do filt="$filt and not host $u"; done
	# The window is the filter's own life: first filter-up after the check began,
	# to the first filter-down/done/none after the stop.
	local fu fd
	fu=$(awk -v a="$(mts "$t" start)" '$1>=a && $2=="filter-up"{print $1; exit}' "$RUN/phases.log")
	fd=$(awk -v a="$s" '$1>=a && ($2=="filter-down" || $2=="done" || $2=="none"){print $1; exit}' "$RUN/phases.log")
	fu=${fu:-$r}; fd=${fd:-$(mts "$t" stopped)}
	echo "окно фильтра: $fu … $fd" >>"$d/phases.txt"
	: >"$d/outside.txt"
	for f in "$RUN"/pcap-*.pcap; do
		[ -s "$f" ] || continue
		tcpdump -nr "$f" -tt "$filt" 2>/dev/null | awk -v r="$fu" -v s="$fd" -v i="$(basename "$f" .pcap)" '$1+0>=r && $1+0<=s {print i": "$0}' >>"$d/outside.txt"
	done
	grep -E '\.53: |\.853: ' "$d/outside.txt" >"$d/outside-dns.txt"
	awk '{for (i=1;i<=NF;i++) if ($i==">") {h=$(i+1); sub(/:$/,"",h); sub(/\.[0-9]+$/,"",h); print h}}' "$d/outside.txt" | sort | uniq -c | sort -rn | head -10 >"$d/outside-top.txt"
}

# ---- one check ----------------------------------------------------------------------------
run_check() { # run_check NAME EVENT_FN [weak]
	local t=$1 ev=$2 weak=${3:-} d=$RUN/$1 v rs="" ok=1
	mkdir -p "$d"; SKIPPED=0
	say "Проверка $t"
	scutil --dns >"$d/dns-pre" 2>&1
	local via_pre; via_pre=$(route_if 8.8.8.8)
	mark "$t" start
	ensure_broker || { echo "| $t | FAIL: broker не запустился | | |" >>"$SUMMARY"; return; }
	if ! up_session "$d/up.log"; then
		echo "| $t | FAIL: mode 3 не поднялся (up.log) | | |" >>"$SUMMARY"
		stop_session; wait_for 20 net_clean; return
	fi
	mark "$t" ready; note "mode 3 включён, 30 с проверяю, что трафик идёт через прокси"
	sleep 30
	mark "$t" event-start; $ev; mark "$t" event-end
	if [ "$SKIPPED" = 1 ]; then
		stop_session; wait_for 20 net_clean
		echo "| $t | пропущено | | |" >>"$SUMMARY"; return
	fi
	note "наблюдаю ${OBSERVE} с"
	sleep "$OBSERVE"
	mark "$t" stop; stop_session || rs="$rs; сессия не завершилась за 30 с"
	wait_for 25 net_clean || { ok=0; rs="$rs; после stop: anchor $(anchor_n), DNS key $(dns_key_gone && echo нет || echo ОСТАЛСЯ), dns1 $(dns_first)"; }
	[ "$(pf_status)" = "$(cat "$SAVED/pf-was")" ] || { ok=0; rs="$rs; pf $(pf_status)"; }
	if [ -z "$weak" ]; then
		sleep 3
		scutil --dns >"$d/dns-post" 2>&1
		cmp -s "$d/dns-pre" "$d/dns-post" || { ok=0; rs="$rs; scutil --dns отличается (dns.diff)"; diff "$d/dns-pre" "$d/dns-post" >"$d/dns.diff"; }
		[ "$(route_if 8.8.8.8)" = "$via_pre" ] || { ok=0; rs="$rs; маршрут $(route_if 8.8.8.8), был $via_pre"; }
	fi
	main_dump | cmp -s - "$RUN/pf-main-before" || { ok=0; rs="$rs; основной набор pf изменился"; }
	mark "$t" stopped
	v=$(analyze "$t")
	[ "$ok" = 1 ] && rs="OK${rs}" || rs="FAIL${rs}"
	# The gateway resolves the server's own name directly, by design; that is
	# counted apart from everything else, which a person reads.
	local all srv; all=$(grep -c . "$d/outside.txt"); srv=$(grep -cF "? $SEL." "$d/outside-dns.txt")
	echo "| $t | $v | $rs | $((all - srv)) прочих (+$srv DNS имени сервера) |" >>"$SUMMARY"
	note "$v"; note "восстановление: $rs"
}

{
	echo "# Manual mode-3 checks, $(date '+%Y-%m-%d %H:%M')"
	echo
	echo "commit $(git -C "$REPO" rev-parse --short HEAD 2>/dev/null), server $SEL, Happ: ${HAPP:-нет} (было: ${HAPP_WAS:-—}), Wi-Fi $WIFI"
	echo
	echo "| Проверка | После события | Восстановление после stop | Пакеты мимо сервера при поднятом фильтре |"
	echo "|---|---|---|---|"
} >"$SUMMARY"

for t in $TESTS; do
	case "$t" in
	sleep-short) run_check sleep-short ev_sleep_short ;;
	sleep-long) run_check sleep-long ev_sleep_long ;;
	wifi-bounce)
		if [ -z "$WIFI" ] || [ "$(route_if default)" != "$WIFI" ]; then echo "| wifi-bounce | пропущено: интернет не через Wi-Fi | | |" >>"$SUMMARY"
		else run_check wifi-bounce ev_wifi_bounce; fi ;;
	wifi-switch)
		if [ -z "$WIFI" ]; then echo "| wifi-switch | пропущено: нет Wi-Fi | | |" >>"$SUMMARY"
		else
			run_check wifi-switch ev_wifi_switch weak
			[ "$SKIPPED" = 1 ] || ask "Верни Wi-Fi на обычную сеть и нажми Enter" >/dev/null
			wait_for 30 sh -c "ipconfig getifaddr $WIFI | grep -q ."
		fi ;;
	happ-before | happ-after)
		if [ -z "$HAPP" ]; then echo "| $t | пропущено: Happ не найден в scutil --nc list | | |" >>"$SUMMARY"; continue; fi
		if [ -z "$HAPP_IP" ]; then
			ev_happ_on; sleep 5; HAPP_IP=$(probe "$TRACE_IP"); ev_happ_off
			note "выходной IP Happ записан"
		fi
		if [ "$t" = happ-before ]; then
			# Happ first: the snapshot run_check takes includes Happ, so the
			# restore is checked against Happ's own DNS and routes.
			ev_happ_on; sleep 5
			run_check happ-before :
			[ "$(happ_state)" = Connected ] || echo "  happ-before: Happ после stop: $(happ_state)" >>"$SUMMARY.notes"
			ev_happ_off
		else
			run_check happ-after ev_happ_after
		fi ;;
	esac
done

[ -s "$SUMMARY.notes" ] && { echo; cat "$SUMMARY.notes"; } >>"$SUMMARY"
{
	echo
	echo "ISP IP / Happ IP: записаны, в отчёт не попадают. Детали: <check>/phases.txt, up.log, outside-top.txt, outside-dns.txt; observe.log, broker.log."
} >>"$SUMMARY"
say "Готово. Сводка: $SUMMARY"
cat "$SUMMARY"
say "Напиши Claude: «готово, $(basename "$RUN")»"
