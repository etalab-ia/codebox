// Package e2e holds black-box, real-binary end-to-end user-journey tests for
// the codebox CLI. Unix PTY journeys live in pty_journeys_unix_test.go.
//
// Every journey test is named TestE2E…. Run them from the repository root with:
//
//	go -C apps/codebox test -v -count=1 -run 'TestE2E' ./tests/e2e
package e2e
