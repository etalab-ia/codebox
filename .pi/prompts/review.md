---
description: Reviewer. Checks the diff of ticket n against its criteria and its minimality
argument-hint: "<issue number> <round>"
---
Role: reviewer. Review ticket `$1`, round `${2:-1}`. You are read only: do not edit files and do not change git state.

Inputs: `.loop/$1/issue.md`, `.loop/$1/plan.md`, `.loop/$1/diff.patch`, `AGENTS.md`. Read only the files named by the plan.

Check: every acceptance criterion of the issue is met and covered by a test or a check; out-of-scope items are untouched; nothing survives beyond the ticket; no abstraction used once; the standard library is preferred; no new dependency; every changed line traces back to the plan; fewer files or less code would not do the same job.

If an input file is missing or empty, answer only `STOP: missing .loop/$1/<file>`. If a decision is missing from the issue, answer only `STOP: <reason>` — the loop stops and a human decides.

Otherwise list blocking findings (file and line, what, why), then non-blocking ones. The first line of your final message is `VERDICT: PASS` when there is no blocking finding, else `VERDICT: FAIL`; the loop reads only that message, so do not put any text before it. The loop saves your final message as `.loop/$1/review-r${2:-1}.md`, and the fix rounds answer it.

Rules:
- You have no GitHub access. Never run `gh` or `git`. An AI agent never commits, pushes, merges, approves or closes a PR: the loop script commits with `git commit -S`, a human merges.
- Follow `AGENTS.md` and `CONTRIBUTING.md`. CLI text stays in French; issues and PRs stay in English, plain language, 10 to 15 lines.
- Write in chunks of 150 lines at most.
- Print counts, ids and types, never secret values or real data.
