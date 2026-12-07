#!/bin/bash
# Spike for the macOS mode-3 pf filter (design §3.1). Run as root on the Mac
# under test:  sudo host/scripts/spike-pf-darwin.sh 2>&1 | tee spike.log
#
# It answers these questions about pf on this machine, one line each:
#   Q1  a `group` rule passes a uid-0 process whose egid is the gateway gid, and
#       does not pass other root processes
#   Q2  the same holds for an anchor reached through the stock /etc/pf.conf
#   Q3  `pfctl -X <our token>` leaves a pf enabled by someone else's token enabled
#   Q4  states a foreign `pass out all keep state` ruleset opened before our
#       anchor existed still carry traffic, and whether `pfctl -k` stops them
#   Q5  a loopback TCP connection open before our anchor loads and before the
#       `pfctl -k` kill still carries a byte afterwards (a control with a stateful
#       lo0 rule is run too, to show the probe can fail)
#   Q6  pf enabled with plain `pfctl -e` (no token), then our -E and -X: is pf
#       still enabled?
# Optional: ANCHOR_FILE=<rules> makes Q2/Q4/Q5 load that file (for example the
# broker's rendered anchor) instead of the built-in copy; READBACK_OUT=<file>
# receives `pfctl -a com.apple/noctis -s rules` after the Q2 load.
#
# While the probes run the machine's own network is blocked. A safety timer
# restores everything after SAFETY seconds even if this script is killed, and
# the EXIT/INT/TERM trap does the same on the way out.
#
# Restore policy (exact restore is not possible: `pfctl -s` does not print
# options, tables or load directives, so a saved dump cannot be loaded back as
# the same ruleset). The script therefore REFUSES to run unless the main ruleset
# is the stock one, which is what `pfctl -f /etc/pf.conf` puts back. "Stock" is
# checked by exact text of `pfctl -s rules/nat/dummynet`, because
# `pfctl -nvf /etc/pf.conf` prints a different, unparsed form that cannot be
# compared. pf's enabled/disabled state is restored separately: if pf was
# Disabled before, it ends Disabled.
#
# pf must be Disabled when the script starts (it refuses otherwise): the restore
# disables pf, which would switch off a firewall somebody else enabled. The
# restore's decisions use grep, not command substitutions (see restore()), and
# `SPIKE_SELFTEST=1 host/scripts/spike-pf-darwin.sh` runs a stub-pfctl
# reproduction of the dead-pipe failure without root.
#
# Side effects to know about: while the probes run every pf state on the machine
# is killed (`pfctl -k`, as the broker's KillStates does), so connections of
# other software are reset once. The group noctis-gw (gid 380) is created if
# missing and stays: the installer will own it.
set -u

GROUP=noctis-gw
GID=380
ANCHOR=com.apple/noctis
SAFETY=${SAFETY:-120}
HOST=example.com
MAINPID=$$
IP=
KILLER=

say() { echo "$1"; echo "$1" >>"$STATE/results"; }
pf_status() { pfctl -s info 2>&1 | awk '/^Status:/{print $2}'; }
main_dump() { { pfctl -s rules; echo --; pfctl -s nat; echo --; pfctl -s dummynet; } 2>/dev/null; }

# restore is everything that puts the machine back. It reads its inputs from
# files, so the safety timer (a forked copy that never sees later variables)
# releases the same tokens the script took.
restore() {
	pfctl -a "$ANCHOR" -F all >/dev/null 2>&1
	if [ -e "$STATE/main-replaced" ]; then
		pfctl -f /etc/pf.conf >/dev/null 2>&1
		rm -f "$STATE/main-replaced"
	fi
	if [ -s "$STATE/tokens" ]; then
		while read -r t; do
			[ -n "$t" ] && pfctl -X "$t" >>"$STATE/restore.log" 2>&1
		done <"$STATE/tokens"
		: >"$STATE/tokens"
	fi
	# Decided with grep on files and pipes, never with `[ "$(...)" = ... ]`: in
	# bash 3.2 bytes of a failed builtin write stay in the shell's stdout buffer
	# and the next command substitution flushes them into its result, so such a
	# comparison can silently fail. pf was Disabled before (the script refuses to
	# run otherwise), and a plain `pfctl -e` leaves a reference no token covers, so
	# -d is unconditional, and harmless on a disabled pf.
	if grep -qx Disabled "$STATE/was" 2>/dev/null; then
		pfctl -d >>"$STATE/restore.log" 2>&1
	fi
	if pfctl -s info 2>&1 | grep -q '^Status: Enabled'; then
		echo "restore: pf is Enabled after the restore" >>"$STATE/restore.log"
	else
		echo "restore: pf is Disabled after the restore" >>"$STATE/restore.log"
	fi
}

DONE=0
cleanup() {
	# A builtin write that fails with EPIPE leaves its bytes in bash's stdout
	# buffer; a successful write discards them, so nothing stale reaches a later
	# command substitution.
	echo -n >/dev/null
	[ "$DONE" = 1 ] && return
	DONE=1
	exec 3>&-
	if [ -z "${SPIKE_SELFTEST:-}" ]; then
		[ -n "${IP:-}" ] && pkill -f "nc -w 15 ${IP:-} 80" 2>/dev/null
		pkill -f "IO::Socket::INET" 2>/dev/null
		pkill -f "nc -w 15 127.0.0.1" 2>/dev/null
	fi
	restore
	# The safety net goes only after the restore, so a restore that dies half way
	# still has the timer behind it.
	[ -n "${KILLER:-}" ] && kill "$KILLER" 2>/dev/null
	grep -v ALTQ "$STATE/restore.log" 2>/dev/null | sed 's/^/  restore: /'
	echo "pf state after: $(pf_status)"
	echo "main ruleset after:"
	main_dump | sed 's/^/  /'
	if [ -s "$STATE/main-before" ] && main_dump | cmp -s - "$STATE/main-before"; then
		echo "main ruleset identical to before: yes"
	else
		echo "main ruleset identical to before: NO"
	fi
	rm -rf "$STATE"
}
# selftest reproduces the failure that once left pf Enabled: a write to a peer
# that is gone (EPIPE) followed by cleanup. pfctl is a stub, so no root and no pf
# are involved:  SPIKE_SELFTEST=1 host/scripts/spike-pf-darwin.sh
if [ -n "${SPIKE_SELFTEST:-}" ]; then
	T=$(mktemp -d /tmp/noctis-pf-selftest.XXXXXX)
	mkdir "$T/bin"
	cat >"$T/bin/pfctl" <<'STUB'
#!/bin/sh
# stub: pf is "Enabled" while $T/enabled exists; -d removes it, -X leaves it
# enabled (the plain -e reference), as the real pfctl did in Q6.
echo "$*" >>"$T/calls"
case "$1" in
-d) rm -f "$T/enabled"; echo "pf disabled" ;;
-X) echo "disable request successful. 1 more pf enable reference(s) remaining, pf still enabled." ;;
-s) if [ "$2" = info ]; then [ -e "$T/enabled" ] && echo "Status: Enabled" || echo "Status: Disabled"; fi ;;
esac
STUB
	chmod +x "$T/bin/pfctl"
	export T PATH="$T/bin:$PATH"
	STATE=$T/state; mkdir "$STATE"
	echo Disabled >"$STATE/was"; echo 123 >"$STATE/tokens"; touch "$T/enabled"
	trap '' PIPE
	mkfifo "$T/f"; cat "$T/f" >/dev/null & R=$!
	exec 3>"$T/f"; kill $R; wait $R 2>/dev/null
	printf 'two
' >&3 2>/dev/null   # the dead-pipe write: EPIPE, bytes stay buffered
	cleanup
	if grep -qx -e '-d' "$T/calls" && ! [ -e "$T/enabled" ]; then
		echo "selftest PASS: cleanup after a dead-pipe write called pfctl -d"; rc=0
	else
		echo "selftest FAIL: pfctl -d not called after a dead-pipe write"; rc=1
	fi
	rm -rf "$T"
	exit $rc
fi

if [ "$(id -u)" != 0 ]; then
	echo "spike-pf-darwin: needs root (sudo)" >&2
	exit 2
fi
STATE=$(mktemp -d /tmp/noctis-pf-spike.XXXXXX)
: >"$STATE/tokens"

trap 'cleanup' EXIT
trap 'cleanup; exit 130' INT
trap 'cleanup; exit 143' TERM

pf_status >"$STATE/was"
main_dump >"$STATE/main-before"
echo "pf state before: $(cat "$STATE/was")"
echo "main ruleset before:"
sed 's/^/  /' "$STATE/main-before"

# Refuse unless the main ruleset is the stock one (see the header).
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
	echo "spike-pf-darwin: the main ruleset is not the stock /etc/pf.conf one; refusing, since it cannot be restored exactly" >&2
	exit 2
fi

# pf must be Disabled to begin with: Q6 leaves a reference that only `pfctl -d`
# removes, and that would switch off a firewall somebody else enabled.
if ! grep -qx Disabled "$STATE/was"; then
	echo "spike-pf-darwin: pf is $(cat "$STATE/was") at start; refusing, the script restores pf by disabling it" >&2
	exit 2
fi

# Safety net, started before anything is changed. It also ends this script, so
# the probes cannot go on against a restored network.
(
	sleep "$SAFETY"
	restore
	kill -TERM "$MAINPID" 2>/dev/null
) >/dev/null 2>&1 </dev/null &
KILLER=$!

# The group is created only if it is missing.
if ! dscl . -read /Groups/$GROUP >/dev/null 2>&1; then
	dscl . -create /Groups/$GROUP PrimaryGroupID $GID || { echo "cannot create group"; exit 2; }
	echo "created group $GROUP ($GID)"
fi
echo "group: $(dscl . -read /Groups/$GROUP PrimaryGroupID)"

# Resolve before any rule is loaded: the block rules also stop mDNSResponder.
IP=$(dscacheutil -q host -a name $HOST | awk '/^ip_address/{print $2; exit}')
[ -n "$IP" ] || { echo "cannot resolve $HOST"; exit 2; }
echo "$HOST -> $IP"

# gid_run runs a command as uid 0 with egid AND the supplementary group list set
# to $GID. sudo has no runas group here, so perl sets the ids before exec; the
# wrapper prints what the process has. The `id -G` list is directory-service
# membership for root, not the credential's list, so it need not contain 380;
# `id -g` is the effective gid. The probe sets egid and groups together, so it
# does not separate the two (the xnu source matches the egid).
gid_run() {
	perl -e '$(=380; $)="380 380"; exec @ARGV' sh -c 'echo "  probe ids: uid=$(id -u) egid=$(id -g) groups=$(id -G)" >&2; exec "$@"' sh "$@"
}
fetch() { curl -sm5 -o /dev/null -w '%{http_code}' --resolve $HOST:443:$IP https://$HOST; }

# probe sets G_RC/G_CODE (the gateway-gid fetch) and R_RC/R_CODE (plain root).
probe() {
	G_CODE=$(gid_run curl -sm5 -o /dev/null -w '%{http_code}' --resolve $HOST:443:$IP https://$HOST); G_RC=$?
	R_CODE=$(fetch); R_RC=$?
	echo "  gid $GID: rc=$G_RC http=$G_CODE; plain root: rc=$R_RC http=$R_CODE"
}
verdict() { [ "$G_RC" = 0 ] && [ "$G_CODE" = 200 ] && [ "$R_RC" != 0 ]; }
take_token() {
	local t
	t=$(pfctl -E 2>&1 | awk '/Token/{print $3}')
	echo "$t" >>"$STATE/tokens"
	echo "$t"
}
drop_token() {
	pfctl -X "$1" >/dev/null 2>&1
	local rc=$?
	grep -vx "$1" "$STATE/tokens" >"$STATE/t2"; mv "$STATE/t2" "$STATE/tokens"
	return $rc
}

# Both must work before any rule exists, or a later failure proves nothing.
echo "control, no rules for the probe:"
probe
if ! { [ "$G_RC" = 0 ] && [ "$R_RC" = 0 ]; }; then
	echo "Q1 FAIL control fetch fails with no filter: network or resolution problem, nothing learned"
	exit 1
fi

TOKEN_A=$(take_token)    # "someone else's" enable
TOKEN=$(take_token)      # ours
echo "tokens: foreign=$TOKEN_A ours=$TOKEN"

# Q1: group rule as the main ruleset, so nothing but the rule is under test.
touch "$STATE/main-replaced"
pfctl -f - <<RULES 2>&1 | grep -v -e ALTQ -e 'flushing of rules' -e 'present in the main' -e 'See /etc/pf.conf' -e '^$'
pass out quick on lo0 all
pass out quick proto tcp group $GROUP
pass out quick proto udp group $GROUP
block out quick all
RULES
echo "Q1 ruleset:"; pfctl -s rules 2>/dev/null | sed 's/^/  /'
probe
if verdict; then
	Q1="Q1 PASS group $GROUP passes egid $GID root fetch (http $G_CODE), plain root blocked (rc=$R_RC)"
else
	Q1="Q1 FAIL gid-run rc=$G_RC http=$G_CODE, plain root rc=$R_RC http=$R_CODE"
fi
say "$Q1"
verdict || exit 1

# Q2: the stock main ruleset, our anchor reached through com.apple/*. The rules
# are the form the broker renders (numeric gid, block return, per family).
pfctl -f /etc/pf.conf 2>&1 | grep -v -e ALTQ -e 'flushing of rules' -e 'present in the main' -e 'See /etc/pf.conf' -e '^$'
echo "stock main ruleset:"; pfctl -s rules 2>/dev/null | sed 's/^/  /'
HOOK=no; pfctl -s rules 2>/dev/null | grep -q '^anchor "com.apple/\*"' && HOOK=yes
# ours loads the anchor. Modes for Q5: "stateful" makes the lo0 rule stateful
# again (the old rule text), "nolo0" drops the lo0 rule altogether.
ours() {
	if [ -n "${ANCHOR_FILE:-}" ]; then
		case "${1:-}" in
		stateful) sed 's/^\(pass out quick on lo0 all\) no state$/\1/' "$ANCHOR_FILE" ;;
		nolo0) sed '/on lo0/d' "$ANCHOR_FILE" ;;
		*) cat "$ANCHOR_FILE" ;;
		esac
	else
		case "${1:-}" in
		stateful) echo "pass out quick on lo0 all" ;;
		nolo0) ;;
		*) echo "pass out quick on lo0 all no state" ;;
		esac
		cat <<RULES
pass out quick proto tcp group $GID
pass out quick proto udp group $GID
block return out quick inet all
block return out quick inet6 all
RULES
	fi | pfctl -a "$ANCHOR" -f - 2>&1 | grep -v ALTQ
}
ours
echo "anchor rules:"; pfctl -a "$ANCHOR" -s rules 2>/dev/null | sed 's/^/  /'
[ -n "${READBACK_OUT:-}" ] && pfctl -a "$ANCHOR" -s rules 2>/dev/null >"$READBACK_OUT"
probe
if [ "$HOOK" = yes ] && verdict; then
	say "Q2 PASS anchor $ANCHOR reached via stock pf.conf (anchor com.apple/* present): gid $GID http=$G_CODE, plain root rc=$R_RC"
else
	say "Q2 FAIL hooked=$HOOK gid-run rc=$G_RC http=$G_CODE, plain root rc=$R_RC http=$R_CODE"
fi
# icmp is not covered by a group rule; measured, not assumed.
gid_run ping -c1 -t2 $IP >/dev/null 2>&1; PING_RC=$?
echo "  INFO icmp as egid $GID with the anchor loaded: ping rc=$PING_RC (0 = icmp passed, nonzero = blocked)"

# Q3: someone else's token (A) is still held; ours is released.
drop_token "$TOKEN"; XRC=$?
if pfctl -s info 2>&1 | grep -q 'Status: Enabled'; then
	say "Q3 PASS after pfctl -X <our token> (rc=$XRC) pf is still Enabled with the foreign token held"
else
	say "Q3 FAIL after pfctl -X <our token> (rc=$XRC) pf is $(pf_status)"
fi

# Q6: pf enabled by plain `pfctl -e` (no token), as launchd jobs and firewall
# tools do. All tokens are released first so nothing else keeps it enabled.
pfctl -a "$ANCHOR" -F all >/dev/null 2>&1
drop_token "$TOKEN_A"
S0=$(pf_status)
pfctl -e >/dev/null 2>&1
S1=$(pf_status)
T6=$(take_token)
S2=$(pf_status)
drop_token "$T6"; X6=$?
S3=$(pf_status)
if [ "$S1" = Enabled ] && [ "$S3" = Enabled ]; then
	say "Q6 PASS pf Enabled after pfctl -e, -E, -X <ours> (rc=$X6): status chain $S0 -> $S1 -> $S2 -> $S3"
else
	say "Q6 FAIL pf $S3 after pfctl -e, -E, -X <ours> (rc=$X6): status chain $S0 -> $S1 -> $S2 -> $S3"
fi
# Back to a known enabled state for Q4/Q5, held by a token (the release at the end
# disables pf again if it was disabled before).
TOKEN_B=$(take_token)

# Q4: a foreign ruleset (non-quick pass keep state, then the system anchors) is
# the main ruleset. A connection is opened and half-sent under it, our anchor is
# loaded, and the rest is sent.
FIFO=$STATE/fifo
touch "$STATE/main-replaced"
pfctl -f - <<RULES 2>&1 | grep -v -e ALTQ -e 'flushing of rules' -e 'present in the main' -e 'See /etc/pf.conf' -e '^$'
pass out all keep state
anchor "com.apple/*"
RULES
echo "foreign main ruleset:"; pfctl -s rules 2>/dev/null | sed 's/^/  /'

kill_states() {
	for c in 0.0.0.0/0 ::/0; do
		pfctl -k $c 2>&1 | grep -v ALTQ | sed "s|^|  pfctl -k $c: |"
		echo "  pfctl -k $c rc=${PIPESTATUS[0]}"
	done
}

# round opens a connection with no anchor rules loaded, loads ours, optionally
# kills states the way the broker does, finishes the request, and says whether
# the server answered. Returns 0 answered, 1 not answered, 2 the connection was
# never established beforehand (the probe proves nothing then).
round() {
	kill_first=$1
	pfctl -a "$ANCHOR" -F all >/dev/null 2>&1
	rm -f "$FIFO"; mkfifo "$FIFO"
	: >"$STATE/nc.out"
	nc -w 15 $IP 80 <"$FIFO" >"$STATE/nc.out" 2>&1 &
	NCPID=$!
	exec 3>"$FIFO"
	/usr/bin/printf 'GET / HTTP/1.1\r\nHost: %s\r\n' $HOST >&3
	sleep 1
	ST=$(pfctl -s states 2>/dev/null | grep -F "$IP:80" | head -2)
	echo "  state before our anchor:"; echo "$ST" | sed 's/^/    /'
	ours >/dev/null
	CTL=$(fetch); echo "  control (new root connection after anchor): rc=$? http=$CTL"
	[ "$kill_first" = 1 ] && { kill_states; echo "  state after kill:"; pfctl -s states 2>/dev/null | grep -F "$IP:80" | head -2 | sed 's/^/    /'; }
	{ /usr/bin/printf 'Connection: close\r\n\r\n' >&3; } 2>/dev/null
	sleep 3
	exec 3>&-
	kill $NCPID 2>/dev/null; wait $NCPID 2>/dev/null
	echo "  nc output: $(head -c 60 "$STATE/nc.out" | tr '\r\n' '  ')"
	echo "$ST" | grep -q 'ESTABLISHED:ESTABLISHED' || return 2
	grep -q '^HTTP/' "$STATE/nc.out"
}
trap '' PIPE
echo "Q4 round 1: no state kill"
round 0; B1=$?
echo "Q4 round 2: pfctl -k like KillStates(\"foreign\")"
round 1; B2=$?
if [ $B1 = 2 ] || [ $B2 = 2 ]; then
	say "Q4 ERROR the connection was not ESTABLISHED before our anchor loaded (round1=$B1 round2=$B2): nothing learned"
else
	BY=no; [ $B1 = 0 ] && BY=yes
	KS=stops; [ $B2 = 0 ] && KS=does-not-stop
	say "Q4 PASS bypass=$BY (established flow answered through our anchor: $BY); pfctl -k 0.0.0.0/0 -k ::/0 $KS it"
fi

trap - PIPE

# Q5: a TCP connection on 127.0.0.1 open before our anchor loads and before the
# kill. The foreign ruleset above gives it a state, which the kill then removes:
# the case that matters when pf was already enabled. `round5 stateful` is the
# control with the old rule text and must break the connection.
PORT=$((20000 + $$ % 20000))
round5() {
	mode=$1
	pfctl -a "$ANCHOR" -F all >/dev/null 2>&1
	rm -f "$FIFO"; mkfifo "$FIFO"
	: >"$STATE/srv.out"
	# A perl listener, not `nc -l`: it appends every read to the file at once.
	perl -MIO::Socket::INET -e '
		$|=1; my $l=IO::Socket::INET->new(Listen=>1,LocalAddr=>"127.0.0.1",LocalPort=>shift,ReuseAddr=>1) or die;
		open(my $o,">>",shift); select((select($o),$|=1)[0]);
		my $c=$l->accept; while (sysread($c,my $b,4096)) { print $o $b }' $PORT "$STATE/srv.out" 2>/dev/null &
	SRV=$!
	sleep 1
	nc -w 15 127.0.0.1 $PORT <"$FIFO" >/dev/null 2>&1 &
	CLI=$!
	exec 3>"$FIFO"
	/usr/bin/printf 'one\n' >&3
	sleep 1
	ST=$(pfctl -s states 2>/dev/null | grep -F "127.0.0.1:$PORT" | head -2)
	echo "  loopback state before our anchor:"; echo "$ST" | sed 's/^/    /'
	ours $mode >/dev/null
	kill_states
	{ /usr/bin/printf 'two\n' >&3; } 2>/dev/null
	sleep 2
	exec 3>&-
	kill $CLI $SRV 2>/dev/null; wait $CLI $SRV 2>/dev/null
	echo "  server received: $(tr '\n' ' ' <"$STATE/srv.out")"
	# pf shows a loopback state as FIN_WAIT_2 (it sees one direction only), so
	# the precondition is the delivered first byte plus a pf state line.
	grep -q one "$STATE/srv.out"; got1=$?
	grep -q two "$STATE/srv.out"; got2=$?
	echo "  checks: first byte rc=$got1, pf state line: $([ -n "$ST" ] && echo yes || echo no), second byte rc=$got2"
	[ $got1 = 0 ] || return 2
	[ -n "$ST" ] || return 2
	return $got2
}
trap '' PIPE   # a peer reset by pfctl -k makes the later write fail; that is the result, not an abort
echo "Q5 round: loopback connection, anchor loaded, states killed"
round5 ""; L1=$?
echo "Q5 control: same with a stateful lo0 rule (the old rule text)"
round5 stateful; L2=$?
echo "Q5 control: same with no lo0 rule at all"
round5 nolo0; L3=$?
if [ $L1 = 2 ] || [ $L2 = 2 ] || [ $L3 = 2 ]; then
	say "Q5 ERROR the loopback connection was not established, or had no pf state, before the load (rounds $L1/$L2/$L3): nothing learned"
elif [ $L1 = 0 ]; then
	say "Q5 PASS established loopback TCP survives anchor load and pfctl -k with the stateless lo0 rule (controls: stateful rule round=$L2, no lo0 rule round=$L3; 0 = survived, 1 = reset)"
else
	say "Q5 FAIL loopback byte did not arrive with the stateless lo0 rule (rounds $L1/$L2/$L3)"
fi
trap - PIPE

echo "--- summary ---"
cat "$STATE/results"
exit 0
