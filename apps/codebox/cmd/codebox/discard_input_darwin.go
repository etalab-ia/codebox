package main

import (
	"os"

	"golang.org/x/sys/unix"
)

// discardPendingInput drops the bytes already queued on a terminal's input
// (#789): a stray byte would otherwise answer the next huh form before it is
// drawn, and huh erases a submitted form. Best effort: errors are ignored.
// TIOCFLUSH takes the queue to flush; TCIFLUSH is FREAD on Darwin.
func discardPendingInput(f *os.File) {
	_ = unix.IoctlSetPointerInt(int(f.Fd()), unix.TIOCFLUSH, unix.TCIFLUSH)
}
