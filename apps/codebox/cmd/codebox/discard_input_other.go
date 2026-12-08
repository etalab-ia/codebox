//go:build !darwin && !linux

package main

import "os"

// discardPendingInput is a no-op where no input flush is wired (#789).
func discardPendingInput(*os.File) {}
