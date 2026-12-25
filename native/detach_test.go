package native

import (
	"os"
	"testing"
)

func TestDetachedCopyDoesNotDetachAgain(t *testing.T) {
	t.Setenv(detachedEnv, "1")
	if detach(nil) {
		t.Fatal("the detached copy started another")
	}
	if os.Getenv(detachedEnv) != "" {
		t.Fatal("its shells would keep a KaliumTerm started there attached")
	}
}
