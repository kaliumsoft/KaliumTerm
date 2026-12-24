//go:build darwin || (linux && (386 || amd64 || arm || arm64 || loong64 || riscv64))

package serial

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

type serialUnixPort struct {
	*os.File
	raw  syscall.RawConn
	once sync.Once
	err  error
}

func (port *serialUnixPort) Close() error {
	port.once.Do(func() {
		_ = port.raw.Control(func(fd uintptr) { _ = serialIoctl(fd, syscall.TIOCNXCL, nil) })
		port.err = port.File.Close()
	})
	return port.err
}

func openSerialPort(config Config) (io.ReadWriteCloser, error) {
	if !strings.HasPrefix(filepath.Clean(config.Device), "/dev/") {
		return nil, fmt.Errorf("device must be a character device under /dev")
	}
	device, err := filepath.EvalSymlinks(config.Device)
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(device, "/dev/") {
		return nil, fmt.Errorf("device must be a character device under /dev")
	}
	info, err := os.Stat(device)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeCharDevice == 0 {
		return nil, fmt.Errorf("%s is not a character device", config.Device)
	}
	port, err := os.OpenFile(device, os.O_RDWR|syscall.O_NOCTTY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	raw, err := port.SyscallConn()
	if err != nil {
		_ = port.Close()
		return nil, err
	}
	var configureErr error
	if err := raw.Control(func(fd uintptr) { configureErr = configureSerialPort(fd, config) }); err != nil {
		_ = port.Close()
		return nil, err
	}
	if configureErr != nil {
		_ = port.Close()
		return nil, configureErr
	}
	return &serialUnixPort{File: port, raw: raw}, nil
}

func serialIoctl(fd uintptr, operation uintptr, argument unsafe.Pointer) error {
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, operation, uintptr(argument))
	if errno != 0 {
		return errno
	}
	return nil
}

func Devices() []string {
	ports := make([]string, 0)
	for _, pattern := range serialDevicePatterns {
		matches, _ := filepath.Glob(pattern)
		for _, path := range matches {
			if info, err := os.Stat(path); err == nil && info.Mode()&os.ModeCharDevice != 0 {
				ports = append(ports, path)
			}
		}
	}
	sort.Strings(ports)
	return ports
}
