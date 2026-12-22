package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

var (
	ptyKernel           = syscall.NewLazyDLL("kernel32.dll")
	createPseudoConsole = ptyKernel.NewProc("CreatePseudoConsole")
	resizePseudoConsole = ptyKernel.NewProc("ResizePseudoConsole")
	closePseudoConsole  = ptyKernel.NewProc("ClosePseudoConsole")
	initProcessAttrs    = ptyKernel.NewProc("InitializeProcThreadAttributeList")
	updateProcessAttrs  = ptyKernel.NewProc("UpdateProcThreadAttribute")
	deleteProcessAttrs  = ptyKernel.NewProc("DeleteProcThreadAttributeList")
)

type windowsPTY struct {
	input   *os.File
	cancel  context.CancelFunc
	mu      sync.Mutex
	console syscall.Handle
}

type terminalExitStatus uint32

func (status terminalExitStatus) ExitCode() int { return int(status) }

func (status terminalExitStatus) Error() string {
	return fmt.Sprintf("terminal process exit status %d", status)
}

func (pty *windowsPTY) Write(data []byte) (int, error) {
	return pty.input.Write(data)
}

func (pty *windowsPTY) Close() error {
	pty.cancel()
	return nil
}

func (pty *windowsPTY) Resize(rows, cols uint16) error {
	if rows == 0 || cols == 0 || rows > 32767 || cols > 32767 {
		return fmt.Errorf("invalid pseudoconsole size")
	}
	pty.mu.Lock()
	defer pty.mu.Unlock()
	if pty.console == 0 {
		return os.ErrClosed
	}
	result, _, _ := resizePseudoConsole.Call(uintptr(pty.console), packConsoleSize(rows, cols))
	if int32(result) < 0 {
		return fmt.Errorf("resize pseudoconsole (HRESULT %#08x)", uint32(result))
	}
	return nil
}

func (pty *windowsPTY) closeConsole() {
	pty.mu.Lock()
	console := pty.console
	pty.console = 0
	pty.mu.Unlock()
	closePseudoConsole.Call(uintptr(console))
}

func packConsoleSize(rows, cols uint16) uintptr {
	return uintptr(uint32(rows)<<16 | uint32(cols))
}

func openPTYWithEnv(ctx context.Context, program string, args, env []string, dir string, output io.Writer) (io.WriteCloser, func() error, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if createPseudoConsole.Find() != nil {
		return nil, nil, errPTYUnavailable
	}
	hostRead, consoleWrite, err := windowsPTYPipe()
	if err != nil {
		return nil, nil, err
	}
	defer consoleWrite.Close()
	consoleRead, hostWrite, err := windowsPTYPipe()
	if err != nil {
		_ = hostRead.Close()
		return nil, nil, err
	}
	defer consoleRead.Close()

	var console syscall.Handle
	result, _, _ := createPseudoConsole.Call(packConsoleSize(defaultPTYRows, defaultPTYCols),
		consoleRead.Fd(), consoleWrite.Fd(), 0, uintptr(unsafe.Pointer(&console)))
	if int32(result) < 0 {
		_ = hostRead.Close()
		_ = hostWrite.Close()
		return nil, nil, fmt.Errorf("create pseudoconsole (HRESULT %#08x)", uint32(result))
	}
	process, err := startWindowsPTYProcess(program, args, env, dir, console)
	if err != nil {
		_ = hostRead.Close()
		closePseudoConsole.Call(uintptr(console))
		_ = hostWrite.Close()
		return nil, nil, err
	}

	ctx, cancel := context.WithCancel(ctx)
	pty := &windowsPTY{input: hostWrite, console: console, cancel: cancel}
	interrupted := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(interrupted)
		_ = syscall.TerminateProcess(process, 1)
	})
	outputDone := make(chan error, 1)
	go func() {
		_, err := io.Copy(output, hostRead)
		_ = hostRead.Close()
		if err != nil && !errors.Is(err, syscall.ERROR_BROKEN_PIPE) && !errors.Is(err, os.ErrClosed) {
			outputDone <- err
			cancel()
			return
		}
		outputDone <- nil
	}()
	done := make(chan error, 1)
	go func() {
		defer cancel()
		defer syscall.CloseHandle(process)
		_, err := syscall.WaitForSingleObject(process, syscall.INFINITE)
		if !stop() {
			<-interrupted
		}
		// On older Windows versions, shutdown can synchronously write to the output pipe.
		// The output goroutine above must keep draining it during this call.
		pty.closeConsole()
		_ = hostWrite.Close()
		outErr := <-outputDone
		if outErr != nil {
			done <- outErr
			return
		}
		if ctx.Err() != nil {
			done <- nil
			return
		}
		if err != nil {
			done <- err
			return
		}
		var code uint32
		if err := syscall.GetExitCodeProcess(process, &code); err != nil {
			done <- err
		} else if code != 0 {
			done <- terminalExitStatus(code)
		} else {
			done <- nil
		}
	}()
	return pty, func() error { return <-done }, nil
}

func windowsPTYPipe() (*os.File, *os.File, error) {
	var read, write syscall.Handle
	if err := syscall.CreatePipe(&read, &write, nil, 0); err != nil {
		return nil, nil, err
	}
	return os.NewFile(uintptr(read), "pseudoconsole read"), os.NewFile(uintptr(write), "pseudoconsole write"), nil
}

func startWindowsPTYProcess(program string, args, env []string, dir string, console syscall.Handle) (syscall.Handle, error) {
	const (
		pseudoConsoleAttribute = 0x00020016
		extendedStartupInfo    = 0x00080000
		unicodeEnvironment     = 0x00000400
	)
	path, err := exec.LookPath(program)
	if err != nil {
		return 0, err
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return 0, err
	}
	application, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	command := []string{syscall.EscapeArg(path)}
	for _, arg := range args {
		command = append(command, syscall.EscapeArg(arg))
	}
	commandLine, err := syscall.UTF16PtrFromString(strings.Join(command, " "))
	if err != nil {
		return 0, err
	}
	var directory *uint16
	if dir != "" {
		directory, err = syscall.UTF16PtrFromString(dir)
		if err != nil {
			return 0, err
		}
	}
	environment, err := windowsPTYEnvironment(env)
	if err != nil {
		return 0, err
	}

	var size uintptr
	if _, _, err := initProcessAttrs.Call(0, 1, 0, uintptr(unsafe.Pointer(&size))); size == 0 {
		return 0, fmt.Errorf("get process attributes size: %w", err)
	}
	storage := make([]byte, size)
	attributes := unsafe.Pointer(&storage[0])
	if result, _, err := initProcessAttrs.Call(uintptr(attributes), 1, 0, uintptr(unsafe.Pointer(&size))); result == 0 {
		return 0, fmt.Errorf("initialize process attributes: %w", err)
	}
	defer func() { deleteProcessAttrs.Call(uintptr(attributes)) }()
	if result, _, err := updateProcessAttrs.Call(uintptr(attributes), 0, pseudoConsoleAttribute,
		uintptr(console), unsafe.Sizeof(console), 0, 0); result == 0 {
		return 0, fmt.Errorf("set pseudoconsole process attribute: %w", err)
	}
	startup := struct {
		syscall.StartupInfo
		attributes unsafe.Pointer
	}{attributes: attributes}
	startup.Cb = uint32(unsafe.Sizeof(startup))
	// Explicit null handles make Windows attach the client's standard I/O to
	// the pseudoconsole even when the parent was launched with redirected I/O.
	startup.Flags = syscall.STARTF_USESTDHANDLES
	var info syscall.ProcessInformation
	if err := syscall.CreateProcess(application, commandLine, nil, nil, false, extendedStartupInfo|unicodeEnvironment,
		environment, directory, &startup.StartupInfo, &info); err != nil {
		return 0, err
	}
	_ = syscall.CloseHandle(info.Thread)
	return info.Process, nil
}

func windowsPTYEnvironment(env []string) (*uint16, error) {
	if env == nil {
		return nil, nil
	}
	entries := make(map[string]string, len(env))
	for _, entry := range env {
		if len(entry) == 0 {
			continue
		}
		// DOS drive entries begin with "=" and have a second "=" delimiter.
		separator := strings.IndexByte(entry[1:], '=') + 1
		if separator == 0 {
			continue
		}
		entries[strings.ToUpper(entry[:separator])] = entry
	}
	names := make([]string, 0, len(entries))
	for name := range entries {
		names = append(names, name)
	}
	sort.Strings(names)
	var block []uint16
	for _, name := range names {
		value, err := syscall.UTF16FromString(entries[name])
		if err != nil {
			return nil, err
		}
		block = append(block, value...)
	}
	if len(block) == 0 {
		block = append(block, 0)
	}
	block = append(block, 0)
	return &block[0], nil
}
