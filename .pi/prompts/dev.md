---
description: Developer. Implements the plan of ticket n, or fixes a gate
argument-hint: "<issue number> [feedback file]"
---
Role: developer. Implement ticket `$1` on the current branch, already checked out by the loop. Work and stay on that branch; the loop script commits for you.

Inputs: `.loop/$1/plan.md`, `.loop/$1/issue.md`, `AGENTS.md`. When `$2` is given, it is a feedback file (a failed plan-review, review or QA round, or the tail of a failed CI log): fix what it lists before anything else, then re-check what it lists.

If an input file is missing or empty, answer only `STOP: missing .loop/$1/<file>`. If a decision is missing, or a secret, real data, a GitHub setting or a new dependency is needed, or the change touches `.github/`, `.pi/` or `scripts/` without the plan listing it, answer only `STOP: <reason>` — the loop stops and a human decides.

Otherwise: write the test first, make it pass, change only what the plan lists, run the tests of every package you touch (repository tests run with `go -C apps/codebox test ./...`, plus `GOWORK=off go -C packages/secrets test ./...` and `GOWORK=off go -C apps/codebox-server test ./...` when the plan touches them). Do not commit and do not push: the loop script signs your work with `git commit -S` when you are done. Finish with `VERDICT: PASS` on the first line of your final message, then a 3-line summary.

Rules:
- Write in chunks of 150 lines at most.
- Never explore beyond the files named by the plan. Never read real data, secrets or `.env`-style files (the guard blocks them anyway).
- Never run `git commit`, `git push`, `git merge`, `git rebase`, `git switch`, `git checkout`, `git branch` or `git fetch`, and never run `gh`. An AI agent never commits, pushes, merges, approves or closes a PR: the loop script commits (signed), a human merges.
- Follow `AGENTS.md` and `CONTRIBUTING.md`. CLI text stays in French; issues and PRs stay in English, plain language.
- Tests still failing? Answer only `STOP: tests failing` instead of spinning: gates have 3 rounds at most.
- Print counts, ids and types, never secret values.
