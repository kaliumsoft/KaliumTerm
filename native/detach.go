package native

import (
	"os"
	"os/exec"

	"kaliumterm/console"
)

// detachedEnv marks the copy of the app that detach starts, which runs the
// window itself.
const detachedEnv = "KALIUMTERM_DETACHED"

// detach starts the app again as a process of its own, away from the
// terminal it was started from, so that the shell gets its prompt back at
// once. It reports whether it did; then this process exits. It does not
// when this is that copy already, or when the copy cannot be started, and
// then this process shows the window itself.
func detach(args []string) bool {
	if os.Getenv(detachedEnv) != "" {
		_ = os.Unsetenv(detachedEnv) // a KaliumTerm started in one of its shells detaches too
		return false
	}
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	command := func() *exec.Cmd {
		cmd := exec.Command(exe, args...)
		cmd.Env = append(os.Environ(), detachedEnv+"=1")
		// No standard streams (nil is the null device), so that the copy
		// does not hold the terminal open.
		return cmd
	}
	process, err := console.StartDetached(command)
	if err != nil {
		return false
	}
	_ = process.Release()
	return true
}
