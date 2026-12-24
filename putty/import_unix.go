//go:build !windows

package putty

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
)

func loadPuttySessions() ([]puttySession, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("find home folder: %w", err)
	}
	dir := filepath.Join(home, ".putty", "sessions")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read PuTTY sessions: %w", err)
	}
	var sessions []puttySession
	for _, entry := range entries {
		if !entry.Type().IsRegular() {
			continue
		}
		file, err := os.Open(filepath.Join(dir, entry.Name()))
		if err != nil {
			continue
		}
		const maxSize = 1 << 20
		raw, err := io.ReadAll(io.LimitReader(file, maxSize+1))
		_ = file.Close()
		if err == nil && len(raw) <= maxSize {
			sessions = append(sessions, puttySession{
				name: decodePuttyName(entry.Name()), values: parsePuttyFile(string(raw)),
			})
		}
	}
	return sessions, nil
}
