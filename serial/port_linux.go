//go:build 386 || amd64 || arm || arm64 || loong64 || riscv64

package serial

import (
	"fmt"
	"syscall"
	"unsafe"
)

var serialDevicePatterns = []string{
	"/dev/ttyS*", "/dev/ttyUSB*", "/dev/ttyACM*", "/dev/ttyAMA*",
	"/dev/ttyTHS*", "/dev/rfcomm*", "/dev/serial/by-id/*",
}

// Linux's asm-generic termios2 ABI accepts numeric baud rates directly.
type serialTermios2 struct {
	input, output, control, local uint32
	line                          uint8
	characters                    [19]uint8
	inputSpeed, outputSpeed       uint32
}

func configureSerialPort(fd uintptr, config Config) error {
	const (
		readSettings  = 0x802c542a // TCGETS2
		writeSettings = 0x402c542b // TCSETS2
		numericSpeed  = 0x1000     // BOTHER
		rtsCTS        = 0x80000000 // CRTSCTS
	)
	var settings serialTermios2
	if err := serialIoctl(fd, readSettings, unsafe.Pointer(&settings)); err != nil {
		return fmt.Errorf("get terminal settings: %w", err)
	}
	settings.input, settings.output, settings.local = 0, 0, 0
	bits := [...]uint32{syscall.CS5, syscall.CS6, syscall.CS7, syscall.CS8}
	settings.control = syscall.CLOCAL | syscall.CREAD | numericSpeed | bits[config.DataBits-5]
	settings.inputSpeed, settings.outputSpeed = uint32(config.Baud), uint32(config.Baud)
	settings.characters[syscall.VMIN], settings.characters[syscall.VTIME] = 1, 0
	if config.StopBits == 2 {
		settings.control |= syscall.CSTOPB
	}
	if config.Parity != "none" {
		settings.control |= syscall.PARENB
		settings.input |= syscall.INPCK
		if config.Parity == "odd" {
			settings.control |= syscall.PARODD
		}
	}
	switch config.Flow {
	case "hardware":
		settings.control |= rtsCTS
	case "software":
		settings.input |= syscall.IXON | syscall.IXOFF
		settings.characters[syscall.VSTART], settings.characters[syscall.VSTOP] = 17, 19
	}
	if err := serialIoctl(fd, syscall.TIOCEXCL, nil); err != nil {
		return fmt.Errorf("reserve terminal: %w", err)
	}
	if err := serialIoctl(fd, writeSettings, unsafe.Pointer(&settings)); err != nil {
		_ = serialIoctl(fd, syscall.TIOCNXCL, nil)
		return fmt.Errorf("set terminal settings: %w", err)
	}
	return nil
}
