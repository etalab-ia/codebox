#!/usr/bin/env python3
"""Print a one-line cause for a Pi `--mode json` run that gave no usable reply.

`pi -p --mode json` exits 0 even when its last assistant message is an error
(for example an HTTP 504 from the gateway), so the loop finds the cause in the
stream: the `stopReason` of the last assistant message plus the first line of
its `errorMessage`. Falls back to the `finalError` of a failed `auto_retry_end`.
Prints only the status and the first line of the error, with URLs masked,
never the prompt or the answer text. Non-JSON input or a stream with no error prints
"no error found in the trace".

Run: python3 -I scripts/extract_pi_error.py < ndjson
"""
import json
import re
import sys

stop = err = final = ""
for line in sys.stdin.read().splitlines():
    try:
        ev = json.loads(line)
    except ValueError:
        continue
    if not isinstance(ev, dict):
        continue
    msgs = [ev.get("message")] if ev.get("type") in ("message_end", "turn_end") else []
    for m in ev.get("messages") or []:
        msgs.append(m)
    for m in msgs:
        if isinstance(m, dict) and m.get("role") == "assistant":
            stop = m.get("stopReason") or ""
            err = m.get("errorMessage") or ""
    if ev.get("type") == "auto_retry_end" and not ev.get("success"):
        final = ev.get("finalError") or ""

# URLs are masked: the proxy URL must never reach a log (AGENTS.md).
first = lambda s: re.sub(r"\S+://\S+", "<url>", (s.strip().splitlines() or [""])[0])[:200]
cause = first(err) or first(final)
if stop and stop != "stop" and cause:
    print(f"{stop}: {cause}")
elif cause:
    print(cause)
elif stop:
    print(f"stopReason {stop}, no error message")
else:
    print("no error found in the trace")
