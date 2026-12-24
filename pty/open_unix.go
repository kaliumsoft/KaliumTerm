//go:build linux || darwin

package pty

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

type unixPTY struct {
	master *os.File
	cancel context.CancelFunc
}

func (pty *unixPTY) Write(data []byte) (int, error) {
	return pty.master.Write(data)
}

func (pty *unixPTY) Close() error {
	pty.cancel()
	return nil
}

func (pty *unixPTY) Resize(rows, cols uint16) error {
	if rows == 0 || cols == 0 {
		return fmt.Errorf("terminal size must be positive")
	}
	size := [4]uint16{rows, cols, 0, 0}
	return ptyIoctl(pty.master, syscall.TIOCSWINSZ, unsafe.Pointer(&size))
}

func OpenWithEnv(ctx context.Context, program string, args, env []string, dir string, output io.Writer) (io.WriteCloser, func() error, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, ErrUnavailable
	}
	if err != nil {
		return nil, nil, err
	}
	slavePath, err := ptySlavePath(master)
	if err != nil {
		_ = master.Close()
		return nil, nil, err
	}
	slave, err := os.OpenFile(slavePath, os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		_ = master.Close()
		return nil, nil, err
	}
	defer slave.Close()

	ctx, cancel := context.WithCancel(ctx)
	pty := &unixPTY{master: master, cancel: cancel}
	if err := pty.Resize(defaultPTYRows, defaultPTYCols); err != nil {
		cancel()
		_ = master.Close()
		return nil, nil, err
	}
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Dir, cmd.Env = dir, env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err := cmd.Start(); err != nil {
		cancel()
		_ = master.Close()
		return nil, nil, err
	}

	stop := context.AfterFunc(ctx, func() { _ = master.Close() })
	waited := make(chan error, 1)
	drain := &ptyDrain{master: master}
	go func() {
		err := cmd.Wait()
		// A background process may still hold the slave after the shell exits.
		// Give pending output time to drain without keeping the tab open indefinitely.
		drain.exited.Store(time.Now().UnixNano())
		if err := drain.arm(); err != nil {
			_ = master.Close()
		}
		waited <- err
	}()
	done := make(chan error, 1)
	go func() {
		defer cancel()
		defer stop()
		defer master.Close()
		_, readErr := io.Copy(output, drain)
		if readErr != nil && !errors.Is(readErr, syscall.EIO) &&
			!errors.Is(readErr, os.ErrDeadlineExceeded) && !errors.Is(readErr, os.ErrClosed) {
			done <- readErr
			return
		}
		processErr := <-waited
		if ctx.Err() != nil {
			processErr = nil
		}
		done <- processErr
	}()
	return pty, func() error { return <-done }, nil
}

func ptyIoctl(file *os.File, operation uintptr, argument unsafe.Pointer) error {
	raw, err := file.SyscallConn()
	if err != nil {
		return err
	}
	var result syscall.Errno
	if err := raw.Control(func(fd uintptr) {
		_, _, result = syscall.Syscall(syscall.SYS_IOCTL, fd, operation, uintptr(argument))
	}); err != nil {
		return err
	}
	if result != 0 {
		return result
	}
	return nil
}

// ptyDrain reads the master. Once the shell has exited, each read waits
// 400 ms for more output, and all of them together at most 5 s.
type ptyDrain struct {
	master *os.File
	exited atomic.Int64 // UnixNano of the exit, 0 while running
}

func (d *ptyDrain) arm() error {
	deadline := time.Now().Add(400 * time.Millisecond)
	if limit := time.Unix(0, d.exited.Load()).Add(5 * time.Second); limit.Before(deadline) {
		deadline = limit
	}
	return d.master.SetReadDeadline(deadline)
}

func (d *ptyDrain) Read(p []byte) (int, error) {
	if d.exited.Load() != 0 {
		if err := d.arm(); err != nil {
			return 0, err
		}
	}
	return d.master.Read(p)
}
