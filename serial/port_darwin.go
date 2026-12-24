package serial

import (
	"fmt"
	"syscall"
	"unsafe"
)

var serialDevicePatterns = []string{"/dev/cu.*"}

func configureSerialPort(fd uintptr, config Config) error {
	const (
		rtsCTS   = 0x30000    // CCTS_OFLOW | CRTS_IFLOW
		setSpeed = 0x80045402 // IOSSIOSPEED uses this command on both Darwin architectures.
	)
	var settings syscall.Termios
	if err := serialIoctl(fd, syscall.TIOCGETA, unsafe.Pointer(&settings)); err != nil {
		return fmt.Errorf("get terminal settings: %w", err)
	}
	settings.Iflag, settings.Oflag, settings.Lflag = 0, 0, 0
	bits := [...]uint64{syscall.CS5, syscall.CS6, syscall.CS7, syscall.CS8}
	settings.Cflag = syscall.CLOCAL | syscall.CREAD | bits[config.DataBits-5]
	settings.Ispeed, settings.Ospeed = syscall.B9600, syscall.B9600
	settings.Cc[syscall.VMIN], settings.Cc[syscall.VTIME] = 1, 0
	if config.StopBits == 2 {
		settings.Cflag |= syscall.CSTOPB
	}
	if config.Parity != "none" {
		settings.Cflag |= syscall.PARENB
		settings.Iflag |= syscall.INPCK
		if config.Parity == "odd" {
			settings.Cflag |= syscall.PARODD
		}
	}
	switch config.Flow {
	case "hardware":
		settings.Cflag |= rtsCTS
	case "software":
		settings.Iflag |= syscall.IXON | syscall.IXOFF
		settings.Cc[syscall.VSTART], settings.Cc[syscall.VSTOP] = 17, 19
	}
	if err := serialIoctl(fd, syscall.TIOCEXCL, nil); err != nil {
		return fmt.Errorf("reserve terminal: %w", err)
	}
	if err := serialIoctl(fd, syscall.TIOCSETA, unsafe.Pointer(&settings)); err != nil {
		_ = serialIoctl(fd, syscall.TIOCNXCL, nil)
		return fmt.Errorf("set terminal settings: %w", err)
	}
	if config.Baud != 9600 {
		speed := uint64(config.Baud)
		if err := serialIoctl(fd, setSpeed, unsafe.Pointer(&speed)); err != nil {
			_ = serialIoctl(fd, syscall.TIOCNXCL, nil)
			return fmt.Errorf("set baud rate: %w", err)
		}
	}
	return nil
}
