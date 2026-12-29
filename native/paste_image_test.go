package native

import (
	"reflect"
	"testing"

	"github.com/egoist/mygo/transfer"
)

func TestClipboardPNG(t *testing.T) {
	want := []byte("png")
	d := transfer.New(
		transfer.NewItem(transfer.Bytes(transfer.Text, []byte("text"))),
		transfer.NewItem(transfer.Bytes(transfer.PNG, want)),
	)
	got, ok, err := clipboardPNG(d)
	if err != nil || !ok || !reflect.DeepEqual(got, want) {
		t.Fatalf("clipboardPNG() = %q, %t, %v", got, ok, err)
	}
	if _, ok, err := clipboardPNG(transfer.TextData("text")); ok || err != nil {
		t.Fatalf("text clipboard = %t, %v", ok, err)
	}
}

func TestShellQuotePath(t *testing.T) {
	for _, test := range []struct{ name, shell, want string }{
		{"/tmp/a b.png", "bash", "'/tmp/a b.png'"},
		{"/tmp/a'b.png", "bash", "'/tmp/a'\\''b.png'"},
		{`C:\Users\me\a b.png`, "pwsh.exe", `'C:\Users\me\a b.png'`},
	} {
		if got := shellQuotePath(test.name, test.shell); got != test.want {
			t.Errorf("shellQuotePath(%q, %q) = %q, want %q", test.name, test.shell, got, test.want)
		}
	}
}
