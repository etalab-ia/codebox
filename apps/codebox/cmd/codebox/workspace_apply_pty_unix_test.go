//go:build !windows && !race

package main

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/creack/pty"
	"golang.org/x/term"
)

// Same !race constraint as multiselect_pty_unix_test.go: Bubble Tea 2.1.x
// races on a real PTY under the race detector.
const workspaceApplyChoicePTYEnv = "CODEBOX_TEST_APPLY_CHOICE_PTY"

// TestWorkspaceApplyMenuIgnoresPendingEnter pins #789: an Enter already
// queued on the terminal when the apply menu starts (the menu comes after a
// sandbox boot, with input pending from elsewhere) must not answer the menu.
// Without the flush, huh reads it, submits the default "Appliquer tout" and
// erases the form: every file is applied with no visible question.
func TestWorkspaceApplyMenuIgnoresPendingEnter(t *testing.T) {
	ptmx, tty, err := pty.Open()
	if err != nil {
		t.Skipf("no pty available: %v", err)
	}
	// Raw mode keeps the queued "\r" an Enter, as a terminal left in raw mode
	// by an earlier full-screen program would.
	if _, err := term.MakeRaw(int(tty.Fd())); err != nil {
		t.Fatalf("raw pty: %v", err)
	}
	if err := pty.Setsize(ptmx, &pty.Winsize{Cols: 100, Rows: 24}); err != nil {
		t.Fatalf("size pty: %v", err)
	}
	if _, err := ptmx.WriteString("\r"); err != nil {
		t.Fatalf("queue the pending Enter: %v", err)
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestWorkspaceApplyChoicePTYChild$", "-test.count=1", "-test.timeout=30s")
	cmd.Env = append(os.Environ(), workspaceApplyChoicePTYEnv+"=1", "TERM=xterm-256color")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = tty, tty, tty
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start child: %v", err)
	}
	_ = tty.Close()
	s := &multiSelectPTYSession{t: t, cmd: cmd, ptmx: ptmx, readerDone: make(chan struct{}), done: make(chan struct{})}
	t.Cleanup(s.close)
	go s.read()
	go func() {
		s.runErr = cmd.Wait()
		close(s.done)
	}()

	_ = s.waitFor("Ne rien appliquer")
	// Two steps down then Enter: the menu must still be waiting for them.
	s.write("\x1b[B\x1b[B")
	s.submit()
	s.mu.Lock()
	output := ansi.Strip(s.output.String())
	s.mu.Unlock()
	if !strings.Contains(output, "RESULT=none") {
		t.Fatalf("the apply menu took the pending Enter instead of the user's answer:\n%s", output)
	}
}

// TestWorkspaceApplyChoicePTYChild runs the real apply menu with the PTY as
// its controlling terminal.
func TestWorkspaceApplyChoicePTYChild(t *testing.T) {
	if os.Getenv(workspaceApplyChoicePTYEnv) == "" {
		t.Skip("only runs as a PTY subprocess")
	}
	choice, err := workspaceApplyChoiceFn()
	if err != nil {
		t.Fatalf("apply menu: %v", err)
	}
	fmt.Printf("RESULT=%s\n", choice)
}
