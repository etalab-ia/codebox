#!/usr/bin/env python3
"""Print the token usage of one Pi `--mode json` run: "INPUT OUTPUT".

Pi streams cumulative usage on message events; the last event that carries a
non-zero tally is the run's final one. `input` counts fresh tokens, `cacheRead`
counts cached ones, both are billed: INPUT = input + cacheRead. Non-JSON input
prints "0 0". Numbers only, never a token of prompt or answer text.

Run: python3 -I scripts/extract_pi_usage.py < ndjson
"""
import json
import sys

data = sys.stdin.read()
inp = out = 0
for line in data.splitlines():
    if not line:
        continue
    try:
        ev = json.loads(line)
    except ValueError:
        continue
    u = ev.get("usage") or {}
    i = (u.get("input") or 0) + (u.get("cacheRead") or 0)
    o = u.get("output") or 0
    if i or o:
        inp, out = i, o
print(inp, out)
