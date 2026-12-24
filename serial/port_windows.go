package serial

import (
	"fmt"
	"io"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

var (
	serialKernel          = syscall.NewLazyDLL("kernel32.dll")
	serialGetCommState    = serialKernel.NewProc("GetCommState")
	serialSetCommState    = serialKernel.NewProc("SetCommState")
	serialSetCommTimeouts = serialKernel.NewProc("SetCommTimeouts")
	serialQueryDosDevice  = serialKernel.NewProc("QueryDosDeviceW")
	serialCOMName         = regexp.MustCompile(`^COM[1-9][0-9]*$`)
)

// Field order follows the Win32 DCB structure. Flags holds the C bit fields.
type serialDCB struct {
	length, baud, flags                      uint32
	reserved, xonLimit, xoffLimit            uint16
	dataBits, parity, stopBits               byte
	xonChar, xoffChar, errorChar, eof, event byte
	reserved1                                uint16
}

type serialTimeouts struct {
	readInterval, readMultiplier, readConstant uint32
	writeMultiplier, writeConstant             uint32
}

type serialWindowsPort struct {
	mu     sync.RWMutex
	handle syscall.Handle
}

func (port *serialWindowsPort) Read(buffer []byte) (int, error) {
	port.mu.RLock()
	defer port.mu.RUnlock()
	if port.handle == syscall.InvalidHandle {
		return 0, os.ErrClosed
	}
	var count uint32
	err := syscall.ReadFile(port.handle, buffer, &count, nil)
	return int(count), err
}

func (port *serialWindowsPort) Write(buffer []byte) (int, error) {
	port.mu.RLock()
	defer port.mu.RUnlock()
	if port.handle == syscall.InvalidHandle {
		return 0, os.ErrClosed
	}
	var count uint32
	err := syscall.WriteFile(port.handle, buffer, &count, nil)
	if err == nil && int(count) < len(buffer) {
		err = io.ErrShortWrite
	}
	return int(count), err
}

func (port *serialWindowsPort) Close() error {
	port.mu.Lock()
	defer port.mu.Unlock()
	if port.handle == syscall.InvalidHandle {
		return nil
	}
	err := syscall.CloseHandle(port.handle)
	port.handle = syscall.InvalidHandle
	return err
}

func openSerialPort(config Config) (io.ReadWriteCloser, error) {
	device := strings.TrimPrefix(strings.ToUpper(config.Device), `\\.\`)
	if !serialCOMName.MatchString(device) {
		return nil, fmt.Errorf("enter a COM port such as COM3")
	}
	name, err := syscall.UTF16PtrFromString(`\\.\` + device)
	if err != nil {
		return nil, err
	}
	handle, err := syscall.CreateFile(name, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0,
		nil, syscall.OPEN_EXISTING, 0, 0)
	if err != nil {
		return nil, err
	}
	if err := configureWindowsSerial(handle, config); err != nil {
		_ = syscall.CloseHandle(handle)
		return nil, err
	}
	return &serialWindowsPort{handle: handle}, nil
}

func configureWindowsSerial(handle syscall.Handle, config Config) error {
	const (
		binary    uint32 = 1 << 0
		parity    uint32 = 1 << 1
		ctsFlow   uint32 = 1 << 2
		dtrEnable uint32 = 1 << 4
		xonFlow   uint32 = 3 << 8
		rtsEnable uint32 = 1 << 12
		rtsFlow   uint32 = 2 << 12
	)
	var settings serialDCB
	settings.length = uint32(unsafe.Sizeof(settings))
	if result, _, err := serialGetCommState.Call(uintptr(handle), uintptr(unsafe.Pointer(&settings))); result == 0 {
		return fmt.Errorf("get terminal settings: %w", err)
	}
	settings.baud = uint32(config.Baud)
	settings.dataBits = byte(config.DataBits)
	settings.stopBits = 0 // ONESTOPBIT
	if config.StopBits == 2 {
		settings.stopBits = 2 // TWOSTOPBITS
	}
	settings.flags = binary | dtrEnable | rtsEnable
	settings.parity = 0
	if config.Parity == "odd" {
		settings.flags |= parity
		settings.parity = 1
	} else if config.Parity == "even" {
		settings.flags |= parity
		settings.parity = 2
	}
	settings.xonChar, settings.xoffChar = 17, 19
	switch config.Flow {
	case "hardware":
		settings.flags = settings.flags&^rtsEnable | rtsFlow | ctsFlow
	case "software":
		settings.flags |= xonFlow
	}
	if result, _, err := serialSetCommState.Call(uintptr(handle), uintptr(unsafe.Pointer(&settings))); result == 0 {
		return fmt.Errorf("set terminal settings: %w", err)
	}
	// Read buffered bytes immediately or wait at most 10 ms for the first byte.
	// A write waits for the pending read on this synchronous handle, so the
	// wait is also the typing delay.
	// shortcut: idle ports wake 100 times a second; use FILE_FLAG_OVERLAPPED
	// I/O if that ever costs.
	// Bound writes so closing the handle can always wait for pending I/O safely.
	timeouts := serialTimeouts{
		readInterval: ^uint32(0), readMultiplier: ^uint32(0), readConstant: 10,
		writeConstant: 1000,
	}
	if result, _, err := serialSetCommTimeouts.Call(uintptr(handle), uintptr(unsafe.Pointer(&timeouts))); result == 0 {
		return fmt.Errorf("set terminal timeouts: %w", err)
	}
	return nil
}

func Devices() []string {
	ports := make([]string, 0)
	for size := 8192; size <= 1<<20; size *= 2 {
		names := make([]uint16, size)
		n, _, err := serialQueryDosDevice.Call(0, uintptr(unsafe.Pointer(&names[0])), uintptr(size))
		if err == syscall.ERROR_INSUFFICIENT_BUFFER {
			continue
		}
		if n == 0 || n > uintptr(size) {
			break
		}
		start := 0
		for end, char := range names[:n] {
			if char != 0 {
				continue
			}
			name := syscall.UTF16ToString(names[start:end])
			if serialCOMName.MatchString(name) {
				ports = append(ports, name)
			}
			start = end + 1
		}
		break
	}
	sort.Strings(ports)
	return ports
}
