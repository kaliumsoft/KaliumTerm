package main

import (
	"context"
	"errors"
	"io"
	"testing"
)

func TestSerialConfigDefaults(t *testing.T) {
	got, err := (serialConfig{Device: " COM3 "}).normalized()
	if err != nil {
		t.Fatal(err)
	}
	want := serialConfig{Device: "COM3", Baud: 9600, DataBits: 8, StopBits: 1, Parity: "none", Flow: "none"}
	if got != want {
		t.Fatalf("config = %+v, want %+v", got, want)
	}
}

func TestSerialConfigRejectsInvalidSettings(t *testing.T) {
	for _, invalid := range []serialConfig{
		{},
		{Device: "COM3", Baud: 12},
		{Device: "COM3", DataBits: 9},
		{Device: "COM3", StopBits: 3},
		{Device: "COM3", Parity: "mark"},
		{Device: "COM3", Flow: "custom"},
	} {
		if _, err := invalid.normalized(); err == nil {
			t.Errorf("config %+v was accepted", invalid)
		}
	}
}

func TestSerialOpenCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if port, wait, err := openSerialWithConfig(ctx, serialConfig{Device: "COM3", Baud: 9600}, io.Discard); port != nil || wait != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("open did not return context cancellation: %v", err)
	}
}
