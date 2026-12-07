#!/usr/bin/env bash
# Manual checks of the privileged component as an installed service (macOS).
#
#   host/scripts/manual-service-darwin.sh            # part 1: install, mode 3, then asks for a reboot
#   host/scripts/manual-service-darwin.sh --part 2   # after the reboot: the rest
#
# Run as yourself, not under sudo: it builds as you and asks for the sudo
# password once per part (the ticket is kept alive while it runs). Evidence and
# summary.md go to /tmp/noctis-service/<part>-<timestamp>/.
#
# Part 1: preflight, build two versions, install v1, status running, mode 3
#         through the service with an exit-IP probe, repeat install says
#         "already installed". Then it asks you to reboot.
# Part 2: status running after the reboot, mode 3 again; install v2 under a live
#         session is refused; after the stop it updates and the old version dir
#         is gone; launchctl kickstart -k under a live session and the capture
#         comes back; Login Items off -> status disabled (you flip the switch);
#         uninstall leaves the machine as before part 1.
set -u

SCRIPT="$(cd "$(dirname "$0")" && pwd)/$(basename "$0")"
REPO="$(cd "$(dirname "$0")/.." && pwd)"
# Not /tmp: macOS empties it at boot, and part 2 runs after a reboot.
ROOT="$HOME/Library/Caches/noctis-service"
LABEL=info.c0nn3ct.noctis.broker
PLIST=/Library/LaunchDaemons/$LABEL.plist
LIBEXEC=/usr/local/libexec/noctis
STATE_DIR="/Library/Application Support/Noctis"
ANCHOR=com.apple/noctis
DNS_KEY=State:/Network/Service/NoctisTun/DNS
TRACE=https://1.1.1.1/cdn-cgi/trace

PART=1
while [ $# -gt 0 ]; do
	case "$1" in
	--part) PART=$2; shift 2 ;;
	*) echo "usage: $0 [--part 1|2]" >&2; exit 2 ;;
	esac
done
if [ "$(id -u)" = 0 ]; then echo "run it as yourself, not under sudo" >&2; exit 2; fi

RUN="$ROOT/part${PART}-$(date +%Y%m%d-%H%M%S)"
mkdir -p "$RUN" "$ROOT/v1" "$ROOT/v2"
SUMMARY="$RUN/summary.md"
FAILS=0
say() { printf '\n\033[1m== %s\033[0m\n' "$*"; }
ok() { echo "| ${1} | PASS | ${2:-} |" >>"$SUMMARY"; printf '  PASS %s %s\n' "$1" "${2:-}"; }
bad() { echo "| ${1} | **FAIL** | ${2:-} |" >>"$SUMMARY"; printf '  \033[31mFAIL\033[0m %s %s\n' "$1" "${2:-}"; FAILS=$((FAILS + 1)); }
ask() { local a; printf '\n\033[1;33m>>> %s\033[0m\n' "$1" >/dev/tty; read -r a </dev/tty; echo "$a"; }
check() { if "$2" >/dev/null 2>&1; then ok "$1" "$3"; else bad "$1" "$3"; fi; }

# ---- sudo once, kept alive -----------------------------------------------------------
say "Нужен пароль sudo (установка службы, pf и DNS требуют root)"
sudo -v || exit 1
( while sleep 50; do sudo -n -v 2>/dev/null || exit; done ) &
KEEP=$!
trap 'kill $KEEP 2>/dev/null; pkill -INT -f "$ROOT/v[12]/noctis up" 2>/dev/null' EXIT

# ---- helpers -------------------------------------------------------------------------
build() { # build DIR VERSION
	(cd "$REPO" && go build -ldflags "-X noctis/internal/app.Version=$2" -o "$1/noctis" ./cmd/noctis &&
		go build -ldflags "-X main.version=$2" -o "$1/noctis-broker" ./cmd/noctis-broker) || return 1
	cp "$REPO/embed/sing-box" "$1/sing-box"
}
state() { "$1/noctis" service status --json 2>/dev/null | sed -n 's/.*"state": *"\([^"]*\)".*/\1/p' | head -1; }
anchor_n() { sudo -n pfctl -a "$ANCHOR" -s rules 2>/dev/null | grep -c .; }
dns_key_gone() { printf 'show %s\n' "$DNS_KEY" | scutil 2>&1 | grep -q 'No such key'; }
dns_snapshot() { scutil --dns | grep -v 'reach\|flags\|if_index'; }
exit_ip() { curl -s -m 10 "$TRACE" | awk -F= '/^ip=/{print $2}'; }
phase() { sudo -n cat "$STATE_DIR/tun.json" 2>/dev/null | grep -o '"Phase" *: *"[^"]*"' | sed 's/.*"\([^"]*\)"$/\1/'; }
up3() { # up3 DIR: start mode 3 in the background, wait for the session line
	"$1/noctis" up --system 3 --mode global >"$RUN/up-$2.log" 2>&1 &
	UP_PID=$!
	local i
	for i in $(seq 1 30); do
		grep -q '· session ' "$RUN/up-$2.log" && return 0
		kill -0 $UP_PID 2>/dev/null || return 1
		sleep 1
	done
	return 1
}
down3() { kill -INT "$UP_PID" 2>/dev/null; wait "$UP_PID" 2>/dev/null; sleep 2; }
mode3_check() { # mode3_check DIR NAME
	if ! up3 "$1" "$2"; then bad "$2: mode 3 starts" "$(tail -3 "$RUN/up-$2.log" | tr '\n' ' ')"; return 1; fi
	# The upstream chain refuses some connections on its own (socks5 code=1), so
	# one failed probe says nothing about the capture; any proxy exit does.
	local ip i
	for i in 1 2 3 4 5 6; do
		sleep 2
		ip=$(exit_ip)
		[ -n "$ip" ] && [ "$ip" != "$ISP_IP" ] && break
	done
	if [ -n "$ip" ] && [ "$ip" != "$ISP_IP" ]; then ok "$2: mode 3" "exit through the proxy (try $i)"; else bad "$2: mode 3" "exit IP ${ip:-none} (ISP or nothing) after 6 tries"; fi
	return 0
}

# ---- preflight -----------------------------------------------------------------------
say "Подготовка"
if pgrep -f 'noctis-broker' >/dev/null && [ ! -f "$PLIST" ]; then
	echo "a hand-run noctis-broker is running; stop it first (sudo pkill -f noctis-broker)" >&2; exit 2
fi
ISP_IP=$(exit_ip)
[ -n "$ISP_IP" ] || { echo "no network: the Cloudflare trace did not answer" >&2; exit 2; }
echo "| Check | Result | Note |" >"$SUMMARY"; echo "|---|---|---|" >>"$SUMMARY"
{ echo "# Service checks, part $PART, $(date '+%Y-%m-%d %H:%M')"; echo; echo "commit $(git -C "$REPO" rev-parse --short HEAD)"; echo; cat "$SUMMARY"; } >"$SUMMARY.tmp" && mv "$SUMMARY.tmp" "$SUMMARY"

if [ "$PART" = 1 ]; then
	# Refuse before the snapshot, so a second part 1 cannot overwrite the real "before".
	[ -f "$PLIST" ] && { bad "preflight" "a service is already installed; uninstall it first"; exit 1; }
	say "Снимок машины до установки"
	dns_snapshot >"$ROOT/dns-before"
	sudo -n pfctl -s info 2>/dev/null | awk '/^Status:/{print $2}' >"$ROOT/pf-before"
	dscl . -read /Groups/noctis-gw PrimaryGroupID >/dev/null 2>&1 && echo yes >"$ROOT/group-before" || echo no >"$ROOT/group-before"

	say "Сборка v1 и v2 из $(git -C "$REPO" rev-parse --short HEAD)"
	build "$ROOT/v1" 0.0.0-svc1 && build "$ROOT/v2" 0.0.0-svc2 || { bad build; exit 1; }

	say "Установка v1"
	"$ROOT/v1/noctis" service install >"$RUN/install-v1.log" 2>&1
	[ "$(state "$ROOT/v1")" = running ] && ok "install v1" "status running" || bad "install v1" "$(tail -2 "$RUN/install-v1.log" | tr '\n' ' ')"
	for p in "$PLIST" /etc/newsyslog.d/noctis-broker.conf "$LIBEXEC/install.json"; do
		[ -f "$p" ] || bad "install v1: $p" missing
	done
	"$ROOT/v1/noctis" service install >"$RUN/install-v1-again.log" 2>&1
	grep -q 'already installed' "$RUN/install-v1-again.log" && ok "install v1 again" "already installed" || bad "install v1 again" "$(tail -1 "$RUN/install-v1-again.log")"

	say "Mode 3 через службу"
	mode3_check "$ROOT/v1" v1 && down3
	[ "$(anchor_n)" = 0 ] && dns_key_gone && ok "v1: after stop" "anchor empty, DNS key gone" || bad "v1: after stop" "anchor $(anchor_n)"

	echo; echo "Part 1 done: $SUMMARY"
	cat "$SUMMARY"
	ask "Перезагрузи Mac, войди и запусти: host/scripts/manual-service-darwin.sh --part 2   (Enter — выйти)" >/dev/null
	exit 0
fi

# ---- part 2 ----------------------------------------------------------------------------
[ -x "$ROOT/v1/noctis" ] && [ -x "$ROOT/v2/noctis" ] || { echo "run part 1 first" >&2; exit 2; }

say "После перезагрузки"
[ "$(state "$ROOT/v1")" = running ] && ok "after reboot" "status running" || bad "after reboot" "status $(state "$ROOT/v1")"
mode3_check "$ROOT/v1" reboot && down3

say "Обновление до v2 при живой сессии и после"
OLD_DIR=$(ls -d "$LIBEXEC"/*/ 2>/dev/null | head -1)
if up3 "$ROOT/v1" busy; then
	"$ROOT/v2/noctis" service install >"$RUN/install-v2-busy.log" 2>&1
	grep -q 'in use' "$RUN/install-v2-busy.log" && [ -d "$OLD_DIR" ] && ok "update under a session" "refused" || bad "update under a session" "$(tail -2 "$RUN/install-v2-busy.log" | tr '\n' ' ')"
	down3
else
	bad "update under a session" "mode 3 did not start"
fi
"$ROOT/v2/noctis" service install >"$RUN/install-v2.log" 2>&1
[ "$(state "$ROOT/v2")" = running ] && [ ! -d "$OLD_DIR" ] && ok "update to v2" "running, old dir gone" || bad "update to v2" "state $(state "$ROOT/v2"), old dir $([ -d "$OLD_DIR" ] && echo kept || echo gone)"
[ "$(state "$ROOT/v1")" = outdated ] && ok "v1 sees v2" "outdated" || bad "v1 sees v2" "state $(state "$ROOT/v1")"

say "Перезапуск службы под живой сессией"
if up3 "$ROOT/v2" kick; then
	sudo -n launchctl kickstart -k "system/$LABEL"
	sleep 20
	P=$(phase); IP=$(exit_ip)
	[ "$P" = active ] && [ -n "$IP" ] && [ "$IP" != "$ISP_IP" ] && ok "kickstart under a session" "back to active" || bad "kickstart under a session" "phase $P, exit ${IP:-none}"
	down3
else
	bad "kickstart under a session" "mode 3 did not start"
fi

say "Выключение в Login Items"
ask "Открой System Settings → General → Login Items & Extensions, выключи noctis-broker (или info.c0nn3ct.noctis.broker) и нажми Enter (s — пропустить)" >"$RUN/answer"
if ! grep -qx s "$RUN/answer"; then
	[ "$(state "$ROOT/v2")" = disabled ] && ok "Login Items off" "status disabled" || bad "Login Items off" "status $(state "$ROOT/v2")"
	ask "Включи его обратно и нажми Enter" >/dev/null
	sleep 3
	[ "$(state "$ROOT/v2")" = running ] || "$ROOT/v2/noctis" service install >"$RUN/install-repair.log" 2>&1
	[ "$(state "$ROOT/v2")" = running ] && ok "Login Items on" "running" || bad "Login Items on" "status $(state "$ROOT/v2")"
fi

say "Удаление"
"$ROOT/v2/noctis" service uninstall >"$RUN/uninstall.log" 2>&1
cat "$RUN/uninstall.log"
GONE=yes
for p in "$PLIST" /etc/newsyslog.d/noctis-broker.conf "$LIBEXEC"; do [ -e "$p" ] && GONE="no ($p)"; done
[ "$GONE" = yes ] && ok "uninstall: files" "gone" || bad "uninstall: files" "$GONE left"
[ "$(anchor_n)" = 0 ] && dns_key_gone && ok "uninstall: network" "anchor empty, DNS key gone" || bad "uninstall: network" "anchor $(anchor_n)"
dns_snapshot >"$RUN/dns-after"
diff -q "$ROOT/dns-before" "$RUN/dns-after" >/dev/null && ok "uninstall: scutil --dns" "as before part 1" || bad "uninstall: scutil --dns" "differs, see $RUN/dns-after"
PF_NOW=$(sudo -n pfctl -s info 2>/dev/null | awk '/^Status:/{print $2}')
[ "$PF_NOW" = "$(cat "$ROOT/pf-before")" ] && ok "uninstall: pf" "$PF_NOW as before" || bad "uninstall: pf" "$PF_NOW, was $(cat "$ROOT/pf-before")"
if grep -qx no "$ROOT/group-before"; then
	dscl . -read /Groups/noctis-gw >/dev/null 2>&1 && bad "uninstall: group" "the group made by install is still there" || ok "uninstall: group" "removed"
else
	dscl . -read /Groups/noctis-gw >/dev/null 2>&1 && ok "uninstall: group" "kept (it existed before)" || bad "uninstall: group" "a group that existed before was removed"
fi
[ "$(state "$ROOT/v2")" = absent ] && ok "status after uninstall" absent || bad "status after uninstall" "$(state "$ROOT/v2")"

echo; cat "$SUMMARY"
echo; echo "summary: $SUMMARY ($FAILS failed)"
exit $((FAILS > 0))
