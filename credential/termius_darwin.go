//go:build darwin && cgo

package credential

func ReadTermiusLocalKey() ([]byte, error) {
	key, err := readKeychainPassword("Termius", "localKey", 1024)
	if err != nil || len(key) == 0 {
		return nil, ErrTermiusKeyUnavailable
	}
	return key, nil
}
