package main

import (
	"os"

	"golang.org/x/sys/unix"
)

// discardPendingInput drops the bytes already queued on a terminal's input
// (#789): a stray byte would otherwise answer the next huh form before it is
// drawn, and huh erases a submitted form. Best effort: errors are ignored.
func discardPendingInput(f *os.File) {
	_ = unix.IoctlSetInt(int(f.Fd()), unix.TCFLSH, unix.TCIFLUSH)
}
