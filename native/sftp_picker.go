package native

import (
	"cmp"
	"maps"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kaliumterm/i18n"
	"kaliumterm/storage"
)

// sftpChoice is a place the SFTP picker can browse: a saved SSH host, or an
// open SSH session to an address that no saved host has.
type sftpChoice struct {
	key, title, detail string
	hostID             string // saved host, for its icon
	connected          bool
	via                string // the FTP mode, "" for SFTP
	target             fileTarget
}

// sftpPicker is the state of the SFTP picker: its filter and the quick
// connect form.
type sftpPicker struct {
	open, quick *ui.Signal[bool]
	filter      *ui.Signal[string]
	destination *ui.Signal[string]
	port        *ui.Signal[string]
	mode        *ui.Signal[string] // "SFTP" or an FTP mode
	problem     *ui.Signal[string]
}

func newSFTPPicker() *sftpPicker {
	return &sftpPicker{open: ui.NewSignal(false), quick: ui.NewSignal(false), filter: ui.NewSignal(""),
		destination: ui.NewSignal(""), port: ui.NewSignal(""), mode: ui.NewSignal("SFTP"), problem: ui.NewSignal("")}
}

// openSFTP asks which host to browse with SFTP.
func (a *nativeApp) openSFTP() {
	p := a.sftp
	p.filter.Set("")
	p.problem.Set("")
	p.quick.Set(false)
	p.open.Set(true)
}

// sessionFiles is the host an SSH session can be browsed on with SFTP.
func (a *nativeApp) sessionFiles(t *tab) (fileTarget, bool) {
	opts := t.s.reconnect
	if opts.RuleID != "" {
		return fileTarget{}, false
	}
	if opts.HostID != "" {
		for _, h := range a.data.Get().Hosts {
			if h.ID == opts.HostID {
				return fileTarget{Host: h.ID}, h.Protocol == storage.ProtocolSSH || h.Protocol == ""
			}
		}
		return fileTarget{}, false
	}
	destination := opts.Destination
	if destination == "" {
		destination = opts.Address
	}
	return fileTarget{Destination: destination, Port: opts.Port}, opts.Protocol == "ssh" && destination != ""
}

// midrangeFiles is where the files of a 5250 session's host are, over SFTP,
// or over FTP.
func (a *nativeApp) midrangeFiles(t *tab, ftp bool) (fileTarget, bool) {
	opts := t.s.reconnect
	if opts.HostID != "" {
		for _, h := range a.data.Get().Hosts {
			if h.ID == opts.HostID && h.Protocol == storage.Protocol5250 {
				target := fileTarget{Host: h.ID}
				if ftp {
					target.FTP = cmp.Or(h.FTPSecurity, ftpExplicit)
				}
				return target, true
			}
		}
		return fileTarget{}, false
	}
	// Through a forward, the address is this computer's, not the host's.
	if opts.Protocol != storage.Protocol5250 || opts.ForwardID != "" || opts.Address == "" {
		return fileTarget{}, false
	}
	if ftp {
		return fileTarget{Destination: opts.Address, Port: opts.FTPPort, FTP: ftpExplicit}, true
	}
	return fileTarget{Destination: opts.Address, Port: cmp.Or(opts.SSHPort, storage.DefaultSSHPort)}, true
}

// typedPasswords are those typed in the connected sessions to target.
func (a *nativeApp) typedPasswords(target fileTarget) map[string]string {
	out := map[string]string{}
	for _, t := range a.group.tabs() {
		if of, ok := a.sessionFiles(t); ok && of == target {
			secrets, _ := t.s.loggedIn()
			maps.Copy(out, secrets)
		}
	}
	return out
}

// sftpChoices are the connected SSH sessions to unsaved addresses, then the saved
// SSH hosts, marked connected while a session to them is open, that match
// the filter.
func (a *nativeApp) sftpChoices(filter string) []sftpChoice {
	connected := map[string]bool{}
	var out []sftpChoice
	for _, t := range a.group.tabs() {
		opts := t.s.reconnect
		if t.closed.Get() || opts.RuleID != "" {
			continue
		}
		if _, ok := t.s.loggedIn(); !ok {
			continue
		}
		if opts.HostID != "" {
			connected[opts.HostID] = true
			continue
		}
		if opts.Protocol != "ssh" {
			continue
		}
		destination := opts.Destination
		if destination == "" {
			destination = opts.Address
		}
		if destination == "" {
			continue
		}
		title, detail := t.title.Get(), i18n.T("Open session")
		if title != destination {
			detail += " · " + destination
		}
		out = append(out, sftpChoice{key: "session:" + t.id, title: title, detail: detail,
			connected: true, target: fileTarget{Destination: destination, Port: opts.Port}})
	}
	for _, h := range a.data.Get().Hosts {
		if h.Protocol == storage.Protocol5250 {
			mode := cmp.Or(h.FTPSecurity, ftpExplicit)
			out = append(out,
				sftpChoice{key: "host:" + h.ID, title: h.Title(), detail: "SFTP · " + h.Address,
					hostID: h.ID, target: fileTarget{Host: h.ID}},
				sftpChoice{key: "ftp:" + h.ID, title: h.Title(), detail: mode + " · " + h.Address,
					hostID: h.ID, via: mode, target: fileTarget{Host: h.ID, FTP: mode}})
			continue
		}
		if h.Protocol != storage.ProtocolSSH && h.Protocol != "" {
			continue
		}
		out = append(out, sftpChoice{key: "host:" + h.ID, title: h.Title(), detail: hostTarget(h),
			hostID: h.ID, connected: connected[h.ID], target: fileTarget{Host: h.ID}})
	}
	filter = strings.ToLower(strings.TrimSpace(filter))
	if filter == "" {
		return out
	}
	matching := out[:0:0]
	for _, c := range out {
		if strings.Contains(strings.ToLower(c.title+" "+c.detail), filter) {
			matching = append(matching, c)
		}
	}
	return matching
}

func (a *nativeApp) browse(c sftpChoice) {
	a.sftp.open.Set(false)
	a.openFiles(c.target, c.title)
}

func (a *nativeApp) quickSFTP() {
	p := a.sftp
	_, target, err := connectRequest(p.mode.Peek(), p.destination.Peek(), p.port.Peek())
	if err != nil {
		p.problem.Set(err.Error())
		return
	}
	title := strings.TrimSpace(p.destination.Peek())
	p.destination.Set("")
	p.port.Set("")
	a.browse(sftpChoice{title: title, target: *target})
}

// sftpDialog is the SFTP picker, as Termius's: the hosts to browse, and a
// quick connect to any other.
func (a *nativeApp) sftpDialog() {
	p := a.sftp
	ui.Dialog(p.open, func(panel ui.Element) {
		panel.Label("SFTP").Style(dialogMedium)
		ui.Row().Style(toolbarStyle).Children(func() {
			ui.Text("SFTP").Style(titleStyle, s.Grow(1))
			ui.Button(i18n.T("Quick connect")).OnClick(func() { p.problem.Set(""); p.quick.Set(!p.quick.Peek()) })
		})
		ui.Show(p.quick.Get, func() {
			ui.Column().Style(sftpQuickStyle).Children(func() {
				ui.Text(i18n.T("Browse files on any SSH or FTP server.")).Style(smallMuted)
				ui.SelectNamed(p.mode, []string{"SFTP", ftpExplicit, ftpImplicit, ftpPlain}, translate).Label(i18n.T("Transfer protocol"))
				ui.Show(func() bool { return p.mode.Get() == ftpPlain }, func() {
					ui.Text(i18n.T("Plain FTP sends your password and files unencrypted.")).Style(errorText)
				})
				ui.Row().Style(toolbarStyle).Children(func() {
					ui.TextInput(p.destination).Placeholder(i18n.T("user@host or config alias")).MaxLength(320).OnSubmit(a.quickSFTP).
						Label(i18n.T("SFTP destination")).Style(s.Grow(1), s.MinWidth(160)).Focus()
					ui.TextInput(p.port).Placeholder(func() string {
						switch p.mode.Get() {
						case ftpImplicit:
							return "990"
						case ftpExplicit, ftpPlain:
							return "21"
						}
						return "22"
					}()).OnSubmit(a.quickSFTP).Label(i18n.T("Port")).Style(s.Width(70))
					ui.Button(i18n.T("Connect")).Label(func() string { return i18n.T("Quick connect with %s", i18n.T(p.mode.Get())) }).OnClick(a.quickSFTP)
				})
				ui.Show(func() bool { return p.problem.Get() != "" }, func() { ui.Text(p.problem.Get).Style(errorText) })
			})
		})
		ui.TextInput(p.filter).Placeholder(i18n.T("Search hosts")).Label(i18n.T("Search SFTP hosts"))
		ui.ScrollView().Style(sftpListStyle).Children(func() {
			ui.Dynamic(func() {
				choices := a.sftpChoices(p.filter.Get())
				if len(choices) == 0 {
					ui.Untrack(func() struct{} {
						if p.filter.Peek() != "" {
							ui.Text(i18n.T("No hosts match.")).Style(mutedText)
						} else {
							ui.Text(i18n.T("No SSH hosts yet. Use Quick connect, or add a host in the Library.")).Style(mutedText)
						}
						return struct{}{}
					})
					return
				}
				ui.Untrack(func() struct{} {
					for _, c := range choices {
						a.sftpRow(c)
					}
					return struct{}{}
				})
			})
		})
		ui.Row().Style(buttonRow).Children(func() {
			ui.Button(i18n.T("Cancel")).Label(i18n.T("Close SFTP")).OnClick(func() { p.open.Set(false) })
		})
	})
}

func (a *nativeApp) sftpRow(c sftpChoice) {
	label := i18n.T("Browse %s", c.title)
	if c.via != "" {
		label += i18n.T(" with %s", c.via)
	}
	ui.ButtonBase().Label(label).Style(splitChoice).OnClick(func() { a.browse(c) }).Children(func() {
		a.osTile(c.hostID, 28)
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Text(c.title).Style(s.MaxLines(1))
			ui.Text(c.detail).Style(smallMuted, s.MaxLines(1))
		})
		if c.connected {
			ui.Text(i18n.T("Connected")).Style(cardBadge)
		}
	})
}

var (
	sftpListStyle  = s.Of(s.Gap(4), s.Height(320), s.Overflow(s.Scroll))
	sftpQuickStyle = s.Of(s.Gap(6), s.Padding(10), s.Radius(8), s.Background(s.Palette.Surface))
)
