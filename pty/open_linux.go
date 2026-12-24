package pty

import (
	"os"
	"strconv"
	"syscall"
	"unsafe"
)

func ptySlavePath(master *os.File) (string, error) {
	var number uint32
	if err := ptyIoctl(master, syscall.TIOCGPTN, unsafe.Pointer(&number)); err != nil {
		return "", err
	}
	var unlock int32
	if err := ptyIoctl(master, syscall.TIOCSPTLCK, unsafe.Pointer(&unlock)); err != nil {
		return "", err
	}
	return "/dev/pts/" + strconv.FormatUint(uint64(number), 10), nil
}
