package builtin

import (
	"slices"
	"testing"
)

func TestPreferKnown(t *testing.T) {
	algorithms := []string{"cert", "rsa-sha2-256", "rsa-sha2-512", "ecdsa-sha2-nistp256", "ssh-ed25519"}
	for _, tc := range []struct{ types, want []string }{
		{nil, algorithms},
		{[]string{"ssh-ed25519"}, []string{"ssh-ed25519", "cert", "rsa-sha2-256", "rsa-sha2-512", "ecdsa-sha2-nistp256"}},
		{[]string{"ssh-rsa"}, []string{"rsa-sha2-256", "rsa-sha2-512", "cert", "ecdsa-sha2-nistp256", "ssh-ed25519"}},
	} {
		if got := preferKnown(slices.Clone(algorithms), tc.types); !slices.Equal(got, tc.want) {
			t.Errorf("%v: %v, want %v", tc.types, got, tc.want)
		}
	}
}
