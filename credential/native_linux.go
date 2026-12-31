package credential

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
	"unicode/utf8"

	"kaliumterm/i18n"
)

func secretTool(args []string, value string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "secret-tool", args...)
	if value != "" {
		cmd.Stdin = strings.NewReader(value)
	}
	raw, err := cmd.Output()
	defer clear(raw)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 && len(exitErr.Stderr) == 0 && args[0] != "store" {
			return "", errCredentialNotFound
		}
		return "", fmt.Errorf(i18n.T("Linux Secret Service requires secret-tool and an unlocked keyring: %w"), err)
	}
	if !utf8.Valid(raw) {
		return "", errors.New(i18n.T("Secret Service credential contains invalid UTF-8"))
	}
	return string(raw), nil
}

func linuxCredentialAttributes(service, id string) []string {
	return []string{"service", service, "username", id, "target", "default"}
}

func readNativeCredential(service, id string) (string, error) {
	return secretTool(append([]string{"lookup", "--"}, linuxCredentialAttributes(service, id)...), "")
}

func writeNativeCredential(service, id, value string) error {
	attributes := linuxCredentialAttributes(service, id)
	if value == "" {
		_, err := secretTool(append([]string{"clear", "--"}, attributes...), "")
		// Without secret-tool nothing could be saved, so nothing is left to remove.
		if errors.Is(err, errCredentialNotFound) || errors.Is(err, exec.ErrNotFound) {
			return nil
		}
		return err
	}
	if len(value) >= 8192 || strings.ContainsRune(value, 0) {
		return errors.New(i18n.T("credential exceeds secret-tool input limits"))
	}
	args := append([]string{"store", "--label=KaliumTerm", "--"}, attributes...)
	// Match the application attribute on items made by earlier versions when replacing them.
	_, err := secretTool(append(args, "application", "rust-keyring"), value)
	return err
}
