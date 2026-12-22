package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

type serialConfig struct {
	Device   string
	Baud     int
	DataBits int
	StopBits int
	Parity   string
	Flow     string
}

func (config serialConfig) normalized() (serialConfig, error) {
	config.Device = strings.TrimSpace(config.Device)
	if config.Device == "" {
		return config, errors.New("enter a serial device")
	}
	if config.Baud == 0 {
		config.Baud = 9600
	}
	if config.Baud < 50 || config.Baud > 4_000_000 {
		return config, errors.New("serial baud must be between 50 and 4000000")
	}
	if config.DataBits == 0 {
		config.DataBits = 8
	}
	if config.DataBits < 5 || config.DataBits > 8 {
		return config, errors.New("serial data bits must be between 5 and 8")
	}
	if config.StopBits == 0 {
		config.StopBits = 1
	}
	if config.StopBits != 1 && config.StopBits != 2 {
		return config, errors.New("serial stop bits must be 1 or 2")
	}
	config.Parity = strings.ToLower(config.Parity)
	switch config.Parity {
	case "", "none":
		config.Parity = "none"
	case "even", "odd":
	default:
		return config, errors.New("serial parity must be none, even, or odd")
	}
	config.Flow = strings.ToLower(config.Flow)
	switch config.Flow {
	case "", "none":
		config.Flow = "none"
	case "hardware", "software":
	default:
		return config, errors.New("serial flow control must be none, hardware, or software")
	}
	return config, nil
}

func openSerialWithConfig(ctx context.Context, config serialConfig, output io.Writer) (io.WriteCloser, func() error, error) {
	config, err := config.normalized()
	if err != nil {
		return nil, nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	port, err := openSerialPort(config)
	if err != nil {
		return nil, nil, fmt.Errorf("open serial port: %w", err)
	}
	stop := context.AfterFunc(ctx, func() { _ = port.Close() })
	wait := func() error {
		defer stop()
		defer port.Close()
		_, err := io.Copy(output, port)
		if ctx.Err() != nil || errors.Is(err, os.ErrClosed) {
			return nil
		}
		return err
	}
	return port, wait, nil
}
