//go:build 386 || amd64 || arm || arm64 || loong64 || riscv64

package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

func TestSerialLinuxRawTransfer(t *testing.T) {
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY|syscall.O_NONBLOCK, 0)
	if err != nil {
		t.Skipf("PTY master unavailable: %v", err)
	}
	defer master.Close()
	var number uint32
	var unlock int32
	raw, err := master.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var controlErr error
	if err := raw.Control(func(fd uintptr) {
		controlErr = serialIoctl(fd, syscall.TIOCGPTN, unsafe.Pointer(&number))
		if controlErr == nil {
			controlErr = serialIoctl(fd, syscall.TIOCSPTLCK, unsafe.Pointer(&unlock))
		}
	}); err != nil {
		t.Fatal(err)
	}
	if controlErr != nil {
		t.Fatal(controlErr)
	}

	reader, writer := io.Pipe()
	defer reader.Close()
	defer writer.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	port, wait, err := openSerialWithConfig(ctx, serialConfig{Device: fmt.Sprintf("/dev/pts/%d", number), Baud: 115200}, writer)
	if err != nil {
		t.Fatal(err)
	}
	defer port.Close()
	done := make(chan error, 1)
	go func() { done <- wait() }()

	input := []byte{0, '\n', '\r', 0x04, 0x80}
	if _, err := port.Write(input); err != nil {
		t.Fatal(err)
	}
	if err := master.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	destination := make([]byte, len(input))
	if _, err := io.ReadFull(master, destination); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(destination, input) {
		t.Fatalf("serial input = %x, want %x", destination, input)
	}

	received := make(chan []byte, 1)
	go func() {
		destination := make([]byte, len(input))
		n, _ := io.ReadFull(reader, destination)
		received <- destination[:n]
	}()
	if _, err := master.Write(input); err != nil {
		t.Fatal(err)
	}
	select {
	case data := <-received:
		if !bytes.Equal(data, input) {
			t.Fatalf("serial output = %x, want %x", data, input)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("serial output was not received")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("serial read remained blocked after cancellation")
	}
}
