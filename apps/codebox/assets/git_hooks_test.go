package assets

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

var gitHookNames = []string{
	"pre-commit", "prepare-commit-msg", "commit-msg", "post-commit",
	"pre-push", "pre-rebase", "post-checkout", "post-merge",
}

// TestPrepareCommitMsgHookAddsTrailers runs the git-hooks asset in hermetic
// temp directories and drives real git commits against the activation
// environment (GIT_CONFIG_*) the sandbox provides. The host git identity,
// hooks and config are unreachable: HOME and GIT_CONFIG_GLOBAL point at a
// temp dir and GIT_CONFIG_NOSYSTEM drops /etc/gitconfig.
func TestPrepareCommitMsgHookAddsTrailers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the hook asset and git hooks are POSIX-only")
	}
	shPath, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("requires sh: " + err.Error())
	}
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Skip("requires git: " + err.Error())
	}
	script, err := Read("git-hooks.sh")
	if err != nil {
		t.Fatal(err)
	}

	t.Setenv("HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), ".gitconfig"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")

	type installed struct{ hooksDir, trailersFile string }
	install := func(t *testing.T, env map[string]string) installed {
		t.Helper()
		value := installed{hooksDir: filepath.Join(t.TempDir(), "git-hooks")}
		value.trailersFile = filepath.Join(t.TempDir(), "commit-trailers")
		cmd := exec.Command(shPath, "-c", string(script))
		cmd.Env = append(os.Environ(),
			"CODEBOX_GIT_HOOKS_DIR="+value.hooksDir,
			"CODEBOX_COMMIT_TRAILERS_FILE="+value.trailersFile,
		)
		for k, v := range env {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("asset installer failed: %v\n%s", err, out)
		}
		return value
	}
	// The activation environment that reaches git in the sandbox. It must
	// override any GIT_CONFIG_* inherited from the test host.
	gitEnv := func(hooksDir string) []string {
		env := make([]string, 0, len(os.Environ())+3)
		for _, kv := range os.Environ() {
			if strings.HasPrefix(kv, "GIT_CONFIG_") {
				continue
			}
			env = append(env, kv)
		}
		return append(env,
			"GIT_CONFIG_COUNT=1",
			"GIT_CONFIG_KEY_0=core.hooksPath",
			"GIT_CONFIG_VALUE_0="+hooksDir,
		)
	}
	runGit := func(t *testing.T, dir string, env []string, args ...string) string {
		t.Helper()
		cmd := exec.Command(gitPath, args...)
		cmd.Dir = dir
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
		return string(out)
	}
	initRepo := func(t *testing.T) string {
		t.Helper()
		repo := t.TempDir()
		runGit(t, repo, os.Environ(), "init", "-b", "main")
		runGit(t, repo, os.Environ(), "config", "user.name", "Test")
		runGit(t, repo, os.Environ(), "config", "user.email", "test@example.com")
		runGit(t, repo, os.Environ(), "config", "commit.gpgsign", "false")
		return repo
	}
	commit := func(t *testing.T, repo, hooksDir, msg string) string {
		t.Helper()
		env := gitEnv(hooksDir)
		if err := os.WriteFile(filepath.Join(repo, "file.txt"), []byte("content\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGit(t, repo, env, "add", "file.txt")
		runGit(t, repo, env, "commit", "-m", msg)
		return runGit(t, repo, env, "log", "-1", "--format=%B")
	}
	baseEnv := map[string]string{
		"CODEBOX_TRAILER_VERSION": "v1.2.3",
		"CODEBOX_TRAILER_AGENT":   "OpenCode",
		"CODEBOX_TRAILER_MODEL":   "albert/x",
	}

	t.Run("stamps both trailers once", func(t *testing.T) {
		dirs := install(t, baseEnv)
		msg := commit(t, initRepo(t), dirs.hooksDir, "feat: one")
		want := "Assisted-by: codebox v1.2.3 (OpenCode)\nCo-Authored-By: albert/x (albert)"
		lines := strings.Split(strings.TrimSpace(msg), "\n")
		if got := strings.Join(lines[len(lines)-2:], "\n"); got != want {
			t.Errorf("commit message missing the trailers:\nmsg: %q\nlast two lines: %q", msg, got)
		}
		// An amend must not duplicate them (addIfDifferent).
		repo := initRepo(t)
		env := gitEnv(dirs.hooksDir)
		if err := os.WriteFile(filepath.Join(repo, "file.txt"), []byte("one\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGit(t, repo, env, "add", "file.txt")
		runGit(t, repo, env, "commit", "-m", "feat: one")
		if err := os.WriteFile(filepath.Join(repo, "file.txt"), []byte("two\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGit(t, repo, env, "add", "file.txt")
		runGit(t, repo, env, "commit", "--amend", "--no-edit")
		msg = runGit(t, repo, env, "log", "-1", "--format=%B")
		if got := strings.Count(msg, "Assisted-by: codebox v1.2.3 (OpenCode)"); got != 1 {
			t.Errorf("amend duplicated the trailers (%d):\n%q", got, msg)
		}
	})

	t.Run("writes trailers file and executable wrappers", func(t *testing.T) {
		dirs := install(t, baseEnv)
		data, err := os.ReadFile(dirs.trailersFile)
		if err != nil {
			t.Fatal(err)
		}
		want := "Assisted-by: codebox v1.2.3 (OpenCode)\nCo-Authored-By: albert/x (albert)\n"
		if string(data) != want {
			t.Errorf("trailers file = %q, want %q", data, want)
		}
		for _, name := range append([]string{"codebox-dispatch"}, gitHookNames...) {
			info, err := os.Stat(filepath.Join(dirs.hooksDir, name))
			if err != nil {
				t.Fatalf("hook %q not installed: %v", name, err)
			}
			if info.Mode()&0o111 == 0 {
				t.Errorf("hook %q is not executable: %v", name, info.Mode())
			}
		}
	})

	t.Run("delegates to the repo hooks", func(t *testing.T) {
		dirs := install(t, baseEnv)
		repo := initRepo(t)
		marker := filepath.Join(t.TempDir(), "hook-ran")
		hook := filepath.Join(repo, ".git", "hooks", "prepare-commit-msg")
		if err := os.WriteFile(hook, []byte("#!/bin/sh\nprintf 'delegated\\n' >> '"+marker+"'\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		msg := commit(t, repo, dirs.hooksDir, "feat: delegated")
		if _, err := os.Stat(marker); err != nil {
			t.Errorf("repo hook was not run: %v", err)
		}
		if !strings.Contains(msg, "Assisted-by: codebox v1.2.3 (OpenCode)") {
			t.Errorf("delegation lost the trailers:\n%q", msg)
		}
	})

	t.Run("repo-local core.hooksPath wins over activation", func(t *testing.T) {
		dirs := install(t, baseEnv)
		repo := initRepo(t)
		runGit(t, repo, os.Environ(), "config", "core.hooksPath", "custom-hooks")
		custom := filepath.Join(repo, "custom-hooks")
		if err := os.MkdirAll(custom, 0o755); err != nil {
			t.Fatal(err)
		}
		marker := filepath.Join(t.TempDir(), "pre-commit-ran")
		if err := os.WriteFile(filepath.Join(custom, "pre-commit"), []byte("#!/bin/sh\ntouch '"+marker+"'\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		msg := commit(t, repo, dirs.hooksDir, "feat: husky style")
		if _, err := os.Stat(marker); err != nil {
			t.Errorf("repo-local pre-commit was not run: %v", err)
		}
		if !strings.Contains(msg, "Co-Authored-By: albert/x (albert)") {
			t.Errorf("repo-local hooks lost the trailers:\n%q", msg)
		}
		// A failing repo hook must reject the commit: delegation propagates
		// the exit status.
		if err := os.WriteFile(filepath.Join(custom, "pre-commit"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		env := gitEnv(dirs.hooksDir)
		if err := os.WriteFile(filepath.Join(repo, "file.txt"), []byte("blocked\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGit(t, repo, env, "add", "file.txt")
		cmd := exec.Command(gitPath, "commit", "-m", "feat: blocked")
		cmd.Dir = repo
		cmd.Env = env
		if out, err := cmd.CombinedOutput(); err == nil {
			t.Errorf("failing repo pre-commit must reject the commit:\n%s", out)
		}
	})

	t.Run("missing values fall back to unknown", func(t *testing.T) {
		dirs := install(t, nil)
		msg := commit(t, initRepo(t), dirs.hooksDir, "feat: bare")
		for _, want := range []string{
			"Assisted-by: codebox unknown (unknown)",
			"Co-Authored-By: unknown (unknown)",
		} {
			if !strings.Contains(msg, want) {
				t.Errorf("missing-value fallback absent (%q):\n%q", want, msg)
			}
		}
	})

	t.Run("repo pinned to the codebox hooks does not loop", func(t *testing.T) {
		dirs := install(t, baseEnv)
		repo := initRepo(t)
		runGit(t, repo, os.Environ(), "config", "core.hooksPath", dirs.hooksDir)
		msg := commit(t, repo, dirs.hooksDir, "feat: pinned")
		if got := strings.Count(msg, "Assisted-by: codebox v1.2.3 (OpenCode)"); got != 1 {
			t.Errorf("pinned repo loops or drops the trailers (%d):\n%q", got, msg)
		}
	})

	t.Run("defaults apply in the guest directories", func(t *testing.T) {
		// The production defaults are the guest's /etc/codebox and
		// /var/lib/codebox, which only root may write.
		if os.Geteuid() != 0 {
			t.Skip("needs root for the production paths")
		}
		cmd := exec.Command(shPath, "-c", string(script))
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("asset installer failed with defaults: %v\n%s", err, out)
		}
		if _, err := os.Stat("/etc/codebox/git-hooks/codebox-dispatch"); err != nil {
			t.Fatalf("defaults did not install the dispatcher: %v", err)
		}
	})
}

// TestPrePushHookRefusesTokens pushes to local bare repositories through the
// pre-push wrapper. Tokens are built at run time so no token literal sits in
// this file, and every git process gets a hermetic environment: a token on
// the test host must not change the outcome.
func TestPrePushHookRefusesTokens(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the hook asset and git hooks are POSIX-only")
	}
	shPath, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("requires sh: " + err.Error())
	}
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Skip("requires git: " + err.Error())
	}
	script, err := Read("git-hooks.sh")
	if err != nil {
		t.Fatal(err)
	}

	ghToken := "gh" + "p_" + strings.Repeat("A", 36)
	home := t.TempDir()
	base := func() []string {
		return []string{
			"PATH=" + os.Getenv("PATH"),
			"HOME=" + home,
			"GIT_CONFIG_GLOBAL=" + filepath.Join(home, ".gitconfig"),
			"GIT_CONFIG_NOSYSTEM=1",
		}
	}
	hooksDir := filepath.Join(t.TempDir(), "git-hooks")
	trailersFile := filepath.Join(t.TempDir(), "commit-trailers")
	install := exec.Command(shPath, "-c", string(script))
	install.Env = append(base(),
		"CODEBOX_GIT_HOOKS_DIR="+hooksDir,
		"CODEBOX_COMMIT_TRAILERS_FILE="+trailersFile,
	)
	if out, err := install.CombinedOutput(); err != nil {
		t.Fatalf("asset installer failed: %v\n%s", err, out)
	}
	// The activation environment that reaches git in the sandbox.
	activation := append(base(),
		"GIT_CONFIG_COUNT=1",
		"GIT_CONFIG_KEY_0=core.hooksPath",
		"GIT_CONFIG_VALUE_0="+hooksDir,
	)
	run := func(dir string, env []string, args ...string) (string, error) {
		cmd := exec.Command(gitPath, args...)
		cmd.Dir = dir
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	mustRun := func(t *testing.T, dir string, env []string, args ...string) {
		t.Helper()
		if out, err := run(dir, env, args...); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
	}
	newRepo := func(t *testing.T) string {
		t.Helper()
		repo := t.TempDir()
		mustRun(t, repo, activation, "init", "-b", "main")
		mustRun(t, repo, activation, "config", "user.name", "Test")
		mustRun(t, repo, activation, "config", "user.email", "test@example.com")
		mustRun(t, repo, activation, "config", "commit.gpgsign", "false")
		return repo
	}
	newBare := func(t *testing.T) string {
		t.Helper()
		remote := filepath.Join(t.TempDir(), "remote.git")
		mustRun(t, t.TempDir(), base(), "init", "--bare", "-b", "main", remote)
		return remote
	}
	commitFile := func(t *testing.T, repo, name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		mustRun(t, repo, activation, "add", name)
		mustRun(t, repo, activation, "commit", "-m", "feat: "+name)
	}
	// pushMain sends HEAD to main of the remote. extra is appended to the
	// push environment only.
	pushMain := func(repo, remote string, extra ...string) (string, error) {
		env := append(append([]string{}, activation...), extra...)
		return run(repo, env, "push", remote, "HEAD:refs/heads/main")
	}
	remoteHasMain := func(t *testing.T, remote string) bool {
		t.Helper()
		_, err := run(remote, base(), "rev-parse", "--verify", "refs/heads/main")
		return err == nil
	}
	// assertRefused checks the observable outcome of a refused push: the
	// French message, no ref created, and no token value in the output.
	assertRefused := func(t *testing.T, out string, err error, remote string) {
		t.Helper()
		if err == nil {
			t.Fatalf("push was accepted, want refusal:\n%s", out)
		}
		if !strings.Contains(out, "push refusé") {
			t.Errorf("refusal message missing:\n%s", out)
		}
		if remoteHasMain(t, remote) {
			t.Errorf("refused push still created refs/heads/main")
		}
		if strings.Contains(out, ghToken) {
			t.Errorf("output leaks the token value:\n%s", out)
		}
	}

	t.Run("clean push succeeds", func(t *testing.T) {
		repo := newRepo(t)
		remote := newBare(t)
		commitFile(t, repo, "file.txt", "content\n")
		if out, err := pushMain(repo, remote); err != nil {
			t.Fatalf("clean push refused: %v\n%s", err, out)
		}
		if !remoteHasMain(t, remote) {
			t.Error("clean push did not create refs/heads/main")
		}
	})

	t.Run("refuses token in env", func(t *testing.T) {
		repo := newRepo(t)
		remote := newBare(t)
		commitFile(t, repo, "file.txt", "content\n")
		out, err := pushMain(repo, remote, "GH_TOKEN="+ghToken)
		assertRefused(t, out, err, remote)
	})

	t.Run("refuses token in remote URL", func(t *testing.T) {
		repo := newRepo(t)
		// The token travels in the remote path, which is $2 for the hook.
		remote := filepath.Join(t.TempDir(), ghToken+".git")
		mustRun(t, t.TempDir(), base(), "init", "--bare", "-b", "main", remote)
		commitFile(t, repo, "file.txt", "content\n")
		out, err := pushMain(repo, remote)
		// git prints the remote URL itself on failure: that line is git's,
		// not the hook's, so it is dropped before the leak check.
		var kept []string
		for _, line := range strings.Split(out, "\n") {
			if !strings.Contains(line, "failed to push") {
				kept = append(kept, line)
			}
		}
		assertRefused(t, strings.Join(kept, "\n"), err, remote)
	})

	t.Run("refuses token in committed file", func(t *testing.T) {
		repo := newRepo(t)
		remote := newBare(t)
		commitFile(t, repo, "config.txt", "token="+ghToken+"\n")
		commitFile(t, repo, "config.txt", "token=removed\n")
		out, err := pushMain(repo, remote)
		assertRefused(t, out, err, remote)
	})

	t.Run("placeholder does not trigger", func(t *testing.T) {
		repo := newRepo(t)
		remote := newBare(t)
		placeholder := "$MSB_GITHUB_TOKEN"
		commitFile(t, repo, "config.txt", "token="+placeholder+"\n")
		out, err := pushMain(repo, remote, "GITHUB_TOKEN="+placeholder)
		if err != nil {
			t.Fatalf("placeholder push refused: %v\n%s", err, out)
		}
		if !remoteHasMain(t, remote) {
			t.Error("placeholder push did not create refs/heads/main")
		}
	})

	t.Run("delegates to the repo pre-push with stdin", func(t *testing.T) {
		repo := newRepo(t)
		remote := newBare(t)
		commitFile(t, repo, "file.txt", "content\n")
		witness := filepath.Join(t.TempDir(), "stdin")
		hook := filepath.Join(repo, ".git", "hooks", "pre-push")
		script := "#!/bin/sh\ncat > '" + witness + "'\n"
		if err := os.WriteFile(hook, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		if out, err := pushMain(repo, remote); err != nil {
			t.Fatalf("clean push with repo hook refused: %v\n%s", err, out)
		}
		data, err := os.ReadFile(witness)
		if err != nil {
			t.Fatalf("repo pre-push did not run: %v", err)
		}
		if !strings.Contains(string(data), "refs/heads/main ") {
			t.Errorf("repo pre-push lost the stdin ref lines: %q", data)
		}
	})

	t.Run("repo pre-push failure refuses the push", func(t *testing.T) {
		repo := newRepo(t)
		remote := newBare(t)
		commitFile(t, repo, "file.txt", "content\n")
		hook := filepath.Join(repo, ".git", "hooks", "pre-push")
		if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if out, err := pushMain(repo, remote); err == nil {
			t.Errorf("failing repo pre-push must refuse the push:\n%s", out)
		}
		if remoteHasMain(t, remote) {
			t.Error("refused push still created refs/heads/main")
		}
	})
}
