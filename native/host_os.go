package native

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kaliumterm/i18n"
	"kaliumterm/storage"
)

// serverIcon is the icon of a host whose system is not known.
var serverIcon = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="#000" stroke-width="2" stroke-linecap="round">` +
	`<rect x="3" y="4" width="18" height="7" rx="2"/><rect x="3" y="13" width="18" height="7" rx="2"/>` +
	`<path d="M7 7.5h.01M7 16.5h.01M11 7.5h6M11 16.5h6"/></svg>`))

// osTile shows a host's system as a tile of its color with its monogram,
// or a server icon while it is not known.
func (a *nativeApp) osTile(hostID string, size float32) {
	system, known := systemByID(a.home.systems.Peek()[hostID].OS)
	tile := ui.Row().Role(ui.RoleImage).Style(s.Width(size), s.Height(size), s.Radius(size/4), s.Align(s.Center), s.Justify(s.Center))
	if !known {
		tile.Label(i18n.T("Unknown system")).Style(s.Background(s.Palette.SurfacePressed), s.TextColor(s.Palette.TextMuted)).Children(func() {
			ui.Icon(serverIcon).Style(s.Width(size*0.55), s.Height(size*0.55))
		})
		return
	}
	tile.Label(system.Label).Tooltip(system.Label).Style(s.Background(s.Hex(system.Color))).Children(func() {
		ui.Text(system.Monogram).Style(s.TextColor(s.Hex("#ffffff")), s.FontWeight(s.Bold), s.FontSize(size*0.38))
	})
}

// detectSystem reads a host session's banner for its system, a few seconds
// in and else once it ended, and saves what it finds.
func (a *nativeApp) detectSystem(sess *session) {
	hostID := sess.reconnect.HostID
	// A printer session shows our own status text, not the host's banner.
	_, printer := sess.input.(printerInput)
	if printer || hostID == "" || sess.reconnect.RuleID != "" {
		return
	}
	go func() {
		check := func() bool {
			system := detectHostOS(sess.banner())
			if system == "" {
				return false
			}
			if systems, err := a.w.setHostOS(hostID, system, false); err == nil {
				a.update(func() { a.home.systems.Set(systems) })
			}
			return true
		}
		select {
		case <-time.After(4 * time.Second):
		case <-sess.done:
		}
		if !check() {
			<-sess.done
			check()
		}
	}()
}

// chooseSystem sets the icon of a host; "" goes back to detecting it.
func (a *nativeApp) chooseSystem(hostID, system string) {
	go func() {
		systems, err := a.w.setHostOS(hostID, system, true)
		a.update(func() {
			if err != nil {
				a.report(err)
				return
			}
			a.home.systems.Set(systems)
		})
	}()
}

// hostMenu is the menu of a host's card.
func (a *nativeApp) hostMenu(host storage.Host) func(m *ui.Menu) {
	return func(m *ui.Menu) {
		m.Item(i18n.T("Connect")).OnClick(func() { a.connectHost(host.ID) })
		m.Item(i18n.T("Edit host")).OnClick(func() {
			for _, r := range records(a.data.Peek(), "hosts") {
				if text(r["id"]) == host.ID {
					a.editRecord("hosts", r)
				}
			}
		})
		m.Separator()
		a.iconMenu(m, host.ID)
	}
}

// iconMenu adds the Icon submenu, which chooses the system a host shows.
func (a *nativeApp) iconMenu(m *ui.Menu, hostID string) {
	current := a.home.systems.Peek()[hostID]
	m.Submenu(i18n.T("Icon"), func(m *ui.Menu) {
		automatic := i18n.T("Detect automatically")
		if system, ok := systemByID(current.OS); ok && !current.Chosen {
			automatic += " (" + system.Label + ")"
		}
		m.Item(automatic).Radio(!current.Chosen).OnClick(func() { a.chooseSystem(hostID, "") })
		m.Separator()
		for _, system := range hostSystems {
			m.Item(system.Label).Radio(current.Chosen && current.OS == system.ID).
				OnClick(func() { a.chooseSystem(hostID, system.ID) })
		}
	})
}
