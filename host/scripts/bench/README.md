# The mode-3 validation bench (design §6, gate G14)

`../validate-tun-darwin.sh` runs one scenario per invocation against a Vagrant
Ubuntu 22.04 arm64 VM (VMware Fusion) that serves, on synthetic addresses only:
a sing-box shadowsocks server (:8388), an HTTP origin (:8080) at 203.0.113.10,
2001:db8::10 and 10.99.99.10, and a DNS responder at 1.1.1.1 (VM loopback
aliases). Nothing in it is a real endpoint.

Bring-up (as the owner, no root until the run itself):

    cd host/scripts/bench
    ./bench-up.sh        # records pf, vagrant up (provisions over NAT; needs internet once),
                         # then host-only network and pf back to the recorded state; writes bench.env

Why pf is handled: on Apple Silicon VMware's vmnet runs macOS InternetSharing,
which enables pf and adds `com.apple.internet-sharing` anchors to the main
ruleset in every network mode. The validation script refuses to run unless pf is
Disabled and the main ruleset is stock (its restore disables pf). `bench-up.sh`
records pf's flag and whether its main ruleset is stock BEFORE the VM exists and
refuses outright if pf is Enabled or non-stock then (a firewall somebody else
enabled is not the bench's to switch off). Otherwise pf was Disabled and stock,
and after the VM is up the bench restores exactly that: `pfctl -d` and
`pfctl -f /etc/pf.conf`. `bench-down.sh` destroys the VM and puts pf back to the
recorded state. The VM has no internet on host-only; no scenario needs it.

Host side, once (from `host/`):

    mkdir -p /tmp/noctis-bench/bin
    go build -o /tmp/noctis-bench/bin/noctis ./cmd/noctis
    go build -o /tmp/noctis-bench/bin/noctis-broker ./cmd/noctis-broker
    go build -o /tmp/noctis-bench/bin/noctis-host .
    go build -o /tmp/noctis-bench/bin/tundrive scripts/bench/tundrive/main.go
    scripts/fetch-cores.sh all                # sing-box 1.13.13, xray, mihomo into embed/
    cp -R embed /tmp/noctis-bench/bin/embed && cp embed/sing-box /tmp/noctis-bench/bin/sing-box-user
    sudo mkdir -p "/Library/Application Support/noctis-dev"
    sudo install -o root -g wheel -m 755 embed/sing-box "/Library/Application Support/noctis-dev/sing-box"

The capture core sits in a root-owned directory chain VerifyCore accepts; the
broker gets its sha256 as `--capture-digest`. The owner's noctis profile for the
run lives under `HOME=/tmp/noctis-bench-home`, so the real profile is not touched.

Run (each invocation under 9 minutes; the machine's own network is cut off while
mode 3 is active, so run it as one foreground command and read the log after):

    sudo -n host/scripts/validate-tun-darwin.sh --scenario baseline > log 2>&1; echo rc=$?

Teardown: `./bench-down.sh` (destroys the VM, restores pf to the recorded state). Files here: `Vagrantfile`, `provision.sh`,
`origin.py` (the origin), `bench-up.sh`, `bench-down.sh`, `bench-hostonly.sh`, `pf-state.sh`, `nmdrive.py` (the browser
extension's native-messaging stand-in), `tundrive/` (the TUI's Retry/Restore
calls from a script).
