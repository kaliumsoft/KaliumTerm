//go:build !windows

package console

import (
	"os"
	"os/exec"
	"syscall"
)

// HideWindow is needed only on Windows.
func HideWindow(cmd *exec.Cmd) *exec.Cmd { return cmd }

// ShowFatalError leaves the message to the log on systems where a GUI
// executable keeps its terminal output.
func ShowFatalError(title, message string) {}

// StartDetached starts cmd in a session of its own, so that closing the
// terminal sends it no hangup.
func StartDetached(command func() *exec.Cmd) (*os.Process, error) {
	cmd := command()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	err := cmd.Start()
	return cmd.Process, err
}
