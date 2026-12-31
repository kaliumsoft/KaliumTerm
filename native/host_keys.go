package native

import (
	"context"
	"maps"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"golang.org/x/crypto/ssh"

	"kaliumterm/i18n"
	tr "kaliumterm/internal/sshtransport"
	"kaliumterm/storage"
)

// hostKeyRequest asks what to do about an SSH connection that ended on an
// unknown or changed host key: save the key, replace the saved ones, or
// leave the connection failed.
type hostKeyRequest struct {
	problem hostKeyProblem
	options sessionOptions // what the connection was made with
	retry   func()         // connects again once the key is saved
	// saved is set when KaliumTerm has keys saved for the host.
	saved bool
}

func (r *hostKeyRequest) name() string {
	if r.problem.Changed || r.options.presentedKey != "" || r.problem.Port != 22 {
		return "[" + r.problem.Host + "]:" + strconv.Itoa(int(r.problem.Port))
	}
	return r.problem.Host
}

// checkHostKey asks about t's session if it ended on its host key.
// The session's output is also what the remote side printed, so the
// problem is only trusted when it names the host or a jump host the
// session itself connected to, as OpenSSH resolves them.
func (a *nativeApp) checkHostKey(t *tab) {
	if len(t.s.sshProbe) == 0 {
		return
	}
	sess := t.s
	options := sess.prepared
	t.s.mu.Lock()
	problem, found := detectHostKeyProblem(t.s.output)
	if t.s.login != nil {
		options.typed = maps.Clone(t.s.login.secrets)
	}
	t.s.mu.Unlock()
	if !found {
		return
	}
	request := &hostKeyRequest{problem: problem, options: options, retry: func() {
		if a := t.app; a.tab(t.id) == t && t.s == sess {
			a.reconnect(t, func() {})
		}
	}}
	a.raiseHostKey(func() *ui.Signal[*hostKeyRequest] { return t.app.hostKey }, request, sess.sshProbe, func() bool {
		if t.app.tab(t.id) != t || t.s != sess {
			return false
		}
		t.app.cancelAutoClose(t)
		t.keyReview.Set(request)
		return t.app.hostKey.Peek() == nil
	})
}

// raiseHostKey shows r in the window of shown, once its problem proves to be
// about a host the connection was for. probe holds the destination's
// `ssh -G` arguments. wanted runs last, on the main thread.
func (a *nativeApp) raiseHostKey(shown func() *ui.Signal[*hostKeyRequest], r *hostKeyRequest, probe []string, wanted func() bool) {
	resolve := a.resolveSSHTargets
	if resolve == nil {
		resolve = resolveSSHTargets
	}
	go func() {
		ctx, cancel := context.WithTimeout(a.w.ctx, 5*time.Second)
		defer cancel()
		targets := resolve(ctx, probe)
		for _, jump := range r.options.jumps {
			targets = append(targets, resolve(ctx, jump.probe())...)
		}
		if !problemMatchesTargets(r.problem, targets) {
			return
		}
		a.update(func() {
			r.saved = a.w.savedHostKeys(r.problem.Host, r.problem.Port)
			if wanted() {
				shown().Set(r)
			}
		})
	}()
}

func (a *nativeApp) hostKeyDialog(shown *ui.Signal[*hostKeyRequest]) {
	ui.DialogFor(shown, func(r *hostKeyRequest, panel ui.Element) {
		title := i18n.T("Unknown host key for %s", r.name())
		message := i18n.T("KaliumTerm has no saved key for this host, so the connection was refused. Compare these fingerprints with the ones the server's administrator gives you before trusting them.")
		if r.problem.Changed {
			title = i18n.T("The host key for %s has changed", r.name())
			message = i18n.T("The server sent a different key from the one saved. Someone may be intercepting the connection, or the server may have been reinstalled. Replace the saved key only if the server's administrator confirms the new fingerprint.")
		}
		panel.Label(title).Style(s.Width(520), s.Gap(12))
		ui.Text(title).Style(titleStyle)
		ui.Text(message)
		previous := ui.NewSignal("")
		if r.problem.Changed {
			ui.Text(i18n.T("Previously saved")).Style(titleStyle)
			ui.Text(previous).Style(s.Font(terminalFonts), smallMuted)
			ui.Text(i18n.T("Presented by the server")).Style(titleStyle)
			if r.problem.Fingerprint == "" {
				ui.Text(i18n.T("OpenSSH did not provide a fingerprint."))
			} else {
				ui.Text(r.problem.KeyType+"  "+r.problem.Fingerprint).Style(s.Font(terminalFonts), smallMuted)
			}
		}
		keys := ui.NewSignalFunc([]scannedHostKey(nil), nil)
		status := ui.NewSignal(i18n.T("Scanning the host's keys…"))
		busy := ui.NewSignal(true)
		ctx, cancel := context.WithCancel(a.w.ctx)
		ui.OnCleanup(cancel)
		c := ui.Current()
		go func() {
			if r.problem.Changed {
				files, _ := standardTrustFiles()
				target := tr.Options{Host: r.problem.Host, Port: r.problem.Port}
				var fingerprints []string
				for _, key := range knownPublicKeys(target, a.w.snapshot().KnownHosts, files) {
					fingerprints = append(fingerprints, key.Type()+"  "+ssh.FingerprintSHA256(key))
				}
				if len(fingerprints) == 0 {
					fingerprints = append(fingerprints, i18n.T("Fingerprint unavailable. Check your SSH known hosts."))
				}
				c.Post(func() {
					if ctx.Err() == nil {
						previous.Set(strings.Join(fingerprints, "\n"))
					}
				})
			}
			var scanned []scannedHostKey
			var err error
			if r.options.presentedKey != "" {
				scanned = []scannedHostKey{{KnownHost: storage.KnownHost{Host: r.problem.Host, Port: r.problem.Port, Key: r.options.presentedKey}, Fingerprint: r.problem.Fingerprint}}
			} else {
				scanned, err = a.scanKeys(ctx, r.problem, r.options)
			}
			c.Post(func() {
				if ctx.Err() != nil {
					return
				}
				busy.Set(false)
				if err != nil {
					status.Set(err.Error())
					return
				}
				status.Set("")
				keys.Set(scanned)
			})
		}()
		ui.Show(func() bool { return status.Get() != "" }, func() {
			ui.Text(status).Role(ui.RoleStatus).Style(mutedText)
		})
		ui.Column().Style(s.Gap(4)).Children(func() {
			ui.Dynamic(func() {
				if r.problem.Changed {
					return
				}
				for _, key := range keys.Get() {
					ui.Text(strings.Fields(key.Key)[0]+"  "+key.Fingerprint).Style(s.Font(terminalFonts), smallMuted)
				}
			})
		})
		trust := func(replace bool) {
			scanned := keys.Peek()
			busy.Set(true)
			status.Set(i18n.T("Saving…"))
			go func() {
				data, err := a.w.trustHostKeys(r.problem.Host, r.problem.Port, scanned, replace)
				a.update(func() {
					busy.Set(false)
					if err != nil {
						status.Set(err.Error())
						return
					}
					a.data.Set(data)
					if shown.Peek() == r {
						shown.Set(nil)
					}
					r.retry()
				})
			}()
		}
		unavailable := func() bool { return busy.Get() || len(keys.Get()) == 0 }
		ui.Row().Style(buttonRow).Children(func() {
			ui.Button(i18n.T("Don't connect")).OnClick(func() { shown.Set(nil) })
			if r.saved || r.problem.Changed {
				replace := ui.PrimaryButton(i18n.T("Replace and connect")).Disabled(unavailable).Tooltip(i18n.T("Available only after the new key matches the server fingerprint and no save is in progress."))
				if r.problem.Changed {
					replace.Style(s.Background(s.Palette.Danger))
				}
				replace.OnClick(func() { trust(true) })
			}
			if !r.problem.Changed {
				ui.PrimaryButton(i18n.T("Save and connect")).Disabled(unavailable).OnClick(func() { trust(false) })
			}
		})
	})
}
