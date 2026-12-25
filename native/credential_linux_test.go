package native

import (
	"context"
	"testing"

	"kaliumterm/storage"
)

func TestDeleteWithoutSecretTool(t *testing.T) {
	store, err := storage.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := &workspace{store: store, ctx: context.Background()}
	data, err := w.saveCollection("hosts", []byte(`{"label":"Box","address":"box.test"}`))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	if data, err = w.deleteRecord("hosts", data.Hosts[0].ID); err != nil || len(data.Hosts) != 0 {
		t.Fatalf("%+v, %v", data.Hosts, err)
	}
}
