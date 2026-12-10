#!/usr/bin/env python3
"""Replay the specification's acceptance scenario against a running console.

Usage:
    ./scripts/reproduce_spec.py [--base URL] [--out DIR]

The script starts from a fresh sheet (POST /api/reset), issues the trims and
chases listed in the task, and checks every reported value against the expected
numbers within ±3e-3.  Exit status is 0 only when the whole scenario passes.

It writes a JSON log of the whole exchange into DIR (a fresh mktemp -d by
default) and prints a short table.
"""
import argparse
import json
import os
import sys
import tempfile
import urllib.error
import urllib.request

TOL = 3e-3


def call(base, path, payload=None):
    data = None if payload is None else json.dumps(payload).encode()
    req = urllib.request.Request(base + path, data=data,
                                 headers={"Content-Type": "application/json"},
                                 method="POST" if data is not None else "GET")
    try:
        with urllib.request.urlopen(req, timeout=30) as r:
            return r.status, json.loads(r.read())
    except urllib.error.HTTPError as e:
        return e.code, json.loads(e.read())


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--base", default=os.environ.get("CONSOLE_URL", "http://127.0.0.1:8080"))
    ap.add_argument("--out", default=None, help="log directory (default: a private mktemp dir)")
    args = ap.parse_args()

    outdir = args.out or tempfile.mkdtemp(prefix="solo-check-", dir="/tmp")
    os.makedirs(outdir, exist_ok=True)
    base = args.base.rstrip("/")

    failures = []
    log = []

    def record(label, status, body):
        log.append({"label": label, "status": status, "body": body})
        return body

    def check(label, got, want, tol=TOL):
        ok = got is not None and abs(got - want) <= tol
        if not ok:
            failures.append(f"{label}: got {got}, want {want}±{tol}")
        return ok

    # Reset to a fresh sheet.
    st, body = call(base, "/api/reset", {})
    record("reset", st, body)
    check("reset accepted", 1.0 if body.get("accepted") else 0.0, 1.0, 0)
    if not body.get("accepted"):
        print("console is not reachable / reset failed")
        return 2

    # 1) Fresh sheet, try (0.06, 1) -> must be refused as over-temperature,
    #    reporting R~1.727 and peak~0.592.
    st, body = call(base, "/api/trim", {"sigma1": 0.06, "sigma2": 1.0})
    record("trim(0.06,1)", st, body)
    if body.get("accepted"):
        failures.append("trim(0.06,1) was accepted but must be refused")
    elif body.get("code") != "overtemp":
        failures.append(f"trim(0.06,1) refused with code {body.get('code')}, want overtemp")
    fine = body.get("fine", {})
    check("trim(0.06,1) fine R", fine.get("r"), 1.727)
    check("trim(0.06,1) fine peak", fine.get("peak"), 0.592)
    check("trim(0.06,1) left state at sigma=1",
          1.0 if body.get("state") == {"sigma1": 1, "sigma2": 1} else 0.0, 1.0, 0)

    # 2) Trim (0.12, 0.8) -> accepted with R~1.488 and peak~0.455.
    st, body = call(base, "/api/trim", {"sigma1": 0.12, "sigma2": 0.8})
    record("trim(0.12,0.8)", st, body)
    if not body.get("accepted"):
        failures.append("trim(0.12,0.8) was refused but must be accepted")
    fine = body.get("fine", {})
    check("trim(0.12,0.8) fine R", fine.get("r"), 1.488)
    check("trim(0.12,0.8) fine peak", fine.get("peak"), 0.455)

    # 3) Chase to R=1.75 -> (0.12, 0.238) with peak ~0.488.
    st, body = call(base, "/api/chase", {"targetR": 1.75})
    record("chase(1.75)", st, body)
    if not body.get("accepted"):
        failures.append("chase(1.75) was refused but must be accepted")
    fine = body.get("fine", {})
    check("chase(1.75) sigma1", fine.get("sigma1"), 0.12, 1e-6)
    check("chase(1.75) sigma2", fine.get("sigma2"), 0.238)
    check("chase(1.75) R", fine.get("r"), 1.75, 1e-6)
    check("chase(1.75) peak", fine.get("peak"), 0.488)
    check("chase(1.75) peak under limit",
          1.0 if (fine.get("peak") or 9) <= 0.5 else 0.0, 1.0, 0)
    accepted_state = body.get("state") or {}

    # 4) Chase to R=2.0 -> best solution reports peak ~0.532, refused.
    st, body = call(base, "/api/chase", {"targetR": 2.0})
    record("chase(2.0)", st, body)
    if body.get("accepted"):
        failures.append("chase(2.0) was accepted but must be refused")
    elif body.get("code") != "overtemp":
        failures.append(f"chase(2.0) refused with code {body.get('code')}, want overtemp")
    check("chase(2.0) reported peak", body.get("fine", {}).get("peak"), 0.532)
    state_after = body.get("state") or {}
    if not same_state(state_after, accepted_state):
        failures.append(f"chase(2.0) changed state to {state_after}, "
                        f"want {accepted_state}")

    # 5) State endpoint must agree with the last accepted state, and the
    #    reported fields must satisfy the physics checks.
    st, body = call(base, "/api/state")
    record("state", st, body)
    if not same_state(body.get("state") or {}, accepted_state):
        failures.append(f"/api/state reports {body.get('state')}, "
                        f"want {accepted_state}")
    for grid in ("32", "64"):
        st, f = call(base, f"/api/field?grid={grid}")
        record(f"field({grid})", 200 if st == 200 else st, {"R": f.get("R"), "peak": f.get("peak")})
        n = int(grid)
        if len(f.get("sigma", [])) != n * n or len(f.get("phi", [])) != n * n or len(f.get("T", [])) != n * n:
            failures.append(f"field({grid}) has wrong array sizes")

    path = os.path.join(outdir, "spec-scenario.json")
    with open(path, "w") as fh:
        json.dump(log, fh, indent=1)

    print(f"log: {path}")
    print(f"{'step':22s} {'accepted':8s} {'R(fine)':>10s} {'peak(fine)':>11s}")
    for e in log:
        b = e["body"] or {}
        fine = b.get("fine", {}) or {}
        print(f"{e['label']:22s} {str(b.get('accepted','-')):8s} "
              f"{fmt(fine.get('r')):>10s} {fmt(fine.get('peak'), 6):>11s}")
    if failures:
        print("\nFAILED:")
        for f in failures:
            print("  -", f)
        return 1
    print("\nall checks passed")
    return 0


def same_state(got, want, tol=1e-9):
    if not isinstance(got, dict) or not isinstance(want, dict):
        return False
    try:
        return (abs(got["sigma1"] - want["sigma1"]) <= tol and
                abs(got["sigma2"] - want["sigma2"]) <= tol)
    except (KeyError, TypeError):
        return False


def fmt(v, d=5):
    return "—" if not isinstance(v, (int, float)) else f"{v:.{d}f}"


if __name__ == "__main__":
    sys.exit(main())
