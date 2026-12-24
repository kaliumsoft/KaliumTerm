package console

import (
	"os"
	"os/exec"
	"syscall"
	"unsafe"
)

// HideWindow starts a console program such as ssh or ssh-keyscan
// without a console window of its own: the GUI-subsystem executable has no
// console for it to share, so Windows would open one. Programs run in a
// pseudo console (pty/open_windows.go) do not need this.
func HideWindow(cmd *exec.Cmd) *exec.Cmd {
	const createNoWindow = 0x08000000 // CREATE_NO_WINDOW
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
	cmd.SysProcAttr.CreationFlags |= createNoWindow
	return cmd
}

// ShowFatalError shows a message box without the UI toolkit, for when the
// app itself could not run.
func ShowFatalError(title, message string) {
	t, err1 := syscall.UTF16PtrFromString(title)
	m, err2 := syscall.UTF16PtrFromString(message)
	if err1 != nil || err2 != nil {
		return
	}
	const iconError = 0x10 // MB_ICONERROR
	syscall.NewLazyDLL("user32.dll").NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), iconError)
}

// StartDetached starts cmd with no console, in a process group of its own,
// and out of the terminal's job when the job allows it, so that closing
// the terminal does not close the app.
func StartDetached(command func() *exec.Cmd) (*os.Process, error) {
	const (
		detachedProcess       = 0x00000008 // DETACHED_PROCESS
		createNewProcessGroup = 0x00000200 // CREATE_NEW_PROCESS_GROUP
		breakawayFromJob      = 0x01000000 // CREATE_BREAKAWAY_FROM_JOB
	)
	start := func(flags uint32) (*os.Process, error) {
		cmd := command()
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: flags}
		err := cmd.Start()
		return cmd.Process, err
	}
	if process, err := start(detachedProcess | createNewProcessGroup | breakawayFromJob); err == nil {
		return process, nil
	}
	// A job that forbids breaking away refuses the flag.
	return start(detachedProcess | createNewProcessGroup)
}
