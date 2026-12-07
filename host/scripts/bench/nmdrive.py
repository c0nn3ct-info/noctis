#!/usr/bin/env python3
"""Stand-in for the browser extension: speaks Chrome's native-messaging framing
to noctis-host, sends hello and start, writes the socks port the helper answers
with into PORTFILE, and keeps the helper alive until SIGTERM (stdin EOF then ends
the core, as a closing browser does). Every frame in either direction goes to
LOG with a timestamp.

  nmdrive.py HELPER CORE CONFIGFILE PORTFILE LOG
"""
import json, os, signal, struct, subprocess, sys, threading, time

helper, core, cfgfile, portfile, log = sys.argv[1:6]
cfg = open(cfgfile).read()
logf = open(log, "a", buffering=1)
def L(*a): logf.write("%.3f %s\n" % (time.time(), " ".join(str(x) for x in a)))

p = subprocess.Popen([helper], stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                     stderr=open(log + ".err", "w"))
acks = {}
cv = threading.Condition()

def send(o):
    b = json.dumps(o).encode()
    p.stdin.write(struct.pack("<I", len(b)) + b); p.stdin.flush()
    L("->", o["type"], o.get("id", ""))

def reader():
    while True:
        h = p.stdout.read(4)
        if len(h) < 4:
            L("helper stdout closed"); return
        m = json.loads(p.stdout.read(struct.unpack("<I", h)[0]))
        L("<-", json.dumps(m)[:300])
        with cv:
            if m.get("id"): acks[m["id"]] = m
            cv.notify_all()

threading.Thread(target=reader, daemon=True).start()

def call(o, wait=30):
    send(o)
    end = time.time() + wait
    with cv:
        while o["id"] not in acks and time.time() < end:
            cv.wait(0.5)
    return acks.get(o["id"])

def stop(*_):
    try: p.stdin.close()
    except Exception: pass
    try: p.wait(10)
    except Exception: p.kill()
    sys.exit(0)
signal.signal(signal.SIGTERM, stop); signal.signal(signal.SIGINT, stop)

call({"id": "h", "type": "hello"})
conf = cfg if core == "mihomo" else json.loads(cfg)
a = call({"id": "s", "type": "start", "core": core, "config": conf, "bindInterface": "none"})
if not a or not a.get("ok"):
    L("START FAILED", a); print("START-FAILED", a); sys.exit(1)
open(portfile, "w").write(str(a["data"]["socksPort"]))
print("STARTED", a["data"]["socksPort"], flush=True)
while p.poll() is None:
    time.sleep(0.5)
L("helper exited", p.returncode)
