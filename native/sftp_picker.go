package native

import (
	"maps"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kaliumterm/storage"
)

// sftpChoice is a place the SFTP picker can browse: a saved SSH host, or an
// open SSH session to an address that no saved host has.
type sftpChoice struct {
	key, title, detail string
	hostID             string // saved host, for its icon
	connected          bool
	target             fileTarget
}

// sftpPicker is the state of the SFTP picker: its filter and the quick
// connect form.
type sftpPicker struct {
	open, quick *ui.Signal[bool]
	filter      *ui.Signal[string]
	destination *ui.Signal[string]
	port        *ui.Signal[string]
	problem     *ui.Signal[string]
}

func newSFTPPicker() *sftpPicker {
	return &sftpPicker{open: ui.NewSignal(false), quick: ui.NewSignal(false), filter: ui.NewSignal(""),
		destination: ui.NewSignal(""), port: ui.NewSignal(""), problem: ui.NewSignal("")}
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
		title, detail := t.title.Get(), "Open session"
		if title != destination {
			detail += " · " + destination
		}
		out = append(out, sftpChoice{key: "session:" + t.id, title: title, detail: detail,
			connected: true, target: fileTarget{Destination: destination, Port: opts.Port}})
	}
	for _, h := range a.data.Get().Hosts {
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
	_, target, err := connectRequest("SFTP", p.destination.Peek(), p.port.Peek())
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
			ui.Button("Quick connect").OnClick(func() { p.problem.Set(""); p.quick.Set(!p.quick.Peek()) })
		})
		ui.Show(p.quick.Get, func() {
			ui.Column().Style(sftpQuickStyle).Children(func() {
				ui.Text("Browse files on any SSH server.").Style(smallMuted)
				ui.Row().Style(toolbarStyle).Children(func() {
					ui.TextInput(p.destination).Placeholder("user@host or config alias").MaxLength(320).OnSubmit(a.quickSFTP).
						Label("SFTP destination").Style(s.Grow(1), s.MinWidth(160)).Focus()
					ui.TextInput(p.port).Placeholder("22").OnSubmit(a.quickSFTP).Label("Port").Style(s.Width(70))
					ui.Button("Connect").Label("Quick connect with SFTP").OnClick(a.quickSFTP)
				})
				ui.Show(func() bool { return p.problem.Get() != "" }, func() { ui.Text(p.problem.Get).Style(errorText) })
			})
		})
		ui.TextInput(p.filter).Placeholder("Search hosts").Label("Search SFTP hosts")
		ui.ScrollView().Style(sftpListStyle).Children(func() {
			ui.Dynamic(func() {
				choices := a.sftpChoices(p.filter.Get())
				if len(choices) == 0 {
					ui.Untrack(func() struct{} {
						if p.filter.Peek() != "" {
							ui.Text("No hosts match.").Style(mutedText)
						} else {
							ui.Text("No SSH hosts yet. Use Quick connect, or add a host in the Library.").Style(mutedText)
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
			ui.Button("Cancel").Label("Close SFTP").OnClick(func() { p.open.Set(false) })
		})
	})
}

func (a *nativeApp) sftpRow(c sftpChoice) {
	ui.ButtonBase().Label("Browse " + c.title).Style(splitChoice).OnClick(func() { a.browse(c) }).Children(func() {
		a.osTile(c.hostID, 28)
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Text(c.title).Style(s.MaxLines(1))
			ui.Text(c.detail).Style(smallMuted, s.MaxLines(1))
		})
		if c.connected {
			ui.Text("Connected").Style(cardBadge)
		}
	})
}

var (
	sftpListStyle  = s.Of(s.Gap(4), s.Height(320), s.Overflow(s.Scroll))
	sftpQuickStyle = s.Of(s.Gap(6), s.Padding(10), s.Radius(8), s.Background(s.Palette.Surface))
)
