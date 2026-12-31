//go:build (!windows && !linux && !darwin) || (darwin && !cgo)

package credential

func readNativeCredential(string, string) (string, error) {
	return "", errCredentialUnavailable
}

func writeNativeCredential(string, string, string) error {
	return errCredentialUnavailable
}
