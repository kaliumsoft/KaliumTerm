//go:build (!windows && !linux && !darwin) || (darwin && !cgo)

package credential

import "errors"

var errCredentialUnavailable = errors.New("native credential storage requires Windows, Linux with Secret Service, or a macOS build with cgo")

func readNativeCredential(string, string) (string, error) {
	return "", errCredentialUnavailable
}

func writeNativeCredential(string, string, string) error {
	return errCredentialUnavailable
}
