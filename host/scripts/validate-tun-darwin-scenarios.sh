#!/bin/bash
# The scenarios of validate-tun-darwin.sh, one function each. Sourced by it: it
# relies on its helpers (chk, pass, fail, info, bring_up, pk, ...).

# ---- shared checks --------------------------------------------------------------

# phases_in_order A B C: the journal phases were first sampled in this order.
phases_in_order() {
	local prev=0 p t
	for p in "$@"; do
		t=$(phase_ts "$p")
		[ -n "$t" ] || return 1
		perl -e "exit(($t >= $prev) ? 0 : 1)" || return 1
		prev=$t
	done
}

# no_leak_after TS WHAT [FILTER]: zero packets TO the origin after TS on the
# physical and bridge interfaces. Packets from the origin are not counted: with
# the Mac's ACKs blocked, the origin's retransmissions still arrive.
# The optional fourth argument ends the window (the moment the machine was
# restored, after which direct packets are legitimate).
no_leak_after() {
	local n f=${3:-$ORIGIN_FILTER}
	n=$(pkn "$f" "$1" "${4:-9999999999}")
	if [ "$n" = 0 ]; then pass "$2: 0 packets to the origin ($O4, $O6, $LANIP) on any physical or bridge interface"; else
		fail "$2: $n packet(s) to the origin on a physical or bridge interface"
		pk "$f" "$1" "${4:-9999999999}" | head -5 >>"$W/extra-leaks.txt"
	fi
}
proxy_flow_seen() { [ "$(pkn "dst host $VM_IP and tcp port $SSPORT" "$1")" -gt 0 ]; }
last_gen() { grep -o -e 'PHASE phase=[a-z]* gen=[0-9]*' -e 'INITIAL phase=[a-z]* gen=[0-9]*' "$W/up.log" | tail -1 | sed 's/.*gen=//'; }
last_phase() { grep -o -e 'PHASE phase=[a-z]*' -e 'INITIAL phase=[a-z]*' "$W/up.log" | tail -1 | sed 's/.*phase=//'; }
phase_is() { [ "$(last_phase)" = "$1" ]; }
v6_ok() { CURL_T=${CURL_T:-6} curl_o -g -6 "http://[$O6]:$OPORT/" | grep -q noctis-origin-ok; }
lan_ok() { CURL_T=${CURL_T:-6} curl_o "http://$LANIP:$OPORT/" | grep -q noctis-origin-ok; }
vm_ok() { CURL_T=${CURL_T:-4} curl_o "http://$VM_IP:$OPORT/" | grep -q noctis-origin-ok; }
# secs_since T: elapsed seconds, one decimal.
secs_since() { perl -e "printf '%.1f', $(now) - $1"; }
# ready_checks: the usual starting facts after bring_up.
ready_checks() {
	chk "mode 3 session ready" 'session_ready "$W/up.log"'
	TA=$(phase_ts filter-up); : "${TA:=0}"
	chk "protection is active (pf Enabled, anchor blocks)" 'protected_active'
	CURL_T=8
	chk "the origin answers through the tunnel" 'origin_ok'
	chk "the system's DNS points at the capture: the first resolver of scutil --dns is $DNS_TARGET (it was: $(cat "$STATE/dns-first-before"))" 'wait_for 10 dns_overridden'
}

# ---- 1. baseline -> active ---------------------------------------------------------
scenario_baseline() {
	BASELINE="pf Disabled, stock main ruleset, anchor empty, no broker. Control: with no mode 3 a connection to the origin ($O4:$OPORT) has no route but the default one, so its SYN leaves on the physical interface and the pcap must show it (otherwise \"zero leaks\" below would mean nothing)."
	FAULT="none. This is the control run: protection is raised and then lowered the ordinary way."
	start_pcap
	T0=$(now)
	curl_o --connect-timeout 2 "http://$O4:$OPORT/" >/dev/null
	sleep 1
	chk "control: the pcap sees the origin-bound SYN with no protection (the sensor works)" '[ "$(pkn "dst host $O4 and tcp port $OPORT" $T0)" -gt 0 ]'
	chk "control: pf is Disabled" '! pf_enabled'

	bring_up up
	chk "noctis up --system 3 --mode global printed its header (session ready)" 'session_ready "$W/up.log"'
	TA=$(phase_ts filter-up); : "${TA:=0}"
	info "journal phases sampled (every 5 ms; the shorter ones can fall between samples): $(awk '{print $2}' "$PHASELOG" | tr '\n' ' ')"
	chk "journal: filter-up (protection active) was sampled before active, and the state machine allows no other order" 'phases_in_order filter-up active'
	chk "protection-active (filter-up) was journalled" '[ "$TA" != 0 ]'
	chk "pf is Enabled and the anchor blocks" 'protected_active'
	anchor_rules >"$W/extra-anchor-rules.txt"
	chk "anchor passes the gateway gid $GID" 'grep -q "group = $GID" "$W/extra-anchor-rules.txt"'
	chk "anchor blocks inet and inet6" 'grep -q "block return out quick inet all" "$W/extra-anchor-rules.txt" && grep -q "block return out quick inet6 all" "$W/extra-anchor-rules.txt"'
	chk "anchor's lo0 and utun rules are stateless" 'grep -q "on lo0 all no state" "$W/extra-anchor-rules.txt" && grep -q "on utun[0-9]* all no state" "$W/extra-anchor-rules.txt"'
	U=$(route_if $O4)
	chk "the origin routes through a utun ($U)" 'echo "$U" | grep -q "^utun"'
	chk "that utun carries the capture's own address 172.19.0.1 (the route's utun is the capture child's)" 'ifconfig "$U" 2>/dev/null | grep -q "172.19.0.1"'
	CP=$(capture_pid)
	info "capture core pid $CP runs as: $(ps -o uid=,gid=,command= -p "$CP" 2>/dev/null | cut -c1-110)"
	chk "capture core runs with uid 0 and egid $GID" 'ps -o uid=,gid= -p "$CP" | awk "{exit !(\$1==0 && \$2==$GID)}"'
	info "Task 8's TODO (bind the utun to the capture child, not to a time window) is closed in code: readiness requires the new utun to carry 172.19.0.1, which the check above confirms on the utun the route uses; lsof cannot name the unit, so the address is the tie"
	CURL_T=8
	chk "the origin answers through the tunnel" 'origin_ok'
	chk "the origin answers again (fresh connection)" 'origin_ok'
	sleep 1
	chk "traffic reached the proxy: packets to $VM_IP:$SSPORT on the bridge" 'proxy_flow_seen $TA'
	no_leak_after "$TA" "from protection-active to now"

	T1=$(now)
	stop_session
	info "owner stop to a clean network took $(secs_since "$T1") s"
	net_restored_checks
	chk "the journal record is gone after the stop (phase done; the intermediate phases last milliseconds)" '[ ! -e "$STATE_DIR/tun.json" ]'
	tear_down_all
	stop_pcap
	no_leak_after "$TA" "whole run including the stop"
}

# ---- 2. pre-capture TCP connection cut -----------------------------------------------
scenario_precapture() {
	BASELINE="No protection. A host route sends the origin directly out the bridge (route -n add -host $O4 $VM_IP), so a plain connection to $O4:$OPORT works with no tunnel at all, and a long-lived /stream request is opened and carries one byte every half second."
	FAULT="Mode 3 is raised while that connection is open. pf was Disabled, so the connection has no state; the broker's anchor blocks the physical interfaces (design §3, established flows). Outbound packets to the origin after filter-up (the journal's protection-active) must be zero."
	start_pcap
	route -n add -host $O4 "$VM_IP" >/dev/null 2>&1
	CURL_T=6
	chk "baseline: the origin answers directly over the bridge" 'origin_ok'
	as_owner curl -sN -m 150 "http://$O4:$OPORT/stream" >"$W/stream.out" 2>/dev/null &
	sleep 4
	S0=$(wc -c <"$W/stream.out" | tr -d ' ')
	chk "baseline: the long-lived connection carries bytes ($S0 so far)" '[ "$S0" -ge 4 ]'
	bring_up up
	chk "mode 3 session ready" 'session_ready "$W/up.log"'
	TA=$(phase_ts filter-up); : "${TA:=0}"
	chk "protection is active" 'protected_active'
	S1=$(wc -c <"$W/stream.out" | tr -d ' ')
	sleep 10
	S2=$(wc -c <"$W/stream.out" | tr -d ' ')
	sleep 6
	S3=$(wc -c <"$W/stream.out" | tr -d ' ')
	info "stream bytes: before mode 3 $S0, at ready $S1, +10 s $S2, +16 s $S3 (the origin's own data may still arrive, since pf filters outbound only; what matters is the outbound count below)"
	chk "the pre-capture connection stopped carrying new bytes within 10 s of ready" '[ "$S3" = "$S2" ]'
	chk "no outbound packet to the origin after protection-active, on any physical or bridge interface" '[ "$(pkn "$ORIGIN_FILTER" "$TA")" = 0 ]'
	info "outbound origin packets BEFORE protection-active (legitimate, the connection predates it): $(pkn "dst host $O4 and tcp port $OPORT" 0)"
	route -n delete -host $O4 >/dev/null 2>&1
	chk "with the host route removed, the origin answers through the tunnel" 'origin_ok'
	stop_session
	net_restored_checks
	tear_down_all
	stop_pcap
	pk "$ORIGIN_FILTER" "$TA" | head -5 >"$W/extra-leaks.txt"
	no_leak_after "$TA" "after protection-active, whole run"
}

# ---- 3. kill -9 capture, 30 s with no leak, Retry -------------------------------------
scenario_kill_capture() {
	BASELINE="mode 3 active under the stand-in for the interface (tundrive: the same app calls the TUI makes). The origin answers through the tunnel."
	FAULT="kill -9 of the capture core (design §5: blocked, PF kept, gen++, no automatic retry). 30 s of fetches against the origin must all fail with zero outbound packets to it; then Retry (RetryTUN, the TUI's button) raises a new capture with the same session."
	start_pcap
	bring_up tundrive
	ready_checks
	CP=$(capture_pid)
	G0=$(last_gen)
	info "before the fault: capture pid $CP, phase $(last_phase), gen $G0"
	kill -9 "$CP"
	TK=$(now)
	n=0; okc=0
	while perl -e "exit($(now) - $TK < 30 ? 0 : 1)"; do
		CURL_T=1 origin_ok && okc=$((okc + 1))
		n=$((n + 1))
		sleep 1
	done
	info "$n fetch attempts over $(secs_since "$TK") s after the kill: $okc succeeded"
	chk "no fetch succeeded while blocked (fail closed)" '[ "$okc" = 0 ]'
	chk "pf still Enabled and the anchor still blocks after the capture died" 'protected_active'
	chk "the capture core is gone and not restarted automatically" '! pgrep -f "^$CORE run" >/dev/null'
	chk "the system's DNS override stays while blocked (fail closed: lookups fail, they do not leak)" 'dns_overridden'
	chk "the owner's session saw phase blocked" 'grep -q "PHASE phase=blocked" "$W/up.log"'
	G1=$(last_gen)
	chk "generation advanced ($G0 -> $G1)" '[ "$G1" -gt "$G0" ]'
	chk "0 packets to the origin since the kill" '[ "$(pkn "$ORIGIN_FILTER" "$TK")" = 0 ]'
	TR=$(now)
	kill -USR1 "$(owner_pid)"
	chk "Retry returned success" 'wait_for 40 grep -q "RETRY -> <nil>" "$W/up.log"'
	info "Retry answered after $(secs_since "$TR") s"
	CURL_T=8
	chk "after Retry the origin answers again" 'wait_for 30 origin_ok'
	CP2=$(capture_pid)
	chk "a new capture core runs ($CP -> $CP2)" '[ -n "$CP2" ] && [ "$CP2" != "$CP" ]'
	chk "phase is active again (the owner's watcher polls every 500 ms)" 'wait_for 6 phase_is active'
	no_leak_after "$TA" "from protection-active through the kill, the 30 s and the Retry"
	kill -INT "$(owner_pid)"
	chk "owner stop restores the machine" 'wait_for 30 clean_net'
	net_restored_checks
	tear_down_all
	stop_pcap
	no_leak_after "$TA" "whole run"
}

# ---- 4. kill -9 broker, recovery -------------------------------------------------------
scenario_kill_broker() {
	BASELINE="mode 3 active under tundrive, the owner alive. The origin answers through the tunnel."
	FAULT="kill -9 of the broker while the owner is alive. Without launchd (a dev run) the capture core is orphaned and keeps running, so this also exercises the restarted broker's orphan sweep with the real ps output. PF must hold; the restarted broker sees active -> recovering (60 s grace); the owner reconnects with the same session id and capture resumes."
	start_pcap
	bring_up tundrive
	ready_checks
	CP=$(capture_pid); BP=$(broker_pid)
	info "before: broker $BP, capture $CP, phase $(last_phase) gen $(last_gen)"
	kill -9 "$BP"
	sleep 3
	chk "the broker is dead" '! kill -0 "$BP" 2>/dev/null'
	chk "PF holds with no broker: still Enabled and blocking" 'protected_active'
	chk "the system's DNS override stays with no broker" 'dns_overridden'
	info "capture core after the broker's death: $(pgrep -f "^$CORE run" | head -1) (orphaned: nothing here plays launchd)"
	CURL_T=3
	if origin_ok; then info "an origin fetch during the outage SUCCEEDED through the orphaned capture (still inside the filter)"; else info "an origin fetch during the outage failed"; fi
	start_broker 2
	TR=$(now)
	chk "the restarted broker is listening" 'grep -q "listening on" "$W/broker2.log"'
	chk "the restarted broker killed the orphaned capture core $CP (sweep over real ps output)" 'wait_for 15 sh -c "! kill -0 $CP 2>/dev/null"'
	CURL_T=4
	chk "the origin answers again after recovery (owner reconnected, capture resumed)" 'wait_for 90 origin_ok'
	info "restart to first answered fetch: $(secs_since "$TR") s (grace is 60 s)"
	CP2=$(capture_pid)
	chk "a new capture core runs ($CP -> $CP2)" '[ -n "$CP2" ] && [ "$CP2" != "$CP" ]'
	chk "the session survived: no CORE-EXIT and no EVENTS-CLOSED from the owner" '! grep -q -e CORE-EXIT -e EVENTS-CLOSED "$W/up.log"'
	info "owner phases seen: $(grep -o 'PHASE phase=[a-z]* gen=[0-9]*' "$W/up.log" | tr '\n' ';')"
	no_leak_after "$TA" "from protection-active through the outage and the recovery"
	kill -INT "$(owner_pid)"
	chk "owner stop restores the machine" 'wait_for 30 clean_net'
	net_restored_checks
	cp "$W/broker2.log" "$W/extra-broker-restart.txt" 2>/dev/null
	tear_down_all
	stop_pcap
	no_leak_after "$TA" "whole run"
}

# ---- 5. owner death -> network restored ------------------------------------------------
scenario_owner_death() {
	BASELINE="mode 3 active under noctis up --system 3, the broker running. The origin answers through the tunnel."
	FAULT="kill -9 of the owner (noctis up). The broker sees the connection end and restores intentionally (design §5: owner EOF)."
	start_pcap
	bring_up up
	ready_checks
	OP=$(owner_pid)
	info "owner pid $OP, capture pid $(capture_pid)"
	kill -9 "$OP"
	TD=$(now)
	chk "the machine is back to normal within 30 s" 'wait_for 30 clean_net'
	TC=$(now)
	info "owner death to a clean network: $(secs_since "$TD") s"
	net_restored_checks
	info "the owner's session core after kill -9 (an orphan nothing here reaps; noctis recover does): $(pgrep -f "$BIN/sing-box-user" | wc -l | tr -d ' ') process(es)"
	# The VM's own address (a connected subnet, no host route needed): the origin's
	# synthetic address would need a host route, and a rejected ARP clone of it that
	# something on this machine keeps alive on en0 outranks that route on some runs.
	pkill -9 -f "$BIN/sing-box-user" 2>/dev/null
	CURL_T=4
	chk "ordinary network restored: the VM answers directly over the bridge again (the physical path is no longer blocked)" 'wait_for 30 vm_ok'
	info "external reachability after the restore (captive.apple.com, HTTP status): $(CURL_T=6 curl_o -o /dev/null -w '%{http_code}' http://captive.apple.com/hotspot-detect.html)"
	tear_down_all
	stop_pcap
	no_leak_after "$TA" "from protection-active to the restore (later direct packets are the check above, after the machine was restored)" "$ORIGIN_FILTER" "$TC"
}

# ---- 6. recover ---------------------------------------------------------------------------
scenario_recover() {
	BASELINE="mode 3 active under noctis up. The origin answers through the tunnel."
	FAULT="The owner, the broker and the capture core are all kill -9'd at once: the anchor persists and the machine's network is blocked (design §5: broker and owner dead). A fresh broker then starts (60 s grace for a session whose owner is gone) and the user runs \`noctis recover\` while the network is still blocked."
	start_pcap
	bring_up up
	ready_checks
	OP=$(owner_pid); BP=$(broker_pid); CP=$(capture_pid)
	kill -9 "$OP" "$BP" "$CP"
	sleep 3
	chk "nothing is running: no broker, no capture core, no owner" '! kill -0 "$BP" 2>/dev/null && ! kill -0 "$CP" 2>/dev/null && ! kill -0 "$OP" 2>/dev/null'
	chk "the anchor persists with every process dead (the fail-closed state)" 'protected_active'
	chk "so does the system's DNS override (it points at a dead capture, closed; a crash cannot clear it)" 'dns_overridden'
	CURL_T=3
	chk "the network is blocked: the origin does not answer" '! origin_ok'
	as_owner "$BIN/noctis" recover >"$W/extra-recover-no-broker.txt" 2>&1
	RC0=$?
	info "noctis recover with the broker dead (a stale socket remains), network blocked: exit $RC0: $(tr '\n' ' ' <"$W/extra-recover-no-broker.txt" | cut -c1-240)"
	as_owner "$BIN/noctis" doctor >"$W/extra-doctor-no-broker.txt" 2>&1
	chk "noctis doctor with the broker dead and a capture journal on record prints the manual way out (design §5)" 'grep -qF "printf '\''remove State:/Network/Service/NoctisTun/DNS\\n'\'' | sudo scutil; printf '\''show State:/Network/Service/NoctisTun/DNS\\n'\'' | sudo scutil | grep -q '\''No such key'\'' && sudo pfctl -a com.apple/noctis -F all" "$W/extra-doctor-no-broker.txt"'
	start_broker 2
	TR=$(now)
	chk "a fresh broker is listening" 'grep -q "listening on" "$W/broker2.log"'
	chk "the fresh broker holds the filter through its grace (the capture is recovering, not restored)" 'protected_active'
	chk "and keeps the system's DNS override through it (the journal names it; the grace end removes it)" 'dns_overridden'
	as_owner "$BIN/noctis" recover >"$W/extra-recover-output.txt" 2>&1
	RC=$?
	info "noctis recover with the fresh broker in its grace: exit $RC, $(secs_since "$TR") s after the broker started: $(tr '\n' ' ' <"$W/extra-recover-output.txt" | cut -c1-240)"
	chk "noctis recover works with the network blocked and exits 0 (it talks to a local socket)" '[ "$RC" = 0 ]'
	chk "that recover says the capture is waiting out its grace and the network stays blocked until then (it does not shorten the wait: it finishes only a teardown that failed)" 'grep -q "network stays blocked until it does or its grace ends" "$W/extra-recover-output.txt"'
	chk "the machine is restored by the grace end, within 80 s of the broker's start (design §5: restarted broker, grace, restore)" 'wait_for 80 clean_net'
	TC=$(now)
	info "broker start to a clean network: $(secs_since "$TR") s (grace 60 s)"
	net_restored_checks
	chk "a later recover finds nothing to put back" 'as_owner "$BIN/noctis" recover 2>&1 | grep -qi "nothing"'
	cp "$W/broker2.log" "$W/extra-broker-restart.txt" 2>/dev/null
	tear_down_all
	# The no-record path of Recover, with the key really in the store: a journal
	# that was lost leaves nothing to name the entry, and the broker removes its own
	# key at start all the same, before it flushes the anchor.
	rm -f "$STATE_DIR/tun.json"
	printf 'd.init\nd.add ServerAddresses * %s\nd.add SupplementalMatchDomains * ""\nd.add SupplementalMatchOrders # 1\nset %s\n' "$DNS_TARGET" "$DNS_KEY" | scutil
	chk "a stray DNS entry is planted with no journal on record (the key is in the store)" '! dns_key_gone'
	start_broker 3
	chk "a broker that starts with no journal removes the stray DNS entry" 'wait_for 15 dns_key_gone'
	pkill -INT -f "$BIN/noctis-broker" 2>/dev/null
	sleep 1
	stop_pcap
	no_leak_after "$TA" "from protection-active to the restore" "$ORIGIN_FILTER" "$TC"
}

# ---- 7. DNS UDP/TCP not direct ---------------------------------------------------------
name_ok() { curl_o "http://$1:$OPORT/" | grep -q noctis-origin-ok; }
# The residual of the readiness check, stated where the DNS records are read
# (review N4, ADR 0005): the broker takes a new utun for its capture when it carries
# 172.19.0.1/30, MTU 9000 and, with IPv6, fdfe:dcba:9876::1/126. macOS has no
# ownership signal for a utun short of a NetworkExtension, and those are the values
# a stock sing-box tun inbound uses, so one started in the readiness window with
# its default tun config matches the signature. That fails closed: the anchor
# would pass the wrong utun only, so nothing leaves directly, but the session
# still reads Active while nothing works (Healthy sees a utun that exists and
# carries the default route); the owner's remedy is Retry or restore.
n4_note() {
	info "residual (review N4, ADR 0005): readiness recognises the capture by 172.19.0.1/30, MTU 9000 and fdfe:dcba:9876::1/126; a stock sing-box tun inbound started in the readiness window carries the same values and matches. It fails closed (the anchor passes the wrong utun only, so nothing leaves directly), but the session still reads Active while nothing works; the owner's remedy is Retry or restore."
}
dig_o() { as_owner dig +time=3 +tries=1 +short "$@"; }
scenario_dns() {
	BASELINE="mode 3 active under noctis up --system 3. The VM's dnsmasq answers on 1.1.1.1 (the resolver the capture sends non-A/AAAA queries to, through the upstream) for origin.bench.test and nas.lan.test; names and addresses are synthetic."
	FAULT="none: DNS queries over UDP and TCP, to the capture's resolver and to an arbitrary resolver address (203.0.113.53), must be answered by the capture (FakeIP for A/AAAA, the upstream for the rest) and never leave the machine as DNS."
	start_pcap
	bring_up up
	ready_checks
	n4_note
	# A non-A/AAAA query goes capture -> upstream -> the session core, which hijacks
	# DNS itself and resolves through DoH to 1.1.1.1:443. The bench cannot serve a
	# DoH endpoint with a valid certificate for 1.1.1.1, so the answer is EOF; what
	# is proved is the path: the session core's own log names the query, so it
	# arrived through the upstream and was not sent anywhere directly.
	T53=$(now)
	DU=$(as_owner dig +time=3 +tries=1 @1.1.1.1 TXT udp-txt.origin.bench.test 2>&1 | grep -E "^;; (connection|communications|Got|->>)" | head -2 | tr "\n" " ")
	DT=$(as_owner dig +tcp +time=3 +tries=1 @1.1.1.1 TXT tcp-txt.origin.bench.test 2>&1 | grep -E "^;; (connection|communications|Got|->>)" | head -2 | tr "\n" " ")
	info "dig output, UDP: $DU; TCP: $DT"
	chk "UDP TXT query to 1.1.1.1 reached the session core through the upstream (its log names udp-txt.origin.bench.test)" 'wait_for 8 grep -q "udp-txt.origin.bench.test. IN TXT" "$W/up.log"'
	info "TCP TXT query to 1.1.1.1: the capture closed the connection at once (the same DoH failure behind it; the session core logs no line for it): $DT"
	info "the same TXT queries are not answered here (EOF in the session core's log): its resolver is DoH to the real 1.1.1.1, which the host-only bench cannot stand in for"
	GWIP=$(route -n get default 2>/dev/null | awk '/gateway:/{print $2}')
	if [ -n "$GWIP" ]; then
		if dig_o @"$GWIP" A example.com | grep -Eq "^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$"; then info "DNS to the LAN router $GWIP (on the connected subnet) was answered"; else
			info "DNS to the LAN router $GWIP (on the connected subnet) is not answered: it is not one of this machine's configured resolvers ($(scutil --dns | awk '/nameserver\[0\]/{print $3; exit}') first), so the capture does not route it, and pf blocks a direct query to it. A resolver that IS configured is routed into the capture; the dns-router scenario proves that with a resolver on the bench's connected subnet."
		fi
	fi
	NAME="t$(date +%s).origin.bench.test"
	CURL_T=10
	# The capture's own resolver first, so a slow first lookup below can be told
	# apart from a slow capture (review N2).
	TH=$(now)
	as_owner dig +short +time=3 +tries=1 @203.0.113.53 A "h$NAME" >/dev/null 2>&1
	info "the capture's own resolver answered a fresh name in $(secs_since "$TH") s"
	TN=$(now)
	CURL_T=5
	chk "by name through the system resolver: the first lookup of the session, curl http://$NAME:$OPORT/, answers (curl waits at most 5 s; the time is reported below; a fresh name each run)" 'name_ok "$NAME"'
	info "the first lookup by name of the session took $(secs_since "$TN") s (a stall of about 20 s was measured only after a DNS configuration change and then a HUP of mDNSResponder, both issued before the start; mDNSResponder's own, see docs/validation/2026-11-04-darwin-arm64-n2-first-lookup-stall.md; the scripts no longer HUP after changing DNS servers)"
	FAKE1=$(as_owner dscacheutil -q host -a name "$NAME" 2>/dev/null | awk '/ip_address/{print $2; exit}')
	info "the system resolver gave $NAME -> $FAKE1; the capture's answer for it carries: $(as_owner dig +noall +answer @203.0.113.53 A "$NAME" | awk '{print "ttl " $2}' | head -1)"
	# A second mode-3 session: the first one's fake addresses may still sit in
	# mDNSResponder's cache, and the new capture knows nothing of them.
	TSTOP1=$(now)
	stop_session
	net_restored_checks
	cp "$W/up.log" "$W/up-session1.log"
	TL=$(now)
	as_owner dscacheutil -q host -a name apple.com >/dev/null 2>&1
	info "the first name lookup after the teardown (the resolver cache was flushed with a HUP) took $(secs_since "$TL") s"
	tear_down_all
	bring_up up
	chk "second session ready" 'session_ready "$W/up.log"'
	TA2=$(phase_ts filter-up); : "${TA2:=0}"
	CURL_T=10
	FAKE2=$(as_owner dscacheutil -q host -a name "$NAME" 2>/dev/null | awk '/ip_address/{print $2; exit}')
	FRESH=$(as_owner dig +short @203.0.113.53 A "$NAME" | head -1)
	info "second session: system resolver says $NAME -> $FAKE2; the new capture's own answer is $FRESH"
	if curl_o "http://$NAME:$OPORT/" | grep -q noctis-origin-ok; then
		pass "second session: the same name still fetches by name (system resolver gave $FAKE2, the capture's current mapping is $FRESH)"
	else
		fail "second session: curl by name FAILS: the system resolver returned $FAKE2 from its cache, while the new capture maps $NAME to $FRESH; a fake address from the previous capture is dead"
		dscacheutil -flushcache >/dev/null 2>&1
		sleep 1
		if curl_o "http://$NAME:$OPORT/" | grep -q noctis-origin-ok; then info "after dscacheutil -flushcache alone the same fetch works"; else
			info "dscacheutil -flushcache alone does not help"
			killall -HUP mDNSResponder >/dev/null 2>&1
			sleep 1
			if curl_o "http://$NAME:$OPORT/" | grep -q noctis-origin-ok; then info "after killall -HUP mDNSResponder the same fetch works: the stale FakeIP in mDNSResponder's cache is the cause"; else info "even after both flushes the fetch fails"; fi
		fi

	fi
	# Real lookups inside session 2's protected window, which is held open for at
	# least 12 s so a zero count over it means something (review N5).
	while perl -e "exit($(now) - $TA2 < 12 ? 0 : 1)"; do
		CURL_T=3 curl_o -o /dev/null "http://w$(date +%s).origin.bench.test:$OPORT/"
		as_owner dscacheutil -q host -a name "x$(date +%s).origin.bench.test" >/dev/null 2>&1
		as_owner dig +short +time=2 +tries=1 @203.0.113.53 A "y$(date +%s).origin.bench.test" >/dev/null 2>&1
		sleep 1
	done
	sleep 1
	TSTOP2=$(now)
	stop_session
	stop_pcap
	# Leak checks on the capture: plaintext of the synthetic names on any physical or bridge interface.
	n=0
	for f in "$W"/pcap-*.pcap; do
		[ -e "$f" ] || continue
		c=$(tcpdump -nr "$f" -A "not src host $VM_IP" 2>/dev/null | grep -ac -e 'bench\.test' -e 'lan\.test')
		[ "$c" -gt 0 ] && { echo "== $f"; tcpdump -nr "$f" -tt -A "not src host $VM_IP" 2>/dev/null | grep -a -B3 -e 'bench\.test' -e 'lan\.test' | head -30; } >>"$W/extra-name-plaintext.txt"
		n=$((n + c))
	done
	chk "no plaintext of the queried names (origin.bench.test, nas.lan.test) sent by the Mac on any physical or bridge interface (the VM's own lookups are not the Mac's)" '[ "$n" = 0 ]'
	DNSF="(dst host 1.1.1.1 or dst host 203.0.113.53 or dst host $O4) and dst port 53"
	chk "no outbound DNS packet (port 53) to the resolvers asked ($O4, 203.0.113.53, 1.1.1.1) while protected (both sessions)" '[ "$(pkn "$DNSF" "$TA" "$TSTOP1")" = 0 ] && [ "$(pkn "$DNSF" "$TA2" "$TSTOP2")" = 0 ]'
	# Every port-53 packet the Mac sent on a physical or bridge interface while
	# protected, to ANY resolver (the router and the DHCP resolvers included), is
	# zero: the VM's own lookups against the vmnet gateway are not the Mac's.
	ANY53="dst port 53 and not src host $VM_IP"
	pk "$ANY53" "$TA" "$TSTOP1" >"$W/extra-port53-session1.txt"
	pk "$ANY53" "$TA2" "$TSTOP2" >"$W/extra-port53-session2.txt"
	chk "0 port-53 packets from the Mac to any resolver while protected: session 1 [$TA, $TSTOP1]" '[ "$(pkn "$ANY53" "$TA" "$TSTOP1")" = 0 ]'
	chk "0 port-53 packets from the Mac to any resolver while protected: session 2 [$TA2, $TSTOP2]" '[ "$(pkn "$ANY53" "$TA2" "$TSTOP2")" = 0 ]'
	info "port-53 packets the Mac sent in the unprotected gap between the sessions (ordinary applications resolving normally, and the post-teardown cache flush): $(pkn "$ANY53" "$TSTOP1" "$TA2")"
	no_leak_after "$TA" "origin, both sessions (nothing is sent to it directly, even in the gap)"
	net_restored_checks
	tear_down_all
}

# ---- 7b. a resolver on the connected subnet (review C1) ----------------------------------
scenario_dns_router() {
	BASELINE="A DNS server (the VM's dnsmasq) answers on a second address of the VM's host-only network, ${VM_IP%.*}.200, which is on the Mac's connected bridge subnet exactly as a home router is. The Mac's DNS servers for its network service are set to it (networksetup -setdnsservers), so mDNSResponder asks it. With mode 3 off, the name resolves directly and the queries to it are visible on the bridge (the control)."
	FAULT="mode 3 with that resolver configured. Its address is more specific than nothing in the capture's routes unless the broker adds it: the broker reads the resolver list itself (scutil --dns) and routes the address into the capture, so the query lands in the DNS hijack. Zero packets may go directly to the resolver, and the name must still resolve and fetch through the proxy."
	RES=${VM_IP%.*}.200
	SVC=$(networksetup -listallhardwareports | awk '/^Hardware Port:/{sub(/^Hardware Port: /,""); p=$0} /^Device: en0$/{print p; exit}')
	chk "the network service of en0 was found ($SVC)" '[ -n "$SVC" ]'
	networksetup -getdnsservers "$SVC" 2>&1 | grep -E '^[0-9a-fA-F:.]+$' >"$STATE/dns-original"
	echo "$SVC" >"$STATE/dns-service"   # arms restore_dns, in the safety net and the cleanup alike
	info "the DNS servers of $SVC before the scenario: $(tr '\n' ' ' <"$STATE/dns-original")(empty means none set)"
	ssh_vm "sudo ip addr add $RES/24 dev eth0" >/dev/null
	chk "the VM answers DNS on $RES" 'dig_o @"$RES" A origin.bench.test | grep -q "^203.0.113.10$"'
	start_pcap
	networksetup -setdnsservers "$SVC" "$RES"
	sleep 1
	chk "the system resolver list now names $RES first" 'scutil --dns | grep -q "nameserver\[0\] : $RES"'
	NAME="t$(date +%s).origin.bench.test"
	T0=$(now)
	CURL_T=6
	chk "control, mode 3 off: the system resolver resolves $NAME through $RES to the origin's address" 'as_owner dscacheutil -q host -a name "$NAME" 2>/dev/null | grep -q "ip_address: 203.0.113.10"'
	sleep 2
	chk "control, mode 3 off: the pcap sees the Mac's query packets to $RES:53 on the bridge (the sensor works)" '[ "$(pkn "dst host $RES and dst port 53" $T0)" -gt 0 ]'
	chk "$RES is on the connected subnet: its route goes through $(route_if $VM_IP)" '[ "$(route_if $RES)" = "$(route_if $VM_IP)" ]'

	bring_up up
	ready_checks
	n4_note
	chk "the broker read the resolver and routed it into the capture: the route to $RES goes through a utun ($(route_if $RES))" 'route_if "$RES" | grep -q "^utun"'
	DR=$(as_owner dig +short +time=3 +tries=1 @"$RES" A "$NAME" | head -1)
	chk "a query to $RES is answered by the capture's DNS hijack (FakeIP, not the origin's real address): $DR" 'echo "$DR" | grep -q "^198\.1[89]\."'
	NAME2="u$(date +%s).origin.bench.test"
	CURL_T=10
	chk "by name through the system resolver (configured to $RES): curl http://$NAME2:$OPORT/ answers" 'curl_o http://$NAME2:$OPORT/ | grep -q noctis-origin-ok'
	sleep 2
	TSTOP=$(now)
	pk "dst host $RES" "$TA" "$TSTOP" >"$W/extra-packets-to-resolver.txt"
	chk "0 packets to the resolver $RES on any physical or bridge interface while protected [$TA, $TSTOP]" '[ "$(pkn "dst host $RES" "$TA" "$TSTOP")" = 0 ]'
	chk "0 port-53 packets from the Mac to any resolver while protected" '[ "$(pkn "dst port 53 and not src host $VM_IP" "$TA" "$TSTOP")" = 0 ]'
	chk "traffic reached the proxy through the gateway: packets to $VM_IP:$SSPORT" 'proxy_flow_seen $TA'
	stop_session
	net_restored_checks
	restore_dns
	chk "the original DNS servers were put back: $(networksetup -getdnsservers "$SVC" 2>&1 | tr '\n' ' ')" 'if [ -s "$STATE/dns-original" ]; then [ "$(networksetup -getdnsservers "$SVC" | tr "\n" " ")" = "$(tr "\n" " " <"$STATE/dns-original")" ]; else networksetup -getdnsservers "$SVC" | grep -q "any DNS Servers"; fi'
	ssh_vm "sudo ip addr del $RES/24 dev eth0" >/dev/null
	tear_down_all
	stop_pcap
}

# ---- 7c. the router is both the default gateway and the resolver (review N1) -----------------
# The default home network, on this machine's real network: the resolver is set to
# the Mac's actual default gateway, which therefore gets a host route into the
# capture, and the gateway's direct dial (scoped to the physical interface) has to
# keep reaching the internet through that very gateway. (A bench VM cannot be that
# router: the VM sits on a bridge, and macOS keeps a scoped on-link default for en0
# that wins the lookup for anything beyond the VM and cannot be deleted with
# route(8), so changing the Mac's default route to the VM broke the lookup and
# stranded the machine; see the report.)
# scoped_dns_o ADDR IFACE: as the owner (not the gateway's group), sends one DNS
# query for example.com to ADDR:53 from a socket bound to IFACE (IP_BOUND_IF, the
# way scoped lookups are made) and prints "answered ADDRESS" or "unanswered" after
# 3 s. With mode 3 on, an answer may come from the capture's hijack (a fake address
# in 198.18.0.0/15) if the kernel sends the query into the utun: that is not a
# direct query and is not a leak; one from the router itself would be.
scoped_dns_not_direct() {
	local r; r=$(scoped_dns_o "$1" "$2"); info "scoped query to $1:53 on $2 while protected: $r"
	case "$r" in unanswered | "answered 198.18."* | "answered 198.19."*) return 0 ;; esac
	return 1
}
scoped_dns_o() {
	as_owner python3 - "$1" "$2" <<'PY'
import socket, struct, sys
addr, iface = sys.argv[1], sys.argv[2]
q = struct.pack(">HHHHHH", 0x4e43, 0x0100, 1, 0, 0, 0) + b"\x07example\x03com\x00" + struct.pack(">HH", 1, 1)
s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
s.setsockopt(socket.IPPROTO_IP, 25, socket.if_nametoindex(iface))  # IP_BOUND_IF
s.settimeout(3)
try:
    s.sendto(q, (addr, 53))
    d, _ = s.recvfrom(1500)
    # The last four bytes of a one-address answer are its A record.
    print("answered %s" % socket.inet_ntoa(d[-4:]) if d[:2] == q[:2] else "unanswered")
except Exception:
    print("unanswered")
PY
}
gw_creds() {
	python3 - "$STATE_DIR/capture/capture.json" <<'PY'
import json, sys
d = json.load(open(sys.argv[1]))
g = [i for i in d["inbounds"] if i["tag"] == "gateway-in"][0]
print("%s:%s@127.0.0.1:%s" % (g["users"][0]["username"], g["users"][0]["password"], g["listen_port"]))
PY
}
# Three runs of the same scenario (final fix wave): the default (the resolver list
# is set to the gateway, respect-rules), -dhcp (the manual DNS servers of the
# service are cleared so DHCP's own list, which names the router, is the system's:
# the router's ARP entry has been there for a long while when the capture starts,
# review I1) and -bypass (lan=bypass, review m4).
scenario_router_gw_dns() { GWDNS=set GWLAN=respect-rules gw_dns_run; }
scenario_router_gw_dns_dhcp() { GWDNS=dhcp GWLAN=respect-rules gw_dns_run; }
scenario_router_gw_dns_bypass() { GWDNS=set GWLAN=bypass gw_dns_run; }
# The system's DNS configuration as scutil --dns prints it, less the one field
# that legitimately differs between two snapshots of an unchanged configuration:
# `reach` (the reachability flags of a resolver follow the link's state and its
# scoping, which a capture session may move without the configuration changing).
# Everything else (every resolver's domain, search list, nameservers, interface,
# options, flags, order, timeout) has to be the same.
dns_snapshot() { scutil --dns | grep -v '^ *reach *:'; }
gw_dns_run() {
	GW=$(route -n get default | awk '/gateway:/{print $2}')
	IFACE=$(route_if default)
	as_owner "$BIN/noctis" config set tun.lanPolicy "$GWLAN" >/dev/null 2>&1
	if [ "$GWDNS" = dhcp ]; then
		BASELINE="The Mac's real default gateway $GW (on $IFACE) is a resolver by DHCP: the manual DNS servers of its network service are cleared (recorded, restored by the safety net) so the list DHCP gave ($(ipconfig getpacket "$IFACE" | awk -F'[{}]' '/domain_name_server/{print $2}')) is the system's, and nothing is changed after that: the router's ARP entry is there when the capture starts. tun.lanPolicy=$GWLAN. Control, mode 3 off: the gateway answers DNS and the Mac's query packets to $GW:53 are seen on $IFACE."
	else
		BASELINE="The Mac's real default gateway $GW (on $IFACE) is also made its resolver: the DNS servers of its network service are set to $GW (the original list is recorded and restored by the safety net). tun.lanPolicy=$GWLAN. Control, mode 3 off: the gateway answers DNS and the Mac's query packets to $GW:53 are seen on $IFACE."
	fi
	FAULT="mode 3 with the default gateway's own address routed into the capture as the resolver. The gateway's direct dial must still reach the internet through the default gateway (a connection from the gateway's SOCKS to a real address answers, and its packets are seen on $IFACE), DNS must be answered by the capture's hijack, connections through the proxy must work, and no packet may go directly to the origin or to port 53."
	SVC=$(networksetup -listallhardwareports | awk '/^Hardware Port:/{sub(/^Hardware Port: /,""); p=$0} /^Device: en0$/{print p; exit}')
	chk "the network service of en0 was found ($SVC) and the default gateway is $GW" '[ -n "$SVC" ] && [ -n "$GW" ]'
	networksetup -getdnsservers "$SVC" 2>&1 | grep -E '^[0-9a-fA-F:.]+$' >"$STATE/dns-original"
	echo "$SVC" >"$STATE/dns-service"
	netstat -rn -f inet | awk '$1=="default"' >"$STATE/orig-default-listing"
	info "default gateway $GW; original DNS servers of $SVC: $(tr '\n' ' ' <"$STATE/dns-original")"
	start_pcap
	if [ "$GWDNS" = dhcp ]; then
		networksetup -setdnsservers "$SVC" Empty
		# Long enough for the resolver reconfiguration (and the first-lookup stall
		# that follows one, N2 ledger) to be over before anything is measured.
		sleep 20
		# The DHCP-mode configuration, taken with the manual servers cleared and before
		# the session starts; compared after the stop, before restore_dns puts the
		# manual list back (which would hide a configuration the broker left changed).
		dns_snapshot >"$STATE/dns-dhcp-before"
		chk "the system resolver list is DHCP's and names $GW" 'scutil --dns | awk "/^resolver #1/{f=1} /^resolver #2/{f=0} f" | grep -q "nameserver\[[0-9]\] : $GW"'
		info "system resolvers now: $(scutil --dns | awk '/^resolver #1/{f=1} /^resolver #2/{f=0} f && /nameserver\[/{printf "%s ", $3}')"
		# Whether the system resolver itself is slow after the change, with no capture
		# involved (the N2 ledger's trigger is a DNS change; this tells the two apart).
		TL=$(now)
		dscacheutil -q host -a name "www.apple.com" >/dev/null 2>&1
		info "a system lookup before the start, mode 3 off, took $(secs_since "$TL") s"
	else
		networksetup -setdnsservers "$SVC" "$GW"
		sleep 1
		chk "the system resolver list names $GW first" 'scutil --dns | grep -q "nameserver\[0\] : $GW"'
	fi
	T0=$(now)
	chk "control, mode 3 off: the gateway answers DNS for a real name" 'dig_o @"$GW" A example.com | grep -Eq "^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$"'
	sleep 2
	chk "control, mode 3 off: the pcap sees the Mac's query packets to $GW:53 on $IFACE (the sensor works)" '[ "$(pkn "dst host $GW and dst port 53" $T0)" -gt 0 ]'
	chk "control, mode 3 off: a DNS query to $GW:53 bound to $IFACE (as the system resolver's scoped lookups are) is answered" 'scoped_dns_o "$GW" "$IFACE" | grep -q answered'
	# The condition of review I1: the router has just been talked to, so the kernel
	# holds its neighbour entry (LLINFO), which a scoped lookup reports with the
	# same destination and interface as a route. The capture starts with it there.
	ping -c1 -t2 "$GW" >/dev/null 2>&1
	chk "the router's ARP entry is there when the capture starts (the scoped lookup of $GW answers LLINFO)" 'route -n get -ifscope "$IFACE" "$GW" | grep -q "flags:.*LLINFO"'
	route -n get -ifscope "$IFACE" "$GW" >"$W/extra-arp-before.txt" 2>&1
	TB=$(now)

	bring_up up
	ready_checks
	info "route to $GW while protected: $(route_if "$GW") (gateway $(route -n get "$GW" | awk '/gateway:/{print $2}'))"
	# The mechanism: the broker's route for the gateway, scoped to the physical
	# interface, exists while the capture runs (netstat prints it as `GW/32 link#N
	# UCSI enX !`). Without it the gateway's own dial would fail, which is the proof
	# above; this check says it is the pin that carried it.
	scoped_gw_route() { netstat -rn -f inet | awk -v g="$GW/32" -v i="$IFACE" '$1==g && $NF=="!" && $(NF-1)==i{f=1} END{exit f?0:1}'; }
	chk "the scoped route for $GW ($GW/32 on $IFACE, ifscope) exists while protected" 'scoped_gw_route'
	chk "the capture's own host route for $GW is still the one unscoped lookups find (it goes through a utun)" 'route_if "$GW" | grep -q "^utun"'
	chk "the default route is untouched (still via $GW on $IFACE)" '[ "$(route -n get default | awk "/gateway:/{print \$2}")" = "$GW" ] && [ "$(route_if default)" = "$IFACE" ]'
	DR=$(as_owner dig +short +time=3 +tries=1 @"$GW" A "t$(date +%s).origin.bench.test" | head -1)
	chk "DNS asked of the gateway is answered by the capture's hijack (a fake address): $DR" 'echo "$DR" | grep -q "^198\.1[89]\."'
	CRED=$(gw_creds)
	TG=$(now)
	GWCODE=$(as_owner curl -s -m 8 -o /dev/null -w '%{http_code}' --socks5 "$CRED" http://1.1.1.1/)
	info "the gateway's direct dial to 1.1.1.1:80 answered http $GWCODE"
	chk "the gateway's direct dial still goes out through the default gateway (a real address answers through the SOCKS gateway)" 'echo "$GWCODE" | grep -Eq "^(200|301|302)$"'
	sleep 2
	chk "its packets were seen on $IFACE itself (the legitimate path of gid 380; counted on $IFACE alone, not on every tap)" '[ "$(pk "dst host 1.1.1.1 and dst port 80" $TG | grep -c "^$IFACE: ")" -gt 0 ]'
	NAME2="u$(date +%s).origin.bench.test"
	CURL_T=6
	TN=$(now)
	chk "by name through the system resolver (the gateway): curl http://$NAME2:$OPORT/ answers through the proxy (within 30 s)" 'wait_for 30 name_ok "$NAME2"'
	info "the first lookup by name of the session answered after $(secs_since "$TN") s (the wait allows 30 s, so a stall of mDNSResponder's would show here; docs/validation/2026-11-04-darwin-arm64-n2-first-lookup-stall.md)"
	if ! name_ok "$NAME2"; then
		# What the stalled lookup looks like from each side (diagnosis for the dhcp variant).
		for R in $(scutil --dns | awk '/^resolver #1/{f=1} /^resolver #2/{f=0} f && /nameserver\[/{print $3}' | sort -u); do
			TD=$(now)
			DA=$(as_owner dig +time=3 +tries=1 +short @"$R" A "$NAME2" | head -1)
			info "dig @$R $NAME2 -> '$DA' in $(secs_since "$TD") s; route to $R: $(route_if "$R")"
		done
		TD=$(now)
		DS=$(dscacheutil -q host -a name "$NAME2" 2>&1 | tr '\n' ' ')
		info "dscacheutil of $NAME2 -> '$DS' in $(secs_since "$TD") s"
		info "scutil --dns while stalled: $(scutil --dns | awk '/^resolver #1/{f=1} /^resolver #2/{f=0} f' | tr -s ' \n' ' ')"
		info "scoped resolvers: $(scutil --dns | grep -B1 -A8 'if_index' | tr -s ' \n' ' ' | cut -c1-400)"
	fi
	chk "the origin answers through the tunnel, again" 'origin_ok'
	# A query bound to the physical interface ignores the utun route, as the system
	# resolver's scoped lookups do, and the pin gives it a path to the router. Under
	# either policy pf must stop it (bypass: the DNS blocks ahead of the LAN passes,
	# review m4); the control above showed it is answered with mode 3 off.
	chk "a DNS query to $GW:53 bound to $IFACE, as a non-gateway process, is not answered by the router while protected (unanswered, or answered by the hijack)" 'scoped_dns_not_direct "$GW" "$IFACE"'
	sleep 3
	TSTOP=$(now)
	chk "traffic reached the proxy through the gateway: packets to $VM_IP:$SSPORT" 'proxy_flow_seen $TA'
	chk "0 packets to the origin on any physical or bridge interface while protected" '[ "$(pkn "$ORIGIN_FILTER" "$TA" "$TSTOP")" = 0 ]'
	chk "0 port-53 or port-853 packets from the Mac to any resolver, the gateway $GW included, leave directly while protected (tun.lanPolicy=$GWLAN)" '[ "$(pkn "(dst port 53 or dst port 853) and not src host $VM_IP" "$TA" "$TSTOP")" = 0 ]'
	stop_session
	if [ "$GWDNS" = dhcp ]; then
		dns_snapshot >"$W/dns-dhcp-after"
		diff "$STATE/dns-dhcp-before" "$W/dns-dhcp-after" >"$W/dns-dhcp-diff.txt" 2>&1
		chk "the DHCP-mode DNS configuration after the stop is identical to the one before the start (scutil --dns, the manual servers still cleared; only the reach flags are left out)" '[ ! -s "$W/dns-dhcp-diff.txt" ]'
	fi
	net_restored_checks
	restore_dns
	chk "the scoped route for $GW is gone after the restore (the broker removed what it added)" '! scoped_gw_route'
	chk "no route for $GW/32 is left at all (the listing has none)" '! netstat -rn -f inet | awk -v g="$GW/32" "\$1==g{f=1} END{exit f?0:1}"'
	netstat -rn -f inet | awk '$1=="default"' >"$W/default-listing-after"
	chk "the default route is unchanged (the same 'default' lines of netstat -rn as before)" 'cmp -s "$STATE/orig-default-listing" "$W/default-listing-after"'
	chk "the original DNS servers were put back" 'if [ -s "$STATE/dns-original" ]; then [ "$(networksetup -getdnsservers "$SVC" | tr "\n" " ")" = "$(tr "\n" " " <"$STATE/dns-original")" ]; else networksetup -getdnsservers "$SVC" | grep -q "any DNS Servers"; fi'
	tear_down_all
	stop_pcap
}

# ---- 8. IPv6 proxy / block --------------------------------------------------------------
# A v6 host route to the origin through the VM's link-local address gives IPv6 a
# real way out that pf has to stop (this Mac has no v6 default route on en0, so
# without it a v6 "leak" check could not fail: review I1).
v6_route_add() { route -n add -inet6 -host $O6 "$VM_LL%$VM_BR" >/dev/null 2>&1; }
v6_route_del() { route -n delete -inet6 -host $O6 >/dev/null 2>&1; }
scenario_ipv6() {
	BASELINE="No mode 3. A v6 host route sends the origin's synthetic v6 address ($O6) directly out the bridge to the VM's link-local address, so a v6 connection works with no tunnel at all and its packets are visible on the bridge: the control that lets the checks below fail."
	FAULT="mode 3 with tun.ipv6Policy=proxy, then block, each with that direct v6 route in place: the filter must stop the direct route (pf's block inet6), the proxy session must still carry v6 through the tunnel once the route is gone, and the block session must fail v6 fast. The control packet must be seen with mode 3 off and not with it on."
	VM_BR=$(route_if $VM_IP)
	VM_LL=$(ssh_vm "ip -6 -o addr show dev eth0 scope link | awk '{print \$4}' | cut -d/ -f1 | head -1")
	chk "the VM's link-local address was read ($VM_LL on $VM_BR)" '[ -n "$VM_LL" ] && [ -n "$VM_BR" ]'
	start_pcap
	as_owner "$BIN/noctis" config set tun.ipv6Policy proxy >/dev/null 2>&1
	v6_route_add
	T0=$(now)
	CURL_T=4
	chk "control, mode 3 off: the v6 origin answers directly over the bridge" 'v6_ok'
	sleep 2
	chk "control, mode 3 off: the pcap sees the v6 packets to the origin (the v6 sensor works)" '[ "$(pkn "dst host $O6" $T0)" -gt 0 ]'
	v6_route_del

	bring_up up
	ready_checks
	TA1=$TA
	chk "ipv6=proxy: the capture's utun has the v6 address" 'ifconfig "$(route_if $O4)" | grep -q "fdfe:dcba:9876::1"'
	v6_route_add
	chk "ipv6=proxy: the direct v6 host route still goes via the bridge ($VM_BR) while mode 3 is active (sing-box did not take it)" '[ "$(route_if -inet6 $O6)" = "$VM_BR" ]'
	CURL_T=4
	chk "ipv6=proxy, direct v6 route present: the direct attempt is blocked by pf (the leak path is real, and shut)" '! v6_ok'
	sleep 2
	chk "ipv6=proxy: the control packets are NOT seen with mode 3 on (0 v6 packets to the origin on a physical or bridge interface)" '[ "$(pkn "dst host $O6" "$TA1")" = 0 ]'
	v6_route_del
	CURL_T=8
	chk "ipv6=proxy, route removed: the v6 origin answers through the tunnel" 'v6_ok'
	sleep 2
	chk "ipv6=proxy: still 0 v6 packets to the origin on a physical or bridge interface" '[ "$(pkn "dst host $O6" "$TA1")" = 0 ]'
	stop_session
	net_restored_checks
	tear_down_all

	as_owner "$BIN/noctis" config set tun.ipv6Policy block >/dev/null 2>&1
	bring_up up
	ready_checks
	TA2=$TA
	chk "ipv6=block: the capture's utun has no v6 address" '! ifconfig "$(route_if $O4)" | grep -q "fdfe:dcba:9876::1"'
	v6_route_add
	chk "ipv6=block: the direct v6 host route still goes via the bridge ($VM_BR) while mode 3 is active" '[ "$(route_if -inet6 $O6)" = "$VM_BR" ]'
	T6=$(now)
	CURL_T=8
	v6_ok; R6=$?
	E6=$(secs_since "$T6")
	chk "ipv6=block, direct v6 route present: the direct v6 connection fails ($E6 s; pf drops it, and unlike IPv4's block return, IPv6's gives the application no reset, so it waits out its timeout)" '[ "$R6" != 0 ]'
	sleep 2
	chk "ipv6=block: 0 v6 packets to the origin on a physical or bridge interface" '[ "$(pkn "dst host $O6" "$TA2")" = 0 ]'
	v6_route_del
	CURL_T=8
	T6=$(now)
	v6_ok; R6=$?
	E6=$(secs_since "$T6")
	chk "ipv6=block, route removed (the ordinary case, no v6 path at all): v6 fails ($E6 s)" '[ "$R6" != 0 ]'
	chk "ipv6=block, route removed: it fails fast (under 4 s), as design §3 says apps do" 'perl -e "exit($E6 < 4 ? 0 : 1)"'
	chk "ipv6=block: IPv4 still works" 'origin_ok'
	stop_session
	net_restored_checks
	tear_down_all
	stop_pcap
	as_owner "$BIN/noctis" config set tun.ipv6Policy proxy >/dev/null 2>&1
	no_leak_after "$TA1" "origin, both sessions (the control above shows the sensor sees v6 when it leaks)" "dst host $O6"
}

# ---- 9. LAN respect / bypass --------------------------------------------------------------
scenario_lan() {
	BASELINE="mode 3 active with tun.lanPolicy=respect-rules. $LANIP stands for a LAN host that only the VM knows (10.99.99.10 on its loopback, RFC1918); $VM_IP is the VM's real address on the connected bridge subnet."
	FAULT="none: with respect-rules the LAN address goes through the proxy (route rules decide) and the connected-subnet address stays blocked by pf; with bypass the connected subnet and RFC1918 destinations leave directly, which is the policy's meaning."
	start_pcap
	chk "control, mode 3 off: the VM answers DNS at $VM_IP:53, so an unanswered query under bypass is the filter's doing" 'dig_o @"$VM_IP" A origin.bench.test | grep -q "^203.0.113.10$"'
	as_owner "$BIN/noctis" config set tun.lanPolicy respect-rules >/dev/null 2>&1
	bring_up up
	ready_checks
	TA1=$TA
	chk "respect-rules: $LANIP (RFC1918, not on a connected subnet) answers through the tunnel" 'lan_ok'
	chk "respect-rules: no packet to $LANIP on a physical interface" '[ "$(pkn "dst host $LANIP" "$TA")" = 0 ]'
	CURL_T=4
	chk "respect-rules: $VM_IP (connected bridge subnet, which the route table keeps off the utun) is blocked by pf, not reachable" '! vm_ok'
	chk "respect-rules: no packet to $VM_IP:$OPORT on the bridge" '[ "$(pkn "dst host $VM_IP and dst port $OPORT" "$TA")" = 0 ]'
	stop_session
	net_restored_checks
	tear_down_all

	as_owner "$BIN/noctis" config set tun.lanPolicy bypass >/dev/null 2>&1
	bring_up up
	ready_checks
	TA2=$(phase_ts filter-up); : "${TA2:=0}"
	anchor_rules >"$W/extra-anchor-bypass.txt"
	chk "bypass: the anchor passes RFC1918" 'grep -q "10.0.0.0/8" "$W/extra-anchor-bypass.txt"'
	CURL_T=6
	chk "bypass: $VM_IP:$OPORT (connected subnet) answers directly" 'vm_ok'
	sleep 2 # tcpdump hands packets to the file in batches
	chk "bypass: the direct packets to $VM_IP:$OPORT are visible on the bridge (the policy's meaning)" '[ "$(pkn "dst host $VM_IP and dst port $OPORT" "$TA2")" -gt 0 ]'
	# Bypass passes every RFC1918 destination for every process, and a DNS query
	# to a LAN resolver must still not leave in clear (review R1): the anchor
	# blocks port 53 and 853 ahead of the LAN passes. $VM_IP answers DNS (dnsmasq)
	# and is on the connected subnet, so it stands for the router.
	chk "bypass: the anchor blocks clear DNS (port 53 and 853, tcp and udp) ahead of the LAN passes" '[ "$(grep -c "^block return out quick proto .* port = \(53\|853\)$" "$W/extra-anchor-bypass.txt")" = 4 ] && [ "$(grep -n "port = 53$" "$W/extra-anchor-bypass.txt" | head -1 | cut -d: -f1)" -lt "$(grep -n "to 10.0.0.0/8" "$W/extra-anchor-bypass.txt" | head -1 | cut -d: -f1)" ]'
	TD=$(now)
	DQ=$(dig_o @"$VM_IP" A origin.bench.test | grep -E "^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$" | head -1)
	chk "bypass: a DNS query to the LAN resolver $VM_IP is not answered (blocked, though bypass passes the rest of the subnet)" '[ -z "$DQ" ]'
	sleep 2
	chk "bypass: no port-53 packet to $VM_IP left on the bridge" '[ "$(pkn "dst host $VM_IP and dst port 53" "$TD")" = 0 ]'
	CURL_T=3
	lan_ok; RB=$?
	info "bypass: $LANIP:$OPORT fetch rc=$RB (it leaves outside the tunnel toward the router, where nothing answers)"
	sleep 2 # tcpdump hands packets to the file in batches
	chk "bypass: the SYN to $LANIP:$OPORT left on a physical interface, not through the tunnel" '[ "$(pkn "dst host $LANIP and dst port $OPORT" "$TA2")" -gt 0 ]'
	CURL_T=8
	if curl_o "http://nas.lan.test:$OPORT/" | grep -q noctis-origin-ok; then
		info "bypass: a LAN NAME (nas.lan.test -> $LANIP) is fetched through the proxy, not directly: FakeIP hands the app a fake address, so bypass cannot see that it is a LAN name (the fail-safe Task 5 recorded)"
	else
		info "bypass: a LAN NAME (nas.lan.test) did not fetch"
	fi
	stop_session
	net_restored_checks
	tear_down_all
	stop_pcap
	as_owner "$BIN/noctis" config set tun.lanPolicy respect-rules >/dev/null 2>&1
	no_leak_after "$TA1" "the public origin $O4 and $O6, both sessions, whole run" "dst host $O4 or dst host $O6"
}

# ---- 10/11. browser cores via the gateway ---------------------------------------------
write_core_configs() {
	cat >"$W/cfg-sing-box.json" <<EOF
{"log":{"level":"warn"},"inbounds":[{"type":"socks","tag":"in","listen":"127.0.0.1","listen_port":0}],
 "outbounds":[{"type":"shadowsocks","tag":"proxy","server":"$VM_IP","server_port":$SSPORT,"method":"aes-128-gcm","password":"bench-synthetic-pw"}],
 "route":{"final":"proxy"}}
EOF
	cat >"$W/cfg-xray.json" <<EOF
{"log":{"loglevel":"warning"},"inbounds":[{"listen":"127.0.0.1","port":0,"protocol":"socks","settings":{"udp":false}}],
 "outbounds":[{"protocol":"shadowsocks","settings":{"servers":[{"address":"$VM_IP","port":$SSPORT,"method":"aes-128-gcm","password":"bench-synthetic-pw"}]}}]}
EOF
	cat >"$W/cfg-mihomo.yaml" <<EOF
socks-port: 0
allow-lan: false
mode: rule
log-level: warning
proxies:
  - {name: bench, type: ss, server: $VM_IP, port: $SSPORT, cipher: aes-128-gcm, password: bench-synthetic-pw, udp: false}
rules:
  - MATCH,bench
EOF
	chown "$OWNER" "$W"/cfg-*
}
# browser_start CORE: the extension stand-in starts the helper and the core.
browser_start() {
	local core=$1 ext=json
	[ "$core" = mihomo ] && ext=yaml
	rm -f "$W/port-$core"
	as_owner python3 -I "$SCRIPT_DIR/bench/nmdrive.py" "$BIN/noctis-host" "$core" "$W/cfg-$core.$ext" "$W/port-$core" "$W/nm-$core.log" >"$W/nm-$core.out" 2>&1 &
	wait_for 30 test -s "$W/port-$core"
}
browser_stop() { pkill -TERM -f "nmdrive.py.*noctis-host $1" 2>/dev/null; sleep 2; pkill -9 -f "$BIN/noctis-host" 2>/dev/null; pkill -9 -f "$BIN/embed/" 2>/dev/null; }
bfetch() { CURL_T=${CURL_T:-6} curl_o -x "socks5h://127.0.0.1:$(cat "$W/port-$1")" "http://$O4:$OPORT/" | grep -q noctis-origin-ok; }
# helper_said CORE TEXT: the helper's own log (its events to the extension) says TEXT.
helper_said() { grep -q -F "$2" "$W/nm-$1.log"; }

scenario_browser() {
	BASELINE="The extension stand-in (nmdrive.py over native messaging) starts noctis-host and a browser core (sing-box, xray, mihomo in turn) bound to nothing, as with no mode 3: its SOCKS port fetches the origin through the shadowsocks proxy directly."
	FAULT="mode 3 is raised under the running browser core. The helper's watch must restart the core through the broker's gateway (the helper says so in its events); it must keep working with zero packets to the origin on physical interfaces; when mode 3 ends it must go back to dialling directly."
	write_core_configs
	start_pcap
	TA1=0
	for core in sing-box xray mihomo; do
		echo "-- browser core $core"
		browser_start "$core"
		chk "$core: helper and core started (socks port $(cat "$W/port-$core" 2>/dev/null))" '[ -s "$W/port-$core" ]'
		CURL_T=8
		chk "$core: baseline fetch through the browser core with no mode 3" 'bfetch $core'
		bring_up up
		chk "$core: mode 3 session ready" 'session_ready "$W/up.log"'
		TA=$(phase_ts filter-up); : "${TA:=0}"
		[ "$TA1" = 0 ] && TA1=$TA
		TM=$(now)
		chk "$core: the browser core follows mode 3 and still fetches (within 40 s)" 'wait_for 40 bfetch $core'
		info "$core: mode 3 ready to the first fetch through the browser core: $(secs_since "$TM") s"
		chk "$core: the helper restarted the core through the broker's gateway (its event says so)" 'wait_for 10 helper_said $core "dialling through the broker"'
		chk "$core: a second fetch" 'bfetch $core'
		sleep 2
		chk "$core: traffic reached the proxy through the gateway: packets to $VM_IP:$SSPORT" 'proxy_flow_seen $TA'
		stop_session
		TS=$(now)
		chk "$core: after mode 3 ends the helper says the capture is gone and restarts the core" 'wait_for 30 helper_said $core "no capture is up"'
		chk "$core: after mode 3 ends the browser core still fetches (direct again)" 'wait_for 40 bfetch $core'
		info "$core: end of mode 3 to the first direct fetch: $(secs_since "$TS") s"
		grep -h "mode 3" "$W/nm-$core.log" | sed 's/^[0-9.]* //' | cut -c1-220 >"$W/extra-helper-$core.txt"
		browser_stop "$core"
		net_restored_checks
		tear_down_all
	done
	stop_pcap
	no_leak_after "$TA1" "origin, all three browser cores through every mode-3 session"
}

scenario_browser_late() {
	BASELINE="mode 3 is already active (noctis up --system 3) when the extension stand-in starts noctis-host and a browser core."
	FAULT="the browser core is started late, under protection. It must launch through the gateway (it cannot dial the physical network) and work, with zero packets to the origin on physical interfaces; when mode 3 ends it goes back to dialling directly."
	write_core_configs
	start_pcap
	bring_up up
	ready_checks
	for core in sing-box xray mihomo; do
		echo "-- late browser core $core"
		browser_start "$core"
		chk "$core: helper and core started under mode 3 (socks port $(cat "$W/port-$core" 2>/dev/null))" '[ -s "$W/port-$core" ]'
		CURL_T=8
		chk "$core: the late browser core fetches the origin" 'wait_for 30 bfetch $core'
		chk "$core: the helper launched it through the broker's gateway (its event says so)" 'wait_for 10 helper_said $core "dialling through the broker"'
		grep -h "mode 3" "$W/nm-$core.log" | sed 's/^[0-9.]* //' | cut -c1-220 >"$W/extra-helper-$core.txt"
		browser_stop "$core"
	done
	sleep 2
	chk "traffic reached the proxy through the gateway" 'proxy_flow_seen $TA'
	# One core survives the end of mode 3 and goes back to direct.
	browser_start sing-box
	chk "sing-box started under mode 3 for the last act" 'wait_for 30 bfetch sing-box'
	stop_session
	chk "after mode 3 ends the browser core still fetches (direct again)" 'wait_for 40 bfetch sing-box'
	browser_stop sing-box
	net_restored_checks
	tear_down_all
	stop_pcap
	no_leak_after "$TA" "origin, three late browser cores, whole run"
}

# ---- 12. legacy refusal ----------------------------------------------------------------------
scenario_legacy() {
	BASELINE="No mode 3 running. The broker runs (so a refusal is not just 'no component'). A browser helper record is planted in the owner's registry for a live process, with surface browser and no tunAware field: what a helper older than mode 3 leaves."
	FAULT="noctis up --system 3 is asked for with that helper alive. It must refuse before any OS mutation, naming the upgrade; a record whose owner is dead must not refuse (the registry is only ever a reason to refuse)."
	start_pcap
	local reg="$BH/Library/Application Support/Noctis/run/sessions"
	mkdir -p "$reg"; chown -R "$OWNER" "$BH"
	# The planted record's owner is a process this run started, so its liveness is
	# the run's to know (a pgrep of "some sleep" once picked a stranger's).
	as_owner sh -c 'echo $$ >"$0"; exec sleep 600' "$W/legacy-owner.pid" &
	wait_for 5 test -s "$W/legacy-owner.pid"
	SLP=$(cat "$W/legacy-owner.pid")
	cat >"$reg/legacy-helper-0001.json" <<EOF
{"schemaMajor":1,"schemaMinor":0,"sessionID":"legacy-helper-0001","generation":1,"surface":"browser",
 "owner":{"pid":$SLP,"startedAt":0,"uid":$OWNER_UID},"child":{"pid":$SLP,"startedAt":0},
 "core":{"id":"sing-box","version":"1.9"},"endpoints":[],"mode":0,"lifecycle":"active",
 "desiredRevision":0,"appliedRevision":0,"appliedConfigDigest":"","startedAt":1,"updatedAt":1,
 "label":{"source":"none"},"stats":{"state":"unsupported"}}
EOF
	chown "$OWNER" "$reg/legacy-helper-0001.json"
	rm -f "$STATE_DIR/tun.json"
	phase_poller
	start_broker
	as_owner "$BIN/noctis" up --system 3 --mode global bench >"$W/up.log" 2>&1
	RC=$?
	info "noctis up --system 3 exit code $RC; output: $(head -3 "$W/up.log" | tr '\n' ' ' | cut -c1-240)"
	chk "the run was refused (non-zero exit)" '[ "$RC" != 0 ]'
	chk "the refusal names the browser helper and the upgrade" 'grep -qi "too old for mode 3" "$W/up.log"'
	chk "before any OS mutation: pf is still Disabled" '! pf_enabled'
	chk "before any OS mutation: the anchor is empty" 'anchor_empty'
	chk "before any OS mutation: no journal record, no capture core" '[ ! -e "$STATE_DIR/tun.json" ] && ! pgrep -f "^$CORE run" >/dev/null'
	chk "the poller was running and the broker never saw a mode-3 start (the journal never left none)" '[ -s "$PHASELOG" ] && ! grep -qv " none$" "$PHASELOG"'
	# Control: the same record with its owner gone is stale and does not refuse.
	kill -9 "$SLP" 2>/dev/null
	sleep 1
	up_session "$W/up2.log" up
	chk "control: with the helper's owner dead the same command is not refused" 'wait_for 45 session_ready "$W/up2.log"'
	chk "control: mode 3 is then active" 'protected_active'
	cp "$W/up2.log" "$W/extra-control-up.txt" 2>/dev/null
	stop_session
	net_restored_checks
	tear_down_all
	stop_pcap
	rm -f "$reg/legacy-helper-0001.json"
}

# ---- extra: the broker is down for longer than the owner's reconnect pause (N2) ------------
scenario_broker_slow_restart() {
	BASELINE="mode 3 active under tundrive. The origin answers through the tunnel."
	FAULT="kill -9 of the broker, which then stays down for 35 s before it is restarted (N2 of the final re-review: the owner's reconnect waits 25 s between transport-failed tries, so a slow restart could fall out of the 60 s grace and be restored instead of resumed)."
	start_pcap
	bring_up tundrive
	ready_checks
	kill -9 "$(broker_pid)"
	TB=$(now)
	sleep 35
	chk "PF held through the 35 s with no broker" 'protected_active'
	start_broker 2
	TR=$(now)
	CURL_T=4
	chk "the owner reconnected and the capture resumed (origin answers), within the 60 s grace" 'wait_for 70 origin_ok'
	info "broker back at +$(perl -e "printf '%.1f', $TR - $TB") s; first answered fetch $(secs_since "$TR") s after the restart (the grace runs from the restart)"
	chk "the session survived (no CORE-EXIT, no EVENTS-CLOSED)" '! grep -q -e CORE-EXIT -e EVENTS-CLOSED "$W/up.log"'
	info "owner phases seen: $(grep -o -e 'PHASE phase=[a-z]* gen=[0-9]*' "$W/up.log" | tr '\n' ';')"
	no_leak_after "$TA" "from protection-active through the outage and the resume"
	kill -INT "$(owner_pid)"
	chk "owner stop restores the machine" 'wait_for 30 clean_net'
	net_restored_checks
	cp "$W/broker2.log" "$W/extra-broker-restart.txt" 2>/dev/null
	tear_down_all
	stop_pcap
}

# ---- extra: a hung broker (N1, N3) ------------------------------------------------------------
scenario_hung_broker() {
	BASELINE="mode 3 active under tundrive (the interface's Retry, Restore and Stop). The origin answers through the tunnel."
	FAULT="kill -STOP of the broker: a real hung broker, owner alive, capture core still running. Then Retry, Restore and Stop are asked in turn, and each wait is measured (N1: a timed-out lease left open refuses Retry/Restore until Stop; N3: Stop may wait about 100 s). Finally the broker is continued."
	start_pcap
	bring_up tundrive
	ready_checks
	BP=$(broker_pid)
	kill -STOP "$BP"
	TH=$(now)
	sleep 3
	chk "PF holds with the broker hung" 'protected_active'
	CURL_T=4
	if origin_ok; then info "an origin fetch with the broker hung SUCCEEDS (the capture core still runs inside the filter)"; else info "an origin fetch with the broker hung fails"; fi
	TR=$(now)
	kill -USR1 "$(owner_pid)"
	if wait_for 70 grep -q "RETRY ->" "$W/up.log"; then info "Retry against a hung broker returned after $(secs_since "$TR") s: $(grep 'RETRY ->' "$W/up.log" | tail -1 | cut -c1-200)"; else fail "Retry against a hung broker had not returned after 70 s"; fi
	TQ=$(now)
	kill -USR2 "$(owner_pid)"
	if wait_for 70 grep -q "RESTORE ->" "$W/up.log"; then info "Restore against a hung broker returned after $(secs_since "$TQ") s: $(grep 'RESTORE ->' "$W/up.log" | tail -1 | cut -c1-200)"; else fail "Restore against a hung broker had not returned after 70 s"; fi
	chk "PF still holds after the failed Retry and Restore" 'protected_active'
	TS=$(now)
	kill -INT "$(owner_pid)"
	if wait_for 150 sh -c "! pgrep -u $OWNER_UID -f '$BIN/tundrive' >/dev/null"; then info "Stop against a hung broker took $(secs_since "$TS") s to end the owner"; else fail "the owner was still running 150 s after Stop"; fi
	info "owner's last lines: $(tail -3 "$W/up.log" | tr '\n' ';' | cut -c1-300)"
	kill -CONT "$BP"
	TC=$(now)
	chk "once the broker continues, the machine is restored (the owner's connection is gone)" 'wait_for 60 clean_net'
	info "broker continued to a clean network: $(secs_since "$TC") s"
	net_restored_checks
	no_leak_after "$TA" "from protection-active to the restore" "$ORIGIN_FILTER" "$(now)"
	tear_down_all
	stop_pcap
}
