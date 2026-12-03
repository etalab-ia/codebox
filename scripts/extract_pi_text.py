#!/usr/bin/env python3
"""Extract the assistant's final message from Pi `--mode json` output.

Pi streams NDJSON events on stdout; the assistant text arrives as
`message_update` events with an `assistantMessageEvent` of type
`text_delta` (delta). A run with tool calls holds several assistant
messages: the first ones narrate ("I will read the files"), the last one
concludes. Each assistant `message_start` drops the text gathered so far, so
only the final message is kept and its first line is the verdict. Non-JSON
input (a stub pi, text mode) is echoed unchanged, so callers can react to the
content either way. If the stream contains JSON events but no text (a
truncated or crashed run), print nothing: the loop treats an empty reply as an
infrastructure error and retries once.

Run: python3 -I scripts/extract_pi_text.py < ndjson > reply.txt
"""
import json
import sys
import typing as t

data = sys.stdin.read()
parts: t.List[str] = []
json_seen = False
for line in data.splitlines():
    if not line:
        continue
    try:
        ev = json.loads(line)
    except ValueError:
        continue
    json_seen = True
    if ev.get("type") == "message_start" and (ev.get("message") or {}).get("role") == "assistant":
        parts = []
        continue
    if ev.get("type") != "message_update":
        continue
    a = ev.get("assistantMessageEvent") or {}
    if a.get("type") == "text_delta":
        parts.append(a.get("delta") or "")
if parts:
    text = "".join(parts)
    if not text.endswith("\n"):
        text += "\n"
    sys.stdout.write(text)
elif not json_seen:
    sys.stdout.write(data)
