//go:build (!windows && !linux && !darwin) || (darwin && !cgo)

package credential

import (
	"fmt"

	"kaliumterm/i18n"
)

func ReadTermiusLocalKey() ([]byte, error) {
	return nil, fmt.Errorf(i18n.T("%w (macOS requires a build with cgo)"), ErrTermiusKeyUnavailable)
}
