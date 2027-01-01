#!/usr/bin/env bash
# Exercise the real helper and MCP backend without touching the login session.
set -euo pipefail
cd "$(dirname "$0")/.."
backend=$(realpath "${COMPUTER_USE_LINUX_BIN:-extracted/data/opt/alma/resources/computer-use/computer-use-linux}")
test -x "$backend"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
(cd linux-computer-use && go build -o "$work/helper" ./cmd/alma-computer-use)
env -i PATH="$PATH" HOME="$work" XDG_RUNTIME_DIR="$work" GSETTINGS_BACKEND=memory \
    XDG_SESSION_TYPE=x11 COMPUTER_USE_LINUX_BIN="$backend" COMPUTER_USE_LINUX_INDICATOR=0 \
    xvfb-run -a dbus-run-session -- python3 - <<'PY'
import json
import os
import socket
import subprocess
import time

home = os.environ["HOME"]
path = home + "/cu.sock"
prop = ["org.a11y.Bus", "/org/a11y/bus", "org.a11y.Status", "IsEnabled"]

def disable():
    subprocess.run(["busctl", "--user", "set-property", *prop, "b", "false"], check=True)

def check(expected):
    value = subprocess.check_output(["busctl", "--user", "get-property", *prop], text=True)
    assert value.strip() == "b " + str(expected).lower(), value

def request(cmd):
    with socket.socket(socket.AF_UNIX) as conn:
        conn.settimeout(20)
        conn.connect(path)
        conn.sendall(json.dumps({"id": "1", "cmd": cmd}).encode() + b"\n")
        result = json.loads(conn.makefile().readline())
        print(json.dumps(result), flush=True)
        assert result["ok"], result
        return result["data"]

for run in range(2):
    disable()
    check(False)
    helper = subprocess.Popen([home + "/helper", "daemon", "--socket", path])
    try:
        for _ in range(100):
            if os.path.exists(path):
                break
            time.sleep(0.02)
        request("ping")
        check(False)
        if run == 1:
            request("apps")
            check(True)
        assert request("permissions")["accessibility"]
        check(True)
        disable()
        assert not request("permissions")["accessibility"]
        check(False)
    finally:
        helper.terminate()
        helper.wait(timeout=5)
PY
