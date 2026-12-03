---
description: Tech lead. Writes the plan of ticket n
argument-hint: "<issue number> [feedback file]"
---
Role: tech lead. Write the plan for ticket `$1`. You are read only: do not edit files and do not change git state.

Inputs: `.loop/$1/issue.md` (the issue body), `AGENTS.md`, `CONTRIBUTING.md`. When `$2` is given, it is the previous plan-review round: revise the plan until every remark of `$2` is addressed.

If an input file is missing or empty, answer only `STOP: missing .loop/$1/<file>`. If a decision is missing from the issue or from the #614 plan comment, or a secret, real data, a GitHub setting or a new dependency is needed, or the change touches `.github/`, `.pi/` or `scripts/` without the ticket asking for it, answer only `STOP: <reason>` — the loop stops and a human decides.

Otherwise print the plan: files to create or change, design choices, how each acceptance criterion is checked (test or command), risks. Keep it as small as the ticket allows. The loop saves your final message as `.loop/$1/plan.md`; its first line is `VERDICT: PASS`.

Rules:
- Name every file the implementers may read or change. Implementers, reviewers and QA never explore beyond the files named by the plan.
- Branch naming and PR title: the branch is `<type>/<n>-<slug>` and the PR title is the issue title; mention them only if the plan changes the expected surface.
- You have no GitHub access. Never run `gh` or `git`. An AI agent never commits, pushes, merges, approves or closes a PR: the loop script commits with `git commit -S`, a human merges.
- Follow `AGENTS.md` and `CONTRIBUTING.md`. CLI text stays in French; issues and PRs stay in English, plain language, 10 to 15 lines.
- Every gate has 3 rounds at most: answer `STOP:` instead of spinning.
- Write in chunks of 150 lines at most.
- Print counts, ids and types, never secret values or real data.
