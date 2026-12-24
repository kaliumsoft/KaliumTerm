package builtin

import (
	"bytes"
	"testing"
)

func TestSOCKS(t *testing.T) {
	for _, tc := range []struct {
		request []byte
		want    string
	}{
		{[]byte{1, 127, 0, 0, 1}, "127.0.0.1:80"},
		{append(append([]byte{4}, make([]byte, 15)...), 1), "[::1]:80"},
		{append([]byte{3, 11}, []byte("remote.test")...), "remote.test:80"},
		{[]byte{2}, ""}, {[]byte{3, 0}, ""}, {[]byte{3, 10, 1}, ""},
	} {
		b := bytes.NewBuffer(append(append([]byte{5, 1, 0, 5, 1, 0}, tc.request...), 0, 80))
		got, err := socksDestination(b)
		if got != tc.want || (err == nil) != (tc.want != "") {
			t.Fatal(got, err)
		}
	}
}
