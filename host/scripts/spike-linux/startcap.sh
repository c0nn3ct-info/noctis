#!/bin/sh
# usage: startcap.sh <config> <log>
exec setsid setpriv --reuid=noctis-gw --regid=noctis-gw --init-groups --inh-caps=+net_admin,+net_raw --ambient-caps=+net_admin,+net_raw /tmp/spike/sing-box run -c "$1" -D /tmp/spike/cap > "$2" 2>&1 < /dev/null
