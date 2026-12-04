#!/usr/bin/env python3
"""Print the token usage of one Pi `--mode json` run: "INPUT OUTPUT".

Observed on pi -p --no-session --mode json (albert/deepseek-v4-flash, two
turns): usage is per assistant message, cumulative within the message, not a
run-wide running total. The tallies appear several times in the stream:

- `message_update` repeats the cumulative tally of the assistant message in
  progress (top-level `usage`);
- `message_end` carries the final tally of that message (`message.usage`,
  role assistant);
- `turn_end` and `agent_end` re-embed the same tallies.

Counting `message_end` only therefore sums each assistant message exactly
once, without doubling over the `message_update` repeats or the `turn_end` /
`agent_end` re-embeds. `input` counts fresh tokens, `cacheRead` counts cached
ones, both are billed: INPUT = input + cacheRead. Non-JSON input prints
"0 0". Numbers only, never a token of prompt or answer text.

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
    if ev.get("type") != "message_end" or not isinstance(ev.get("message"), dict):
        continue
    if ev["message"].get("role") != "assistant":
        continue
    u = ev["message"].get("usage") or {}
    i = (u.get("input") or 0) + (u.get("cacheRead") or 0)
    o = u.get("output") or 0
    if i or o:
        inp += i
        out += o
print(inp, out)
