package pty

import (
	"bytes"
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

func ptySlavePath(master *os.File) (string, error) {
	if err := ptyIoctl(master, syscall.TIOCPTYGRANT, nil); err != nil {
		return "", err
	}
	if err := ptyIoctl(master, syscall.TIOCPTYUNLK, nil); err != nil {
		return "", err
	}
	var name [128]byte
	if err := ptyIoctl(master, syscall.TIOCPTYGNAME, unsafe.Pointer(&name)); err != nil {
		return "", err
	}
	end := bytes.IndexByte(name[:], 0)
	if end < 1 {
		return "", fmt.Errorf("invalid PTY device name")
	}
	return string(name[:end]), nil
}
