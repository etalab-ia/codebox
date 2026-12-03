// Guard: refuses risky tool calls inside Pi. A safety net, not a security boundary.
// Load it explicitly: pi --no-extensions -e .pi/extensions/guard.ts
// Refusal reasons are fixed strings: they never repeat the command or the path.
import { homedir } from "node:os";
import { resolve } from "node:path";
import type { ExtensionAPI } from "@earendil-works/pi-coding-agent";

const PATH_TOOLS = ["read", "write", "edit", "grep", "find", "ls"];
const B = "Blocked by guard: ";
const R = {
  commit: B + "git commit is reserved for scripts/loop.sh.",
  push: B + "git push is reserved for scripts/loop.sh.",
  gh: B + "gh is not allowed for agents.",
  merge: B + "git merge and git rebase are not allowed.",
  flags: B + "--no-verify and --force are not allowed.",
  env: B + ".env files are secret.",
  auth: B + "Pi auth files are secret.",
  keychain: B + "keychain access is not allowed.",
  shell: B + "shell config files may hold secrets.",
  data: B + "this path holds real data.",
  ssh: B + "ssh and remote copy commands are not allowed.",
};

// Prefixes (relative to HOME) that no tool may touch.
const SHELL = [".zshenv", ".zshrc", ".zprofile", ".bashrc", ".bash_profile", ".agent-vm"];
// Real data of codebox on this machine: ssh keys, per-project state and
// instance passwords, credentials store.
const FIXED_DATA = [".ssh", ".local/state/codebox", "Library/Application Support/codebox", ".config/codebox"];

const norm = (s: string) => s.toLowerCase();

// Forms of a HOME-relative path that can appear in a command.
function forms(home: string, rel: string): string[] {
  return [`${home}/${rel}`, `~/${rel}`, `$HOME/${rel}`, `\${HOME}/${rel}`].map(norm);
}

function guardedPaths(home: string): string[] {
  return FIXED_DATA.map((p) => (p.startsWith("/") ? p : `${home}/${p}`));
}

function checkPath(raw: string, cwd: string): string | undefined {
  const home = homedir();
  const p = norm(resolve(cwd, raw.replace(/^@/, "").replace(/^~(?=\/|$)/, home)));
  const under = (base: string) => p === norm(base) || p.startsWith(norm(base) + "/");
  const name = p.slice(p.lastIndexOf("/") + 1);
  if (name.startsWith(".env") && name !== ".env.example") return R.env;
  if (p.startsWith(norm(`${home}/.pi/agent/auth`))) return R.auth;
  if (SHELL.some((s) => under(`${home}/${s}`))) return R.shell;
  if (guardedPaths(home).some(under)) return R.data;
  return undefined;
}

// `env`, `printenv`, `set` alone in a command segment dump the environment.
function dumpsEnvironment(cmd: string): boolean {
  return cmd.split(/[;&|\n()`]/).some((seg) => {
    const words = seg.trim().split(/\s+/).filter((w) => w && !/^\d*[<>]/.test(w));
    return words.length === 1 && /^(\S*\/)?(env|printenv|set)$/.test(words[0]);
  });
}

// The pattern of grep, egrep, fgrep and rg is text, not a file: `grep -n '.env' .gitignore`
// only searches for the string. Drop that token per command segment before the .env check; a
// file argument (`grep x .env.local`) stays. Fails closed: an unexpected shape leaves the token.
function withoutGrepPatterns(cmd: string): string {
  return cmd
    .split(/[;&|\n()`]/)
    .map((seg) => {
      const t = seg.match(/'[^']*'|"[^"]*"|\S+/g) ?? [];
      if (!/^(\S*\/)?(grep|egrep|fgrep|rg)$/.test(t[0] ?? "")) return seg;
      // -f / --file read the patterns from a file: that file is a real argument.
      if (t.some((w) => /^-[a-zA-Z]*f|^--file/.test(w))) return seg;
      const i = t.findIndex((w, k) => k > 0 && (w === "-e" || !w.startsWith("-")));
      if (i < 0) return seg;
      return t.filter((_, k) => k !== (t[i] === "-e" ? i + 1 : i)).join(" ");
    })
    .join(";");
}

function checkCommand(raw: string): string | undefined {
  const home = homedir();
  // rtk wraps rtk::tool commands (loop.sh loads it with -e): a leading `rtk `
  // must not let a command escape the checks (today `rtk env` would).
  const cmd = raw.replace(/\\/g, "").replace(/^\s*rtk\s+/i, "");
  const low = norm(cmd);
  if (/\bgit\b[^;&|\n]*\bcommit\b/.test(cmd)) return R.commit;
  if (/\bgit\b[^;&|\n]*\bpush\b/.test(cmd)) return R.push;
  if (/(^|[\s;&|(`\/])gh(\s|$)/.test(cmd)) return R.gh;
  if (/\bgit\b[^;&|\n]*\b(merge|rebase)(?![\w-])/.test(cmd)) return R.merge;
  if (/--no-verify|--force\b/.test(cmd)) return R.flags;
  // First token only: ssh-keygen, ssh-agent and grep arguments keep working.
  if (/^(?:\S*\/)?(?:ssh|scp|sftp|rsync)(?=[\s;&|`()]|$)/.test(cmd)) return R.ssh;
  const envNames = [...withoutGrepPatterns(cmd).matchAll(/(?:^|[\/\s'"=:])(\.env[\w.-]*)/g)].map((m) => m[1]);
  if (envNames.some((n) => n !== ".env.example")) return R.env;
  if (/\.pi\/agent\/auth/.test(cmd)) return R.auth;
  if (/security\s+(find-generic-password|find-internet-password|dump-keychain)/.test(cmd) ||
    /(^|[\s;&|(`\/])secret-tool(\s|$)/.test(cmd))
    return R.keychain;
  if (/\.(zshenv|zshrc|zprofile|bashrc|bash_profile)(?![\w-])|\.agent-vm(?![\w-])/.test(cmd) || dumpsEnvironment(cmd))
    return R.shell;
  // Fixed data locations, in any form. The codebox-specific dirs also match
  // on their distinctive joined path (for `cd` + relative names), the generic
  // prefixes (.ssh) only on their HOME forms. In every case the path must end
  // there: `codebox-other` is not codebox.
  const esc = (s: string) => s.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  const data = [...FIXED_DATA.flatMap((p) => forms(home, p)), ...guardedPaths(home).map(norm)];
  if (data.some((d) => new RegExp(esc(d) + "(?![\\w.-])").test(low))) return R.data;
  const joined = [".local/state/codebox", "application support/codebox", ".config/codebox"];
  if (joined.some((n) => new RegExp(esc(n) + "(?![\\w.-])").test(low))) return R.data;
  return undefined;
}

// Exported for the test: decides one tool call, returns a fixed reason or undefined.
export function check(toolName: string, input: Record<string, unknown>, cwd: string): string | undefined {
  if (toolName === "bash" && typeof input.command === "string") return checkCommand(input.command);
  if (PATH_TOOLS.includes(toolName) && typeof input.path === "string") return checkPath(input.path, cwd);
  return undefined;
}

export default function (pi: ExtensionAPI) {
  pi.on("tool_call", async (event, ctx) => {
    const reason = check(event.toolName, event.input as Record<string, unknown>, ctx.cwd);
    return reason ? { block: true, reason } : undefined;
  });
}
