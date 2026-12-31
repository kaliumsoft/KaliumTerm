package native

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/egoist/mygo/ui"

	"kaliumterm/i18n"
	"kaliumterm/storage"
)

// A session remembers the download folder picked in it, and closing it offers
// to save that folder for its saved host.

// folderOffer is a folder that may be saved as a host's download folder.
type folderOffer struct {
	hostID, host, folder string
	used                 int             // when it was last downloaded to
	tabs                 []*tab          // those it is from
	request              *confirmRequest // the question asked about it once its tab closed
}

// savedHost is the saved host with this ID.
func (a *nativeApp) savedHost(id string) (storage.Host, bool) {
	hosts := a.w.snapshot().Hosts // no store after a load error: no hosts
	i := slices.IndexFunc(hosts, func(h storage.Host) bool { return h.ID == id })
	if id == "" || i < 0 {
		return storage.Host{}, false
	}
	return hosts[i], true
}

// rememberFolder notes that t accepted a download to folder, which picked
// tells was chosen for it.
func (a *nativeApp) rememberFolder(t *tab, folder string, picked bool) {
	if picked && folder != t.downloadFolder {
		t.downloadFolder, t.declinedFolder = folder, ""
	}
	if folder == t.downloadFolder {
		a.group.folderUses++
		t.folderUsed = a.group.folderUses
	}
}

// folderOffers are what there is to save when tabs close: of each saved host
// the folder used last, unless the host has it or the user declined it.
// closed are those of tabs closed already and not yet answered, which a
// question about several counts too.
func (a *nativeApp) folderOffers(tabs []*tab, closed ...*folderOffer) []*folderOffer {
	latest := map[string]*folderOffer{}
	add := func(o *folderOffer) {
		if old := latest[o.hostID]; old == nil || o.used > old.used {
			latest[o.hostID] = o
		}
	}
	for _, o := range closed {
		add(&folderOffer{hostID: o.hostID, folder: o.folder, used: o.used, tabs: o.tabs})
	}
	for _, t := range tabs {
		if t.downloadFolder != "" && t.s != nil {
			add(&folderOffer{hostID: t.s.reconnect.HostID, folder: t.downloadFolder, used: t.folderUsed, tabs: []*tab{t}})
		}
	}
	var out []*folderOffer
	for id, o := range latest {
		host, ok := a.savedHost(id)
		if !ok || host.DownloadFolder == o.folder ||
			slices.ContainsFunc(o.tabs, func(t *tab) bool { return t.declinedFolder == o.folder }) {
			continue
		}
		o.host = host.Title()
		for _, t := range tabs { // all of them hear a "no"
			if t.s != nil && t.s.reconnect.HostID == id && t.downloadFolder == o.folder && !slices.Contains(o.tabs, t) {
				o.tabs = append(slices.Clip(o.tabs), t)
			}
		}
		out = append(out, o)
	}
	slices.SortFunc(out, func(a, b *folderOffer) int {
		return cmp.Or(cmp.Compare(a.host, b.host), cmp.Compare(a.hostID, b.hostID))
	})
	return out
}

// answerFolders saves the folders offered, or notes that they were declined.
// It saves before it returns, so that quitting does not lose them.
func (a *nativeApp) answerFolders(offers []*folderOffer, save bool) bool {
	if save {
		folders := make(map[string]string, len(offers))
		for _, o := range offers {
			folders[o.hostID] = o.folder
		}
		if err := a.w.store.Update(func(data *storage.Data) error {
			for i := range data.Hosts {
				host := &data.Hosts[i]
				if folder, ok := folders[host.ID]; ok {
					host.DownloadFolder = folder
				}
			}
			return nil
		}); err != nil {
			a.report(fmt.Errorf(i18n.T("Could not save download folders: %w"), err))
			return false
		}
		a.data.Set(a.w.snapshot())
	}
	for _, o := range offers {
		a.group.unsaved = slices.DeleteFunc(a.group.unsaved, func(u *folderOffer) bool { return u.hostID == o.hostID && (save || u.folder == o.folder) })
		if !save {
			for _, t := range o.tabs {
				t.declinedFolder = o.folder
			}
		}
	}
	return true
}

// folderCheck adds to a question the checkbox that saves offers, off at first,
// and returns what to do once it is confirmed.
func (a *nativeApp) folderCheck(r *confirmRequest, offers []*folderOffer) (confirmed func() bool) {
	if len(offers) == 0 {
		return func() bool { return true }
	}
	checked := ui.NewSignal(false)
	r.checked = checked
	if len(offers) == 1 {
		o := offers[0]
		r.check = i18n.T("Always download to this folder for %s", plainText(o.host))
		r.checkLabel = i18n.T("Always download to %s for %s", plainText(o.folder), plainText(o.host))
		r.checkLines = []textLine{{plainText(o.folder), true}}
	} else {
		r.check = i18n.T("Save the new download folders of %d hosts", len(offers))
		r.checkLabel = r.check
		for _, o := range offers {
			r.checkLines = append(r.checkLines, textLine{text: plainText(o.host) + ":"}, textLine{plainText(o.folder), true})
		}
	}
	return func() bool { return a.answerFolders(offers, checked.Peek()) }
}

// closeAndOffer closes t without a question, and then asks about its download
// folder.
func (a *nativeApp) closeAndOffer(t *tab) {
	offers := a.folderOffers([]*tab{t})
	a.closeTab(t)
	for _, o := range offers {
		a.group.unsaved = append(slices.DeleteFunc(a.group.unsaved, func(u *folderOffer) bool { return u.hostID == o.hostID }), o)
	}
	a.askUnsaved()
}

// askUnsaved asks about the first folder of a closed tab, once no other
// question shows. One that another question replaces is asked again after it.
func (a *nativeApp) askUnsaved() {
	g := a.group
	if len(g.unsaved) == 0 || g.quitOK || a.confirming.Peek() != nil {
		return
	}
	o := g.unsaved[0]
	if slices.ContainsFunc(g.windows, func(b *nativeApp) bool { return o.request != nil && b.confirming.Peek() == o.request }) {
		return
	}
	r := &confirmRequest{title: i18n.T("Always download to this folder?"), ok: i18n.T("Save"), cancel: i18n.T("Don't save"),
		lines: []textLine{{text: i18n.T("Host: %s", plainText(o.host))}, {plainText(o.folder), true}}}
	r.onOK = func() { a.answerFolders([]*folderOffer{o}, true) }
	r.onCancel = func() {
		if a.confirming.Peek() == nil { // answered, not replaced
			a.answerFolders([]*folderOffer{o}, false)
		}
	}
	o.request = r
	a.ask(r)
}
