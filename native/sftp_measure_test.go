package native

import (
	"bytes"
	"context"
	"fmt"
	"golang.org/x/crypto/ssh"
	"io"
	tr "kaliumterm/internal/sshtransport"
	"kaliumterm/internal/sshtransport/builtin"
	"net"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
)

// KALIUMTERM_MEASURE_SFTP=1 go test -v ./native -run '^TestLoginWithOpenSSH$' -count=1
func measureSFTP(t *testing.T, w *workspace, target fileTarget, key string, hostKey []byte, dir string) {
	pub, _, _, _, err := ssh.ParseAuthorizedKey(hostKey)
	if err != nil {
		t.Fatal(err)
	}
	user, _, _ := cutUser(target.Destination)
	o := tr.Options{User: user, Host: "127.0.0.1", Port: target.Port, KeyPath: key}
	var prompts atomic.Int32
	ask := func(context.Context, string, bool) (string, bool) { prompts.Add(1); return "pass phrase", true }
	b := builtin.Backend{Verify: func(_ context.Context, _ tr.Options, _ net.Addr, k ssh.PublicKey) error {
		if !bytes.Equal(k.Marshal(), pub.Marshal()) {
			return fmt.Errorf("wrong host key")
		}
		return nil
	}, Secret: func(context.Context, tr.Options, bool) (string, error) { prompts.Add(1); return "pass phrase", nil }}
	term, err := b.Terminal(t.Context(), o, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	data := randomBytes(16 << 20)
	name := filepath.Join(dir, "transfer")
	methods := []string{"openssh", "builtin", "reuse"}
	for i := range 5 {
		for j := range methods {
			method := methods[(i+j)%len(methods)]
			t.Run("measure-"+method, func(t *testing.T) {
				prompts.Store(0)
				runtime.GC()
				var before, after runtime.MemStats
				runtime.ReadMemStats(&before)
				start := time.Now()
				var c *sftpClient
				if method == "openssh" {
					f := w.newFileSession(t.Context(), target)
					defer f.Close()
					f.ask = ask
					conn, err := f.connect()
					if err != nil {
						t.Fatal(err)
					}
					c = conn.client
				} else {
					var wire io.ReadWriteCloser
					var err error
					if method == "reuse" {
						wire, err = term.(interface {
							OpenFiles(context.Context) (io.ReadWriteCloser, error)
						}).OpenFiles(t.Context())
					} else {
						wire, err = b.SFTP(t.Context(), o, io.Discard)
					}
					if err != nil {
						t.Fatal(err)
					}
					defer wire.Close()
					c, err = newSFTPClient(wire)
					if err != nil {
						t.Fatal(err)
					}
				}
				elapsed := time.Since(start)
				runtime.ReadMemStats(&after)
				if (method == "reuse" && prompts.Load() != 0) || (method != "reuse" && prompts.Load() != 1) {
					t.Fatalf("unexpected key prompts %d", prompts.Load())
				}
				start = time.Now()
				if err := c.Upload(name, bytes.NewReader(data), 0600); err != nil {
					t.Fatal(err)
				}
				upload := time.Since(start)
				buf := bytes.NewBuffer(make([]byte, 0, len(data)))
				start = time.Now()
				if err := c.Download(name, buf); err != nil {
					t.Fatal(err)
				}
				download := time.Since(start)
				if !bytes.Equal(data, buf.Bytes()) {
					t.Fatal("transfer mismatch")
				}
				t.Logf("%s open_ms=%.2f prompts=%d Go_alloc_KiB=%d upload_MiBs=%.2f download_MiBs=%.2f", method, elapsed.Seconds()*1000, prompts.Load(), (after.TotalAlloc-before.TotalAlloc)/1024, 16/upload.Seconds(), 16/download.Seconds())
			})
		}
	}
}
