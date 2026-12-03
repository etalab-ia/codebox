package codebox

import (
	"context"
	"fmt"
	"os"
	"time"
)

// runMSBAttachHelper executes inside the re-exec'd test binary attached to a
// real host PTY. It calls the production sdkMSBClient.AttachInteractive path
// (sb.AttachWith -> Microsandbox Rust AsyncFd terminal attach) and exits with
// the guest command's exit code.
func runMSBAttachHelper(sandbox string) int {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	code, err := (sdkMSBClient{}).AttachInteractive(
		ctx,
		sandbox,
		"/bin/sh",
		[]string{"-c", `stty size; IFS= read -r line; printf 'PTY_ECHO:%s\n' "$line"`},
		"/workspace",
	)
	if err != nil {
		fmt.Fprintf(os.Stderr, "AttachInteractive helper failed: %v\n", err)
		return 2
	}
	return code
}
