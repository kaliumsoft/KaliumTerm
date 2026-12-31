package native

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kaliumterm/i18n"
	"kaliumterm/storage"
)

// The home screen shows the Library's hosts as cards while no session is
// open: sorted by last use unless the user picks another order, and in
// their groups if asked.

var (
	sortLastUsed = i18n.K("Last used")
	sortName     = i18n.K("Name")
	sortAddress  = i18n.K("Address")
	sortGroup    = i18n.K("Group")
)

var homeSorts = []string{sortLastUsed, sortName, sortAddress, sortGroup}

type homeState struct {
	sort *ui.Signal[string]
	// used is when each host was connected to in this run; the session
	// logs give the times before it.
	used *ui.Signal[map[string]time.Time]
	// systems are the hosts' systems, which their icons show.
	systems *ui.Signal[map[string]hostOSRecord]
}

func newHomeState(systems map[string]hostOSRecord) *homeState {
	return &homeState{sort: ui.NewSignal(sortLastUsed),
		used: ui.NewSignalFunc(map[string]time.Time{}, nil), systems: ui.NewSignalFunc(systems, nil)}
}

// markUsed records a connection to a saved host.
func (a *nativeApp) markUsed(hostID string) {
	if hostID == "" {
		return
	}
	a.home.used.Update(func(used map[string]time.Time) map[string]time.Time {
		next := make(map[string]time.Time, len(used)+1)
		for id, at := range used {
			next[id] = at
		}
		next[hostID] = time.Now()
		return next
	})
}

func hostTarget(h storage.Host) string {
	target := sshDestination(h.Username, h.Address)
	if h.Port != 0 && h.Port != storage.DefaultSSHPort {
		if address := strings.Trim(h.Address, "[]"); strings.Contains(address, ":") {
			target = strings.TrimSuffix(target, address) + "[" + address + "]"
		}
		target += ":" + strconv.Itoa(int(h.Port))
	}
	return target
}

// lastUsed returns when each host was last connected to: from the
// session logs, which name a host session by the host's label and its
// destination, and from the connections of this run.
func lastUsed(data storage.Data, used map[string]time.Time) map[string]time.Time {
	// Parse and index the log by title once; each host then reads its own entries.
	type use struct {
		at     time.Time
		target string
	}
	byTitle := make(map[string][]use)
	for _, entry := range data.Logs {
		if started, err := time.Parse(time.RFC3339, entry.Started); err == nil {
			byTitle[entry.Title] = append(byTitle[entry.Title], use{started, entry.Target})
		}
	}
	last := make(map[string]time.Time, len(data.Hosts))
	for _, h := range data.Hosts {
		title := h.Title()
		if h.Label == "" && h.Protocol != storage.ProtocolLocal {
			title = sshDestination(h.Username, h.Address)
		}
		for _, u := range byTitle[title] {
			if u.target != "" && !strings.EqualFold(targetAddress(u.target), strings.Trim(h.Address, "[]")) {
				continue
			}
			if u.at.After(last[h.ID]) {
				last[h.ID] = u.at
			}
		}
		if at, ok := used[h.ID]; ok && at.After(last[h.ID]) {
			last[h.ID] = at
		}
	}
	return last
}

// targetAddress is the address of a session target such as "user@host",
// "user@[2001:db8::1]:2222" or "host:22", without user, brackets or port.
func targetAddress(target string) string {
	if i := strings.LastIndex(target, "@"); i >= 0 {
		target = target[i+1:]
	}
	if strings.HasPrefix(target, "[") {
		if j := strings.Index(target, "]"); j > 0 {
			return target[1:j]
		}
		return target
	}
	if strings.Count(target, ":") == 1 {
		target = target[:strings.Index(target, ":")]
	}
	return target
}

// sortHosts orders hosts by: the most recently used first (never used
// last), name, address, or group (ungrouped last), each then by name.
func sortHosts(hosts []storage.Host, by string, last map[string]time.Time) []storage.Host {
	sorted := slices.Clone(hosts)
	byName := func(x, y storage.Host) int {
		return cmp.Or(cmp.Compare(strings.ToLower(x.Title()), strings.ToLower(y.Title())), cmp.Compare(x.ID, y.ID))
	}
	slices.SortStableFunc(sorted, func(x, y storage.Host) int {
		switch by {
		case sortLastUsed:
			if order := last[y.ID].Compare(last[x.ID]); order != 0 {
				return order
			}
		case sortAddress:
			if order := cmp.Or(cmp.Compare(strings.ToLower(x.Address), strings.ToLower(y.Address)), cmp.Compare(x.Port, y.Port)); order != 0 {
				return order
			}
		case sortGroup:
			if order := compareGroups(x.Group, y.Group); order != 0 {
				return order
			}
		}
		return byName(x, y)
	})
	return sorted
}

// compareGroups orders group names, the hosts in none last.
func compareGroups(x, y string) int {
	x, y = strings.TrimSpace(x), strings.TrimSpace(y)
	switch {
	case x == y:
		return 0
	case x == "":
		return 1
	case y == "":
		return -1
	}
	return cmp.Compare(strings.ToLower(x), strings.ToLower(y))
}

// hostGroups splits sorted hosts into their groups, in group order, the
// order within each kept.
func hostGroups(hosts []storage.Host) (names []string, members map[string][]storage.Host) {
	members = make(map[string][]storage.Host)
	for _, h := range hosts {
		group := strings.TrimSpace(h.Group)
		if _, ok := members[group]; !ok {
			names = append(names, group)
		}
		members[group] = append(members[group], h)
	}
	slices.SortStableFunc(names, compareGroups)
	return names, members
}

func usedText(at time.Time, now time.Time) string {
	if at.IsZero() {
		return i18n.T("Never used")
	}
	switch since := now.Sub(at); {
	case since < time.Minute:
		return i18n.T("Used just now")
	case since < time.Hour:
		return i18n.T("Used %d min ago", int(since/time.Minute))
	case since < 24*time.Hour:
		return i18n.T("Used %d h ago", int(since/time.Hour))
	case since < 30*24*time.Hour:
		return i18n.T("Used %d d ago", int(since/(24*time.Hour)))
	}
	return i18n.T("Used %s", at.Format(i18n.T("2 Jan 2006")))
}

var (
	homeStyle      = s.Of(s.Width(s.Fill), s.Height(s.Fill), s.Padding(20, 24), s.Gap(14))
	homeCards      = s.Of(s.Direction(s.Horizontal), s.Wrap(true), s.Gap(12), s.GapY(12))
	homeGroupTitle = s.Of(s.FontWeight(s.Semibold), s.Padding(6, 0, 0, 0))
	cardStyle      = s.Of(s.Width(236), s.Gap(4), s.Padding(12, 14), s.Radius(10), s.Background(s.Palette.Surface),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Cursor(s.CursorPointer),
		s.Hover(s.BorderColor(s.Palette.Accent), s.Background(s.Palette.SurfaceHover)))
	cardTitle = s.Of(s.FontWeight(s.Semibold), s.FontSize(14), s.SingleLine(true))
	cardBadge = s.Of(s.Padding(1, 8), s.Radius(8), s.FontSize(11), s.Background(s.Palette.SurfacePressed), s.TextColor(s.Palette.Accent))
)

// homeView shows the empty workspace: the hosts to connect to, or how to
// start.
func (a *nativeApp) homeView() {
	ui.Dynamic(func() {
		hosts := a.data.Get().Hosts
		if len(hosts) == 0 {
			ui.Untrack(func() struct{} { a.homeEmpty(); return struct{}{} })
			return
		}
		ui.Untrack(func() struct{} { a.homeHosts(); return struct{}{} })
	})
}

func (a *nativeApp) homeEmpty() {
	ui.Column().Style(emptyStyle).Children(func() {
		ui.Text(i18n.T("Open a session")).Style(titleStyle)
		ui.Text(i18n.T("Start a local shell or connect to an SSH host.")).Style(mutedText)
		ui.Row().Style(s.Gap(8), s.Padding(8, 0, 0, 0)).Children(func() {
			ui.Button(i18n.T("Add host")).OnClick(func() { a.editRecord("hosts", nil) })
		})
	})
}

func (a *nativeApp) homeHosts() {
	h := a.home
	ui.Column().Style(homeStyle).Children(func() {
		ui.Row().Style(toolbarStyle).Children(func() {
			ui.Column().Style(s.Grow(1), s.Gap(2)).Children(func() {
				ui.Text(i18n.T("Open a session")).Style(titleStyle)
				ui.Text(i18n.T("Connect to a saved host, or start a local shell.")).Style(mutedText)
			})
			ui.Text(i18n.T("Sort by"))
			ui.SelectNamed(h.sort, homeSorts, translate).Label(i18n.T("Sort hosts by")).Style(s.Width(140))
			ui.Checkbox(a.showGroups(), i18n.T("Show groups"))
			ui.Button(i18n.T("New group")).OnClick(a.newGroup)
			ui.Button(i18n.T("Add host")).OnClick(func() { a.editRecord("hosts", nil) })
		})
		ui.ScrollView().Style(s.Grow(1), s.Width(s.Fill)).Children(func() {
			ui.Column().Style(s.Gap(10), s.Padding(2)).Children(func() {
				ui.Dynamic(func() {
					data := a.data.Get()
					last := lastUsed(data, h.used.Get())
					sorted := sortHosts(data.Hosts, h.sort.Get(), last)
					grouped := data.Settings.ShowGroups
					h.systems.Get()
					ui.Untrack(func() struct{} {
						if !grouped {
							a.hostCards(sorted, last)
							return struct{}{}
						}
						names, members := hostGroups(sorted)
						for _, name := range names {
							groupHeading(name, len(members[name]))
							a.hostCards(members[name], last)
						}
						return struct{}{}
					})
				})
			})
		})
	})
}

func (a *nativeApp) hostCards(hosts []storage.Host, last map[string]time.Time) {
	now := time.Now()
	ui.Row().Style(homeCards).Children(func() {
		for _, host := range hosts {
			a.hostCard(host, usedText(last[host.ID], now), func() { a.connectHost(host.ID) }, a.hostMenu(host))
		}
	})
}

// hostCard shows a saved host as a card that connects on click, with its
// menu on the ⋯ button and the secondary click, and footer under its badges.
func (a *nativeApp) hostCard(host storage.Host, footer string, connect func(), menu func(*ui.Menu)) {
	name := host.Title()
	ui.Column().Style(cardStyle).Role(ui.RoleButton).Label(i18n.T("Connect to %s", name)).
		Tooltip(i18n.T("Connect to %s", hostTarget(host))).OnClick(connect).
		ContextMenu(menu).Children(func() {
		ui.Row().Style(s.Gap(10), s.Align(s.Center)).Children(func() {
			a.osTile(host.ID, 34)
			ui.Text(name).Style(cardTitle, s.Grow(1))
			ui.ButtonBase().Label(i18n.T("Options for %s", name)).Tooltip(i18n.T("Options")).Menu(menu).
				Style(s.Padding(2, 8), s.Radius(6), s.TextColor(s.Palette.TextMuted),
					s.Hover(s.Background(s.Palette.SurfacePressed), s.TextColor(s.Palette.Text))).
				Children(func() { ui.Text("⋯").Style(s.FontSize(16), s.LineHeight(1)) })
		})
		ui.Text(hostTarget(host)).Style(smallMuted, s.SingleLine(true))
		ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Padding(4, 0, 0, 0)).Children(func() {
			ui.Text(strings.ToUpper(host.Protocol)).Style(cardBadge)
			if group := strings.TrimSpace(host.Group); group != "" {
				ui.Text(group).Style(cardBadge, s.TextColor(s.Palette.Text), s.SingleLine(true))
			}
		})
		if footer != "" {
			ui.Text(footer).Style(smallMuted)
		}
	})
}

// connectHost opens a session to a saved host.
func (a *nativeApp) connectHost(id string) {
	a.start(sessionOptions{HostID: id}, func(info sessionInfo, err error) {
		if err != nil {
			a.report(err)
			return
		}
		a.show(info.ID)
	})
}

// showGroups is the Show groups setting, which the home screen and the
// Library share, kept across runs.
func (a *nativeApp) showGroups() *ui.Signal[bool] {
	return scopedSetting(a, nil, func(s storage.Settings) bool { return s.ShowGroups }, func(s *storage.Settings, on bool) { s.ShowGroups = on })
}

// groupHeading heads the cards of a group, or of the hosts in none.
func groupHeading(name string, count int) {
	if name == "" {
		name = i18n.T("No group")
	}
	ui.Text(fmt.Sprintf("%s · %d", name, count)).Style(homeGroupTitle).Role(ui.RoleHeading)
}

// newGroup asks for a group's name and the hosts to put in it.
func (a *nativeApp) newGroup() {
	hosts := sortHosts(a.data.Peek().Hosts, sortName, nil)
	fields := []fieldSpec{field("name", i18n.T("Group name"))}
	for _, h := range hosts {
		label := h.Title()
		if group := strings.TrimSpace(h.Group); group != "" {
			label = i18n.T("%s (now in %s)", label, group)
		}
		fields = append(fields, fieldOf("host:"+h.ID, label, "checkbox", nil))
	}
	a.openEditor(i18n.T("New group"), fields, nil, func(value record) (func(), error) {
		name := strings.TrimSpace(text(value["name"]))
		if name == "" || len(name) > 120 {
			return nil, errors.New(i18n.T("Enter a group name of up to 120 characters"))
		}
		chosen := make(map[string]bool)
		for _, h := range a.w.snapshot().Hosts {
			if on, _ := value["host:"+h.ID].(bool); on {
				chosen[h.ID] = true
			}
		}
		data, err := a.w.setHostGroup(chosen, name)
		if err != nil {
			return nil, err
		}
		return func() {
			a.data.Set(data)
			a.saveSettings(func(s *storage.Settings) { s.ShowGroups = true }, nil)
		}, nil
	})
}
