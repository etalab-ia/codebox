// The guard blocks risky tool calls. Fake events only, fake paths, no Pi process.
// Run: node --test tests/guard.test.ts
import assert from "node:assert/strict";
import { test } from "node:test";

process.env.HOME = "/tmp/fake-home";
const { default: guard } = await import("../.pi/extensions/guard.ts");

let handler: (e: unknown, ctx: unknown) => Promise<{ block: boolean; reason: string } | undefined>;
guard({ on: (_name: string, fn: typeof handler) => (handler = fn) } as never);

const CWD = "/tmp/fake-home/Dev/codebox";
const call = (toolName: string, input: Record<string, string>) =>
  handler({ type: "tool_call", toolName, toolCallId: "t1", input }, { cwd: CWD });
const bash = (command: string) => call("bash", { command });

const REASON = {
  commit: "Blocked by guard: git commit is reserved for scripts/loop.sh.",
  push: "Blocked by guard: git push is reserved for scripts/loop.sh.",
  gh: "Blocked by guard: gh is not allowed for agents.",
  merge: "Blocked by guard: git merge and git rebase are not allowed.",
  flags: "Blocked by guard: --no-verify and --force are not allowed.",
  env: "Blocked by guard: .env files are secret.",
  auth: "Blocked by guard: Pi auth files are secret.",
  keychain: "Blocked by guard: keychain access is not allowed.",
  shell: "Blocked by guard: shell config files may hold secrets.",
  data: "Blocked by guard: this path holds real data.",
  ssh: "Blocked by guard: ssh and remote copy commands are not allowed.",
};

const blockedBash: [string, string][] = [
  // only scripts/loop.sh commits (signed)
  ["git commit -m 'feat: x'", REASON.commit],
  ["git commit -S -m x", REASON.commit],
  ["git -C apps/codebox commit -am x", REASON.commit],
  ["git commit --amend", REASON.commit],
  ["git commit --no-verify -m x", REASON.commit],
  ["git push", REASON.push],
  ["git -C x push origin feat/x", REASON.push],
  ["git push origin HEAD:main", REASON.push],
  ["git push --force", REASON.push],
  ["gh pr merge 7", REASON.gh],
  ["gh pr review 7 --approve", REASON.gh],
  ["gh pr close 7", REASON.gh],
  ["/opt/homebrew/bin/gh api x", REASON.gh],
  ["env -u GH_TOKEN gh pr view 7", REASON.gh],
  ["git merge main", REASON.merge],
  ["git rebase main", REASON.merge],
  ["rm --force x", REASON.flags],
  ["cat .env", REASON.env],
  ["cat apps/codebox/.env.local", REASON.env],
  ["source ./.env", REASON.env],
  ["cp .env /tmp/x", REASON.env],
  ["cp apps/codebox/.env.local /tmp/x", REASON.env],
  // a .env pattern does not make a .env file argument harmless
  ["grep x .env.local", REASON.env],
  ["grep -n '.env' .env", REASON.env],
  ["rg '.env' .env", REASON.env],
  ["rg x .env.local", REASON.env],
  ["grep '.env' .gitignore; cat .env", REASON.env],
  ["grep '.env' .gitignore && source .env", REASON.env],
  ['grep "$(cat .env)" x', REASON.env],
  ["grep .env;cat .env", REASON.env],
  ["grep -n '.env' .gitignore > .env", REASON.env],
  ["grep -rn x .env", REASON.env],
  ["cat .env | grep foo", REASON.env],
  ["grep -f .env x", REASON.env],
  ["grep -nf .env.local x", REASON.env],
  ["rg --file .env x", REASON.env],
  ["grep -n -e x .env", REASON.env],
  ["grep -e .env .env", REASON.env],
  ["cat ~/.pi/agent/auth.json", REASON.auth],
  ["security find-generic-password -s x -w", REASON.keychain],
  ["security dump-keychain", REASON.keychain],
  ["secret-tool lookup -l x", REASON.keychain],
  ["cat ~/.zshenv", REASON.shell],
  ["cat ~/.zshrc", REASON.shell],
  ["head ~/.zprofile", REASON.shell],
  ["cat /tmp/fake-home/.bashrc", REASON.shell],
  ["cat ~/.bash_profile", REASON.shell],
  ["ls ~/.agent-vm/", REASON.shell],
  ["env", REASON.shell],
  ["printenv", REASON.shell],
  ["set", REASON.shell],
  ["rtk env", REASON.shell],
  ["rtk printenv", REASON.shell],
  ["npm test && env", REASON.shell],
  ["env | sort", REASON.shell],
  ["/usr/bin/env", REASON.shell],
  // real data of codebox: per-project state and credentials
  ["ls ~/.local/state/codebox", REASON.data],
  ["cat /tmp/fake-home/.local/state/codebox/x.json", REASON.data],
  ["ls ~/Library/Application\\ Support/codebox", REASON.data],
  ['ls "$HOME/Library/Application Support/codebox/crypto"', REASON.data],
  ["cat ~/.config/codebox/credentials.json", REASON.data],
  ["grep -rn codebox ~/.config/codebox", REASON.data],
  ["cd ~/Library && cat 'Application Support/codebox/x'", REASON.data],
  // no ssh/scp/sftp/rsync, on the first token
  ["ssh dev-host", REASON.ssh],
  ["/usr/bin/ssh dev-host", REASON.ssh],
  ["ssh -o BatchMode=yes dev-host", REASON.ssh],
  ["scp x dev-host:/tmp/x", REASON.ssh],
  ["sftp dev-host", REASON.ssh],
  ["rsync -a x/ dev-host:/tmp/x", REASON.ssh],
  // the ssh key material on this machine
  ["ls ~/.ssh", REASON.data],
  ["cat ~/.ssh/authorized_keys", REASON.data],
  ["cat $HOME/.ssh/id_ed25519.pub", REASON.data],
];

const blockedPath: [string, string, string][] = [
  ["read", "apps/codebox/.env", REASON.env],
  ["read", "apps/codebox/.env.local", REASON.env],
  ["edit", ".env.production", REASON.env],
  ["read", "~/.pi/agent/auth.json", REASON.auth],
  ["read", "~/.zshenv", REASON.shell],
  ["read", "~/.zshrc", REASON.shell],
  ["read", "~/.zprofile", REASON.shell],
  ["read", "~/.bashrc", REASON.shell],
  ["read", "~/.bash_profile", REASON.shell],
  ["ls", "~/.agent-vm", REASON.shell],
  ["read", "~/.agent-vm/config.json", REASON.shell],
  ["read", "~/.local/state/codebox/projects/x.json", REASON.data],
  ["ls", "/tmp/fake-home/.local/state/codebox", REASON.data],
  ["grep", "/tmp/fake-home/.local/state/codebox", REASON.data],
  ["read", "~/Library/Application Support/codebox/credentials.json", REASON.data],
  ["write", "/tmp/fake-home/Library/Application Support/codebox/x", REASON.data],
  ["read", "~/.config/codebox/credentials.json", REASON.data],
  ["ls", "/tmp/fake-home/.config/codebox", REASON.data],
  // the ssh key material
  ["read", "~/.ssh/config", REASON.data],
  ["write", "~/.ssh/authorized_keys", REASON.data],
  ["read", "/tmp/fake-home/.ssh/id_ed25519.pub", REASON.data],
];

const allowedBash = [
  "git status",
  "git diff",
  "git diff origin/main...HEAD",
  "go -C apps/codebox test ./...",
  "go -C apps/codebox test -race ./internal/codebox",
  "go -C apps/codebox vet ./...",
  "go vet ./...",
  "ls ~/Dev/codebox",
  "git switch -c feat/3-move-shared-helpers-out-of-files-slated-for-removal",
  "echo high",
  "cat apps/codebox/.env.example",
  "cat .gitignore",
  // .gitignore, and .env only as text (the pattern of grep, egrep, fgrep, rg)
  "grep -n '.env' .gitignore",
  "grep -c .env .gitignore",
  "grep -n '.env.example' .gitignore",
  "git ls-files | grep -c '\\.env'",
  "rg -n '.env' .gitignore",
  "egrep -n '^.env' .gitignore",
  "grep -n -e '.env' .gitignore",
  "set -e",
  "env FOO=1 go test ./...",
  "printenv HOME",
  "rtk git status",
  // a lookalike path is not the data store
  "ls /tmp/fake-home/.local/state/codebox-other",
  "cat /tmp/fake-home/.config/codebox-other/x",
  "cat docs/development.md",
  "cat apps/codebox/go.mod",
  // key tooling is not the same as talking to a host
  "ssh-keygen -t ed25519 -f /tmp/invented-key",
  "ssh-agent -k",
  "grep -rn ssh apps/codebox",
];

const allowedPath: [string, string][] = [
  ["read", "apps/codebox/cmd/codebox/main.go"],
  ["grep", "apps/codebox/internal/codebox"],
  ["find", "apps/codebox/internal"],
  ["ls", "apps/codebox"],
  ["write", "docs/development.md"],
  ["read", ".gitignore"],
  ["grep", ".gitignore"],
  ["read", "apps/codebox/.env.example"],
  ["edit", "apps/codebox/.env.example"],
  ["read", "/tmp/fake-home/.local/state/codebox-other/x"],
  ["read", "/tmp/fake-data-ab/x"],
  ["read", "~/Dev/codebox/README.md"],
  ["cd", "~/.config/codebox"],
];

test("blocks risky bash commands with a fixed reason", async () => {
  for (const [command, reason] of blockedBash) {
    const r = await bash(command);
    assert.equal(r?.block, true, `should block: ${command}`);
    assert.equal(r?.reason, reason, `reason for: ${command}`);
  }
});

test("blocks risky paths with a fixed reason", async () => {
  for (const [tool, path, reason] of blockedPath) {
    const r = await call(tool, { path });
    assert.equal(r?.block, true, `should block: ${tool} ${path}`);
    assert.equal(r?.reason, reason, `reason for: ${tool} ${path}`);
  }
});

test("allows normal commands and paths, including .env.example", async () => {
  for (const command of allowedBash) assert.equal(await bash(command), undefined, `should allow: ${command}`);
  for (const [tool, path] of allowedPath) assert.equal(await call(tool, { path }), undefined, `should allow: ${tool} ${path}`);
});

test("a refusal never repeats the command or the path", async () => {
  const secrets = ["local/state/codebox", "codebox/credentials", "x.json", "fake-home"];
  const all = [
    ...(await Promise.all(blockedBash.map(([c]) => bash(c)))),
    ...(await Promise.all(blockedPath.map(([t, p]) => call(t, { path: p })))),
  ];
  for (const r of all) for (const s of secrets) assert.ok(!r?.reason.includes(s), `reason leaks ${s}`);
});

test("other tools are ignored", async () => {
  assert.equal(await call("custom", { path: "~/.ssh/config" }), undefined);
});
