//go:build !windows && !darwin && (!linux || (!386 && !amd64 && !arm && !arm64 && !loong64 && !riscv64))

package serial

import (
	"fmt"
	"io"
	"runtime"
)

func openSerialPort(Config) (io.ReadWriteCloser, error) {
	return nil, fmt.Errorf("serial sessions are unavailable on %s/%s", runtime.GOOS, runtime.GOARCH)
}

func Devices() []string {
	return []string{}
}
