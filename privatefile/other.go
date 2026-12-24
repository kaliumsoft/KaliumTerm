//go:build !windows

package privatefile

// restrictToOwner is a no-op: os.CreateTemp already creates files with mode 0600.
func RestrictToOwner(string) error { return nil }
