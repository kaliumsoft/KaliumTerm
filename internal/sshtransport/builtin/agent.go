package builtin

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"runtime"
	"time"
)

func openAgent(ctx context.Context, timeout time.Duration) (io.ReadWriteCloser, error) {
	if runtime.GOOS == "windows" {
		return os.OpenFile("\\\\.\\pipe\\openssh-ssh-agent", os.O_RDWR, 0)
	}
	socket := os.Getenv("SSH_AUTH_SOCK")
	if socket == "" {
		return nil, errors.New("SSH_AUTH_SOCK is unset. Start an SSH agent or disable it for this profile")
	}
	return (&net.Dialer{Timeout: timeout}).DialContext(ctx, "unix", socket)
}
