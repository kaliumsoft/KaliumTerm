//go:build (!windows && !linux && !darwin) || (darwin && !cgo)

package credential

import "fmt"

func ReadTermiusLocalKey() ([]byte, error) {
	return nil, fmt.Errorf("%w (macOS requires a build with cgo)", ErrTermiusKeyUnavailable)
}
