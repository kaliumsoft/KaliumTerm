package native

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kaliumterm/credential"
	"kaliumterm/serial"
	"kaliumterm/storage"
)

// fieldSpec is a field of the record editor, as the web Library's: a key
// (parent.child for nested settings), a label, its kind, and its value when
// the record has none. kind is text, number, checkbox, textarea or password,
// "@collection" for a reference to another record, or "select" with options.
// suggestions, if any, lists values a text or number field offers while
// taking any other. protocols, if any, are the host protocols the field
// shows for; the editor saves only the fields it shows.
type fieldSpec struct {
	key, label, kind string
	options          []string
	fallback         any
	suggestions      func(storage.Data) []string
	protocols        []string
}

// forProtocols shows a host field only for the given protocols.
func forProtocols(spec fieldSpec, protocols ...string) fieldSpec {
	spec.protocols = protocols
	return spec
}

// suggest offers values in a field that takes any value, listed each time
// the editor opens, so a device plugged in later shows.
func suggest(spec fieldSpec, suggestions func(storage.Data) []string) fieldSpec {
	spec.suggestions = suggestions
	return spec
}

// shown reports whether a field shows for the protocol chosen.
func (spec fieldSpec) shown(protocol string) bool {
	return len(spec.protocols) == 0 || slices.Contains(spec.protocols, protocol)
}

func field(key, label string) fieldSpec { return fieldSpec{key: key, label: label, kind: "text"} }

func fieldOf(key, label, kind string, fallback any) fieldSpec {
	return fieldSpec{key: key, label: label, kind: kind, fallback: fallback}
}

func choice(key, label string, options ...string) fieldSpec {
	return fieldSpec{key: key, label: label, kind: "select", options: options}
}

type collectionSpec struct {
	key, title string
	fields     []fieldSpec
}

const (
	passwordMixed = "2 or 3 (mixed case)"
	passwordUpper = "0 or 1 (uppercased)"
)

// The TN5250 CCSIDs.
var (
	midrangeDBCS      = []string{"930", "933", "935", "937", "939", "1364", "1388", "1399", "5026", "5035"}
	midrangeCodePages = append([]string{"037", "273", "277", "278", "280", "284", "285", "297", "424", "500", "870", "871", "875",
		"1025", "1026", "1047", "1112", "1140", "1141", "1142", "1143", "1144", "1145", "1146", "1147", "1148", "1149"}, midrangeDBCS...)
)

const systemEngine = "System OpenSSH"
const previewEngine = "Built-in SSH (Preview)"

var forwardField = forProtocols(fieldOf("forward_id", "Start local port forward first", "@rules", nil), storage.Protocol3270, storage.Protocol5250)

var libraryCollections = []collectionSpec{
	{"hosts", "Hosts", []fieldSpec{
		field("label", "Label"), choice("protocol", "Protocol", storage.ProtocolSSH, storage.ProtocolTelnet, storage.Protocol3270, storage.Protocol5250, storage.ProtocolSerial, storage.ProtocolLocal),
		forProtocols(choice("ssh_engine", "SSH engine", systemEngine, previewEngine), storage.ProtocolSSH),
		forProtocols(fieldOf("ssh_agent", "Use SSH agent instead of the selected key", "checkbox", false), storage.ProtocolSSH),
		forProtocols(field("address", "Address"), storage.ProtocolSSH, storage.ProtocolTelnet, storage.Protocol3270, storage.Protocol5250),
		forProtocols(suggest(field("address", "Device"), func(storage.Data) []string { return serial.Devices() }), storage.ProtocolSerial),
		forProtocols(suggest(fieldOf("baud", "Baud rate (blank for the Serial settings’)", "number", nil), func(storage.Data) []string { return baudChoices }), storage.ProtocolSerial),
		forProtocols(suggest(field("shell", "Shell (blank for the system’s)"), func(storage.Data) []string { return localShellChoices() }), storage.ProtocolLocal),
		forProtocols(fieldOf("port", "Port", "number", 22), storage.ProtocolSSH, storage.ProtocolTelnet),
		forProtocols(fieldOf("port", "Port (992 uses TLS; STARTTLS normally uses 23)", "number", storage.Default3270Port), storage.Protocol3270, storage.Protocol5250),
		forProtocols(fieldOf("start_tls", "Use STARTTLS", "checkbox", nil), storage.Protocol3270, storage.Protocol5250),
		forProtocols(choice("tls_min", "Minimum TLS version (1.1 and 1.0 are weak: old hosts only)", "1.2", "1.1", "1.0"), storage.Protocol3270, storage.Protocol5250),
		forProtocols(fieldOf("tls_insecure", "Accept any certificate (unsafe: the server is not verified)", "checkbox", nil), storage.Protocol3270, storage.Protocol5250),
		forwardField,
		forProtocols(choice("model", "Model (2: 24×80, 3: 32×80, 4: 43×80, 5: 27×132)", "2", "3", "4", "5"), storage.Protocol3270),
		forProtocols(choice("code_page", "Code page", "037", "1047", "1140", "930", "933", "935", "937", "939"), storage.Protocol3270),
		forProtocols(choice("model", "Model (0: 24×80, 1: also 27×132)", "0", "1"), storage.Protocol5250),
		forProtocols(choice("code_page", "Code page (930–939, 1364, 1388, 1399, 5026 and 5035 are double-byte: model 0 only)", midrangeCodePages...), storage.Protocol5250),
		forProtocols(fieldOf("enhanced", "Graphical interface (windows, menus, buttons)", "checkbox", nil), storage.Protocol5250),
		forProtocols(field("lu_names", "Device name"), storage.Protocol5250),
		forProtocols(fieldOf("macro", "Run macro on connect", "macro", nil), storage.Protocol5250),
		forProtocols(field("lu_names", "LU names (comma-separated)"), storage.Protocol3270),
		forProtocols(field("tn3270_term_type", "Terminal type override"), storage.Protocol3270),
		forProtocols(fieldOf("typeahead", "Typeahead", "checkbox", nil), storage.Protocol3270),
		forProtocols(fieldOf("null_space", "Null space", "checkbox", nil), storage.Protocol3270),
		forProtocols(fieldOf("disable_tn3270e", "Disable TN3270E", "checkbox", nil), storage.Protocol3270),
		forProtocols(field("printer_file", "Printer output file (makes this a printer session)"), storage.Protocol3270, storage.Protocol5250),
		forProtocols(field("printer_transform", "Printer: host print transform type and model, such as *HPII (blank: text)"), storage.Protocol5250),
		forProtocols(field("printer_font", "Printer font (IBMFONT, blank: the host’s)"), storage.Protocol5250),
		forProtocols(fieldOf("printer_associate", "Associate with the LU name(s)", "checkbox", nil), storage.Protocol3270),
		forProtocols(field("username", "Username"), storage.ProtocolSSH, storage.ProtocolTelnet, storage.Protocol5250),
		forProtocols(fieldOf("auto_signon", "Sign on automatically with the user name and saved password", "checkbox", nil), storage.Protocol5250),
		forProtocols(choice("password_level", "Host password level (QPWDLVL)", passwordMixed, passwordUpper), storage.Protocol5250),
		forProtocols(field("signon_program", "Sign-on program (optional)"), storage.Protocol5250),
		forProtocols(field("signon_menu", "Sign-on menu (optional)"), storage.Protocol5250),
		forProtocols(field("signon_library", "Sign-on current library (optional)"), storage.Protocol5250),
		forProtocols(fieldOf("ssh_port", "SSH port for SFTP (blank: 22)", "number", nil), storage.Protocol5250),
		forProtocols(fieldOf("ftp_port", "FTP port (blank: 21, implicit TLS 990)", "number", nil), storage.Protocol5250),
		forProtocols(choice("ftp_security", "FTP security", ftpExplicit, ftpImplicit, ftpPlain), storage.Protocol5250),
		suggest(field("group", "Group"), storage.Data.Groups), field("tags", "Tags"),
		forProtocols(fieldOf("key_id", "Key", "@keys", nil), storage.ProtocolSSH),
		forProtocols(fieldOf("identity_id", "Identity", "@identities", nil), storage.ProtocolSSH, storage.Protocol5250),
		forProtocols(fieldOf("jump_id", "Jump host", "@hosts", nil), storage.ProtocolSSH),
		forProtocols(fieldOf("startup_snippet", "Startup snippet", "@snippets", nil), storage.ProtocolSSH),
		forProtocols(fieldOf("download_folder", "Download folder", "folder", nil), storage.ProtocolSSH),
		forProtocols(suggest(field("term_type", "Terminal type"), func(storage.Data) []string { return termTypeChoices }), storage.ProtocolSSH, storage.ProtocolTelnet, storage.ProtocolSerial, storage.ProtocolLocal),
		forProtocols(fieldOf("latin1", "Latin-1", "checkbox", nil), storage.ProtocolSSH, storage.ProtocolTelnet, storage.ProtocolSerial, storage.ProtocolLocal),
		fieldOf("skip_close_confirm", "Skip close confirmation", "checkbox", nil),
	}},
	{"identities", "Identities", []fieldSpec{
		field("label", "Label"), field("username", "Username"), fieldOf("key_id", "Key", "@keys", nil),
	}},
	{"keys", "Keys", []fieldSpec{
		field("label", "Label"), field("kind", "Type"), fieldOf("public", "Public key", "textarea", nil),
	}},
	{"snippets", "Snippets", []fieldSpec{
		field("name", "Name"), field("package", "Package"), fieldOf("script", "Script", "textarea", nil),
	}},
	{"rules", "Port forwarding", []fieldSpec{
		field("label", "Label"), choice("kind", "Type", "Local", "Remote", "Dynamic"),
		fieldOf("host_id", "SSH host", "@hosts", nil), fieldOf("bind_address", "Bind address", "text", "127.0.0.1"),
		fieldOf("bind_port", "Bind port", "number", 8080), fieldOf("dest_host", "Destination", "text", "localhost"),
		fieldOf("dest_port", "Destination port", "number", 80),
	}},
	{"known_hosts", "Known hosts", []fieldSpec{
		field("host", "Host"), fieldOf("port", "Port", "number", 22), fieldOf("key", "Host public key", "textarea", nil),
	}},
	{"logs", "Session logs", nil},
	{"settings", "Settings", nil}, // edited in the Settings window
	{"imports", "Import", nil},
}

func collectionByTitle(title string) collectionSpec {
	for _, c := range libraryCollections {
		if c.title == title {
			return c
		}
	}
	return libraryCollections[0]
}

func collectionByKey(key string) collectionSpec {
	for _, c := range libraryCollections {
		if c.key == key {
			return c
		}
	}
	return libraryCollections[0]
}

// record is a saved record as JSON gives it, which the editor edits as the
// web Library edited its objects.
type record = map[string]any

// records returns a collection's records as JSON objects.
func records(data storage.Data, key string) []record {
	collections := map[string]any{
		"hosts": data.Hosts, "identities": data.Identities, "keys": data.Keys, "snippets": data.Snippets,
		"rules": data.Rules, "known_hosts": data.KnownHosts, "logs": data.Logs,
	}
	collection, ok := collections[key]
	if !ok {
		return nil
	}
	// Only this collection: the logs can be long, and this runs per redraw.
	raw, _ := json.Marshal(collection)
	var list []record
	_ = json.Unmarshal(raw, &list)
	return list
}

func text(value any) string {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(v)
	}
	return fmt.Sprint(value)
}

func recordName(r record) string {
	for _, key := range []string{"label", "name", "title", "address", "host", "id"} {
		if name := text(r[key]); name != "" {
			return name
		}
	}
	return "Untitled"
}

func recordDetails(r record) string {
	var parts []string
	for _, key := range []string{"group", "address", "tags", "started", "result"} {
		if value := text(r[key]); value != "" {
			parts = append(parts, value)
		}
	}
	return strings.Join(parts, " · ")
}

// lookupField returns the value of a field, nested keys included.
func lookupField(values record, key string) any {
	if parent, child, nested := strings.Cut(key, "."); nested {
		inner, _ := values[parent].(map[string]any)
		return inner[child]
	}
	return values[key]
}

// editorRequest opens the record editor.
type editorRequest struct {
	title  string
	fields []fieldSpec
	values record
	// openFile names a textarea field that "Open file…" fills.
	openFile string
	// submit runs off the main thread; done, if any, then runs on it.
	submit  func(record) (done func(), err error)
	problem *ui.Signal[string]
}

// errKeepEditing keeps the editor open without an error, as while a
// confirmation shows.
var errKeepEditing = errors.New("keep editing")

func (a *nativeApp) openEditor(title string, fields []fieldSpec, values record, submit func(record) (func(), error)) *editorRequest {
	if values == nil {
		values = record{}
	}
	request := &editorRequest{title: title, fields: fields, values: values, submit: submit, problem: ui.NewSignal("")}
	a.editing.Set(request)
	return request
}

type libraryState struct {
	open       *ui.Signal[bool]
	collection *ui.Signal[string]
	filter     *ui.Signal[string]
	message    *ui.Signal[string]

	logHost, logUser, logNewer, logOlder *ui.Signal[string]
	picked                               map[string]*ui.Signal[bool] // the selected session logs
}

func newLibraryState() *libraryState {
	return &libraryState{open: ui.NewSignal(false), collection: ui.NewSignal("Hosts"),
		filter: ui.NewSignal(""), message: ui.NewSignal(""),
		logHost: ui.NewSignal(""), logUser: ui.NewSignal(""), logNewer: ui.NewSignal(""), logOlder: ui.NewSignal(""),
		picked: map[string]*ui.Signal[bool]{}}
}

func (a *nativeApp) openLibrary() {
	a.library.message.Set("")
	clear(a.library.picked)
	a.data.Set(a.w.snapshot())
	a.library.open.Set(true)
}

// saveData saves a collection's record, the settings or the known hosts
// from their JSON, off the main thread; done shows the saved data.
func (a *nativeApp) saveData(key string, value any) (done func(), err error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	data, err := a.w.saveCollection(key, raw)
	if err != nil && !errors.Is(err, errPasswordKept) {
		return nil, err
	}
	return func() {
		a.data.Set(data)
		if err != nil {
			a.library.message.Set(err.Error())
			a.report(err) // the editor also opens from the home screen
		}
	}, nil
}

// saveLibrary saves as saveData does and shows the saved data.
func (a *nativeApp) saveLibrary(key string, value any) error {
	done, err := a.saveData(key, value)
	if err == nil {
		done()
	}
	return err
}

// libraryAction runs an action of the Library, showing its error there.
func (a *nativeApp) libraryAction(action func() error) func() {
	return func() {
		a.library.message.Set("")
		if err := action(); err != nil {
			a.library.message.Set(err.Error())
		}
	}
}

// editRecord edits values, a record of the collection key, or adds one
// when values is nil.
func (a *nativeApp) editRecord(key string, values record) {
	spec := collectionByKey(key)
	a.openEditor(spec.title, spec.fields, values, func(value record) (func(), error) {
		if key == "hosts" && text(value["protocol"]) == storage.ProtocolSSH && text(value["ssh_engine"]) == "builtin" {
			if text(value["address"]) == "" || strings.Contains(text(value["address"]), "@") {
				return nil, errors.New("Enter a direct SSH address without the username")
			}
			if text(value["username"]) == "" && !slices.ContainsFunc(a.w.snapshot().Identities, func(i storage.Identity) bool { return i.ID == text(value["identity_id"]) && i.Username != "" }) {
				return nil, errors.New("Built-in SSH requires a username here or in the identity")
			}
		}
		if key == "known_hosts" {
			// Known hosts have no id: find the entry in the saved list, which may
			// have changed since the editor opened.
			hosts := records(a.w.snapshot(), "known_hosts")
			if values == nil {
				hosts = append(hosts, value)
			} else if i := slices.IndexFunc(hosts, func(r record) bool { return sameKnownHostRecord(r, values) }); i >= 0 {
				hosts[i] = value
			} else {
				return nil, fmt.Errorf("This known host was removed meanwhile")
			}
			return a.saveData(key, hosts)
		}
		return a.saveData(key, value)
	})
}

func (a *nativeApp) connectFromLibrary(options sessionOptions) error {
	a.start(options, func(info sessionInfo, err error) {
		a.forwardsChanged()
		if err != nil {
			if !a.library.open.Peek() {
				a.report(err)
				return
			}
			a.library.message.Set(err.Error())
			return
		}
		a.library.open.Set(false)
		a.show(info.ID)
	})
	return nil
}

func (a *nativeApp) showImported(count int, label string) {
	a.data.Set(a.w.snapshot())
	a.library.collection.Set("Hosts")
	a.library.message.Set(fmt.Sprintf("Imported %d %s", count, label))
}

func (a *nativeApp) libraryDialog() {
	l := a.library
	ui.Watch(l.collection.Get, func(_, _ string) {
		for _, filter := range []*ui.Signal[string]{l.filter, l.logHost, l.logUser, l.logNewer, l.logOlder} {
			filter.Set("")
		}
		clear(l.picked)
	})
	ui.Dialog(l.open, func(panel ui.Element) {
		panel.Label("Library").Style(s.Width(920), s.MaxWidth(920), s.Height(544), s.Gap(16))
		ui.Row().Style(toolbarStyle).Children(func() {
			ui.Text("Library").Style(titleStyle, s.Grow(1))
			ui.Button("Quick connect…").OnClick(func() { l.open.Set(false); a.openConnectAs("SSH") })
			ui.Button("Close").Label("Close library").OnClick(func() { l.open.Set(false) })
		})
		ui.Row().Style(settingsBody, s.Padding(0), s.Gap(24)).Children(func() {
			ui.Sidebar(l.collection, func() {
				item := func(key string, count func(storage.Data) int) {
					title := collectionByKey(key).title
					row := ui.SidebarItem(title, nil, title)
					if count != nil {
						row.Children(func() { ui.Text(func() string { return strconv.Itoa(count(a.data.Get())) }).Style(smallMuted) })
					}
				}
				ui.SidebarSection("Connections", nil, func() {
					item("hosts", func(d storage.Data) int { return len(d.Hosts) })
					item("rules", func(d storage.Data) int { return len(d.Rules) })
					item("snippets", func(d storage.Data) int { return len(d.Snippets) })
				})
				ui.SidebarSection("SSH access", nil, func() {
					item("identities", func(d storage.Data) int { return len(d.Identities) })
					item("keys", func(d storage.Data) int { return len(d.Keys) })
					item("known_hosts", func(d storage.Data) int { return len(d.KnownHosts) })
				})
				ui.SidebarSection("Workspace", nil, func() {
					item("logs", func(d storage.Data) int { return len(d.Logs) })
					item("imports", nil)
					item("settings", nil)
				})
			}).Label("Library sections").Style(s.Width(196), s.NoShrink(true))
			ui.DynamicOn(l.collection.Get, func(title string) {
				key := collectionByTitle(title).key
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(12)).Children(func() {
					ui.Row().Style(toolbarStyle).Children(func() {
						ui.Text(title).Style(titleStyle, s.Grow(1))
						add := map[string]string{"hosts": "Add host", "keys": "Add public key", "identities": "Add identity", "snippets": "Add snippet", "rules": "Add rule", "known_hosts": "Add server key"}[key]
						if add != "" {
							ui.PrimaryButton(add).OnClick(func() { a.editRecord(key, nil) })
						}
					})
					ui.Text(libraryCollectionDescription(key)).Style(mutedText)
					ui.Show(func() bool { return l.message.Get() != "" }, func() { ui.Text(l.message).Role(ui.RoleAlert).Style(s.TextColor(s.Palette.Accent)) })
					if key != "imports" && key != "settings" {
						ui.Show(func() bool { return key != "hosts" || len(a.data.Get().Hosts) > 0 || l.filter.Get() != "" }, func() {
							ui.Row().Style(toolbarStyle).Children(func() {
								ui.TextInput(l.filter).Placeholder("Search "+strings.ToLower(title)).Label("Filter records").Style(s.Grow(1), s.MinWidth(120))
								if key == "hosts" {
									ui.Checkbox(a.showGroups(), "Show groups")
								}
							})
						})
					}
					if key == "logs" {
						a.logFilterRow()
					}
					ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
						ui.Column().Style(s.Gap(4)).Children(func() {
							ui.Dynamic(func() {
								search := strings.ToLower(strings.TrimSpace(l.filter.Get()))
								data := a.data.Get()
								a.group.forwards.Get()
								a.home.systems.Get()
								if key == "logs" {
									f := logFilter{search: search, host: l.logHost.Get(), user: l.logUser.Get(), newer: l.logNewer.Get(), older: l.logOlder.Get()}
									ui.Untrack(func() struct{} { a.libraryLogs(f, data); return struct{}{} })
									return
								}
								ui.Untrack(func() struct{} { a.libraryRecords(key, search, data); return struct{}{} })
							})
						})
					})
				})
			})
		})
	})
}

func libraryCollectionDescription(key string) string {
	switch key {
	case "hosts":
		return "Save SSH, Telnet, 3270, 5250, serial and local sessions here."
	case "identities":
		return "Reusable usernames and SSH keys for saved hosts."
	case "keys":
		return "Import a private or public SSH key, or generate a new key pair."
	case "snippets":
		return "Run saved commands in the active terminal or when an SSH session starts."
	case "rules":
		return "Local, remote and dynamic SSH port forwards."
	case "known_hosts":
		return "Review trusted server keys used to check SSH connections."
	case "logs":
		return "Recent connection history and outcomes."
	case "settings":
		return "Terminal appearance, behavior and connection defaults."
	case "imports":
		return "Bring in SSH config, PuTTY sessions or Termius data."
	default:
		return ""
	}
}

func (a *nativeApp) libraryRecords(key, search string, data storage.Data) {
	switch key {
	case "imports":
		ui.Row().Style(toolbarStyle, s.Padding(8, 0)).Children(func() {
			ui.Button("Import SSH config").OnClick(a.libraryAction(func() error {
				request := a.openEditor("Import SSH config", []fieldSpec{fieldOf("config", "SSH config contents", "textarea", nil)}, nil, func(value record) (func(), error) {
					count, partial, err := a.w.importSSHConfig(text(value["config"]))
					if err != nil {
						return nil, err
					}
					return func() {
						a.showImported(count, "hosts")
						if len(partial) > 0 {
							a.library.message.Set(fmt.Sprintf("Imported %d hosts. These have settings KaliumTerm does not import, such as a key or a jump host; set them in the host: %s",
								count, strings.Join(partial, ", ")))
						}
					}, nil
				})
				request.openFile = "config"
				return nil
			}))
			ui.Button("Import PuTTY sessions").OnClick(a.libraryAction(func() error {
				count, err := a.w.importPuTTY()
				if err != nil {
					// The hosts are saved even when a key was skipped.
					a.data.Set(a.w.snapshot())
					return err
				}
				a.showImported(count, "hosts")
				return nil
			}))
			ui.Button("Import Termius data").OnClick(a.libraryAction(func() error {
				a.openEditor("Import Termius data", []fieldSpec{
					field("path", "Termius JSON or IndexedDB path (blank uses the installed app’s folder)"),
					fieldOf("include_secrets", "Import passwords and private keys", "checkbox", nil),
				}, nil, func(value record) (func(), error) {
					secrets, _ := value["include_secrets"].(bool)
					plainSaves := credential.PlainSaves()
					count, err := a.w.importTermius(text(value["path"]), secrets)
					if err != nil && count == 0 {
						return nil, err
					}
					plain := credential.PlainSaves() != plainSaves
					return func() {
						if plain {
							a.notice.Set(credential.PlainWarning())
						}
						a.showImported(count, "records")
						if err != nil {
							a.library.message.Set(err.Error())
						}
					}, nil
				})
				return nil
			}))
		})
		return
	case "settings":
		ui.Row().Style(s.Padding(8, 0)).Children(func() {
			ui.Button("Open settings").OnClick(a.openSettings)
		})
		return
	case "keys":
		ui.Row().Style(s.Padding(8, 0)).Children(func() {
			ui.Button("Import SSH key").OnClick(func() {
				request := a.openEditor("Import SSH key", []fieldSpec{field("label", "Label"), fieldOf("key", "Private or public key", "textarea", nil)}, nil, func(value record) (func(), error) {
					raw := []byte(text(value["key"]))
					defer clear(raw)
					data, err := a.w.importKey(text(value["label"]), raw)
					if err != nil {
						return nil, err
					}
					return func() { a.data.Set(data) }, nil
				})
				request.openFile = "key"
			})
			ui.Button("Generate SSH key").OnClick(func() {
				a.openEditor("Generate SSH key", []fieldSpec{field("label", "Label"), choice("algorithm", "Algorithm", "Ed25519", "RSA")}, nil, func(value record) (func(), error) {
					data, err := a.w.generateKey(text(value["label"]), text(value["algorithm"]))
					if err != nil {
						return nil, err
					}
					return func() { a.data.Set(data) }, nil
				})
			})
		})
	}
	list := records(data, key)
	if key == "hosts" {
		a.libraryHosts(list, search, data)
		return
	}
	shown := 0
	ui.Column().Children(func() {
		for _, r := range list {
			name := recordName(r)
			details := recordDetails(r)
			if key == "rules" {
				details = ruleRoute(data, text(r["id"]))
			}
			if !strings.Contains(strings.ToLower(name+" "+details), search) {
				continue
			}
			shown++
			actions := a.recordActions(key, r, name, text(r["id"]))
			ui.Row().Style(recordStyle).Children(func() {
				ui.Column().Style(recordText).Children(func() {
					ui.Text(name).Style(s.FontWeight(s.Semibold))
					if details != "" {
						ui.Text(details).Style(smallMuted)
					}
					if key == "rules" {
						a.forwardStatusText(text(r["id"]))
					}
				})
				for _, action := range actions {
					button := ui.Button(action.label).Label(action.label + " " + name).OnClick(a.libraryAction(action.run))
					if action.disabled != "" {
						button.Disabled(true).Tooltip(action.disabled)
					}
				}
			})
		}
	})
	if shown == 0 {
		a.emptyLibraryList(key, search)
	}
}

func (a *nativeApp) emptyLibraryList(key, search string) {
	ui.Column().Style(s.Gap(10), s.Padding(24, 0)).Children(func() {
		if search != "" {
			ui.Text("No matches in " + strings.ToLower(collectionByKey(key).title)).Style(mutedText)
			ui.Row().Children(func() { ui.Button("Clear search").OnClick(func() { a.library.filter.Set("") }) })
			return
		}
		if key != "hosts" {
			ui.Text("No " + strings.ToLower(collectionByKey(key).title) + " yet").Style(mutedText)
			return
		}
		ui.Text("Already have connections?").Style(s.FontWeight(s.Semibold))
		ui.Text("Bring in your SSH config, PuTTY sessions or Termius data.").Style(mutedText)
		ui.Row().Children(func() { ui.Button("Import connections…").OnClick(func() { a.library.collection.Set("Import") }) })
		ui.Text("Connect without saving").Style(s.FontWeight(s.Semibold), s.Padding(16, 0, 0, 0))
		ui.Row().Style(toolbarStyle).Children(func() {
			for _, protocol := range connectProtocols {
				ui.Button(protocol).OnClick(func() { a.library.open.Set(false); a.openConnectAs(protocol) })
			}
		})
	})
}

func (a *nativeApp) libraryHosts(list []record, search string, data storage.Data) {
	byID := make(map[string]storage.Host, len(data.Hosts))
	for _, host := range data.Hosts {
		byID[host.ID] = host
	}
	var hosts []storage.Host
	recordOf := map[string]record{}
	for _, r := range list {
		host, ok := byID[text(r["id"])]
		if !ok || !strings.Contains(strings.ToLower(recordName(r)+" "+recordDetails(r)+" "+host.Username+" "+host.Protocol), search) {
			continue
		}
		hosts = append(hosts, host)
		recordOf[host.ID] = r
	}
	if len(hosts) == 0 {
		a.emptyLibraryList("hosts", search)
		return
	}
	rows := func(hosts []storage.Host) {
		for _, host := range hosts {
			r := recordOf[host.ID]
			name := host.Title()
			actions := a.recordActions("hosts", r, name, host.ID)
			menu := func(m *ui.Menu) {
				for _, action := range actions {
					m.Item(action.label).OnClick(a.libraryAction(action.run))
				}
				m.Separator()
				a.iconMenu(m, host.ID)
			}
			ui.Row().Style(recordStyle).ContextMenu(menu).Children(func() {
				a.osTile(host.ID, 32)
				ui.Column().Style(recordText).Children(func() {
					ui.Text(name).Style(s.FontWeight(s.Semibold), s.SingleLine(true)).TooltipTruncated()
					detail := host.Protocol
					if detail == storage.ProtocolSSH {
						detail = "SSH"
					}
					if target := hostTarget(host); target != "" && target != name {
						detail += " · " + target
					}
					if host.Group != "" && !data.Settings.ShowGroups {
						detail += " · " + host.Group
					}
					ui.Text(detail).Style(smallMuted, s.SingleLine(true)).TooltipTruncated()
				})
				for _, action := range actions {
					if action.label == "Connect" || action.label == "SFTP" || action.label == "FTP" || action.label == "Edit" {
						ui.Button(action.label).Label(action.label + " " + name).OnClick(a.libraryAction(action.run))
					}
				}
				ui.Button("More").Label("Options for " + name).Menu(menu)
			})
		}
	}
	if !data.Settings.ShowGroups {
		rows(hosts)
		return
	}
	names, members := hostGroups(hosts)
	for _, name := range names {
		groupHeading(name, len(members[name]))
		rows(members[name])
	}
}

// recordAction is an action on a Library record, shown as a row's button
// or as an item of a host menu.
type recordAction struct {
	label    string
	run      func() error
	disabled string // why it cannot be used now; "" if it can
}

// recordActions are the actions on record r of the collection key.
func (a *nativeApp) recordActions(key string, r record, name, id string) []recordAction {
	var actions []recordAction
	button := func(label string, action func() error) {
		actions = append(actions, recordAction{label: label, run: action})
	}
	switch key {
	case "hosts":
		button("Connect", func() error { return a.connectFromLibrary(sessionOptions{HostID: id}) })
		if text(r["protocol"]) == storage.ProtocolSSH {
			button("SFTP", func() error {
				a.library.open.Set(false)
				a.openFiles(fileTarget{Host: id}, name)
				return nil
			})
			button("Verify keys", func() error {
				a.verifyHostKeys(id, text(r["address"]))
				return nil
			})
		}
		if text(r["protocol"]) == storage.Protocol5250 {
			open := func(ftp string) func() error {
				return func() error {
					a.library.open.Set(false)
					a.openFiles(fileTarget{Host: id, FTP: ftp}, name)
					return nil
				}
			}
			button("SFTP", open(""))
			button("FTP", open(cmp.Or(text(r["ftp_security"]), ftpExplicit)))
			button("IBM i data", func() error {
				a.library.open.Set(false)
				a.openIBMiData(fileTarget{Host: id, FTP: cmp.Or(text(r["ftp_security"]), ftpExplicit)}, name)
				return nil
			})
		}
	case "rules":
		if state := a.forwardState(id); state.active {
			reason := ""
			if state.tab == nil {
				reason = "The forward is still starting"
			}
			button("Show", func() error { a.showForward(id); return nil })
			actions[len(actions)-1].disabled = reason
			button("Stop", func() error { a.stopForward(id); return nil })
			actions[len(actions)-1].disabled = reason
		} else {
			button("Start", func() error { return a.connectFromLibrary(sessionOptions{RuleID: id}) })
		}
	case "snippets":
		button("Run in active session", func() error {
			t := a.target()
			if t == nil {
				return fmt.Errorf("Open a session first")
			}
			enter := "\n"
			if t.info.Interactive {
				enter = "\r"
			}
			script := strings.ReplaceAll(strings.ReplaceAll(text(r["script"]), "\r\n", "\n"), "\n", enter)
			// The session's input can stall; write it off the main thread.
			go func() {
				err := a.writeText(t, script+enter)
				a.update(func() {
					if err != nil {
						a.library.message.Set(err.Error())
						return
					}
					a.library.open.Set(false)
				})
			}()
			return nil
		})
	case "keys":
		button("Import private key", func() error {
			open := func() {
				request := a.openEditor("Import private key", []fieldSpec{fieldOf("pem", "Private key", "textarea", nil)}, nil, func(value record) (func(), error) {
					if err := a.w.importPrivateKey(id, []byte(text(value["pem"]))); err != nil {
						return nil, err
					}
					return func() { a.data.Set(a.w.snapshot()) }, nil
				})
				request.openFile = "pem"
			}
			if a.w.store != nil {
				if path, err := a.w.store.KeyPath(id); err == nil {
					if _, err := os.Stat(path); err == nil {
						a.ask(&confirmRequest{title: "Replace the saved private key?", message: "The current private key file is overwritten and cannot be recovered.",
							ok: "Replace", destructive: true, onOK: open})
						return nil
					}
				}
			}
			open()
			return nil
		})
	}
	if key == "hosts" || key == "identities" || key == "keys" {
		label := "Password"
		if key == "keys" {
			label = "Passphrase"
		}
		button(label, func() error {
			lower := strings.ToLower(label)
			var request *editorRequest
			request = a.openEditor("Save "+lower, []fieldSpec{fieldOf("secret", label+" (blank removes the saved value)", "password", nil)}, nil, func(value record) (func(), error) {
				secret := text(value["secret"])
				if secret != "" {
					plainSaves := credential.PlainSaves()
					if err := a.w.saveCredential(id, secret); err != nil {
						return nil, err
					}
					if credential.PlainSaves() == plainSaves {
						return nil, nil
					}
					return func() { a.notice.Set(credential.PlainWarning()) }, nil
				}
				return func() {
					a.ask(&confirmRequest{title: "Remove the saved " + lower + "?", ok: "Remove", destructive: true,
						onOK: func() {
							go func() {
								err := a.w.saveCredential(id, "")
								a.update(func() {
									if err != nil {
										request.problem.Set(err.Error())
										return
									}
									if a.editing.Peek() == request {
										a.editing.Set(nil)
									}
								})
							}()
						},
						onCancel: func() { request.problem.Set("Saved value kept") }})
				}, errKeepEditing
			})
			return nil
		})
	}
	button("Edit", func() error {
		a.editRecord(key, r)
		return nil
	})
	button("Delete", func() error {
		a.ask(&confirmRequest{title: "Delete " + name + "?", ok: "Delete", destructive: true, onOK: a.libraryAction(func() error {
			if key == "known_hosts" {
				kept := slices.DeleteFunc(records(a.w.snapshot(), key), func(other record) bool { return sameKnownHostRecord(other, r) })
				return a.saveLibrary(key, kept)
			}
			go func() { // the keyring can take long, as while it is locked
				_, err := a.w.deleteRecord(key, id)
				a.update(func() {
					a.data.Set(a.w.snapshot())
					if err != nil {
						a.library.message.Set(err.Error())
					}
				})
			}()
			return nil
		})})
		return nil
	})
	if key == "rules" && a.forwardState(id).active {
		for i := range actions {
			switch actions[i].label {
			case "Edit":
				actions[i].disabled = "Stop this forward before editing it"
			case "Delete":
				actions[i].disabled = "Stop this forward before deleting it"
			}
		}
	}
	return actions
}

// verifyHostKeys scans a saved host's keys, shows their fingerprints and saves
// them as the host's known keys once the user confirms.
func (a *nativeApp) verifyHostKeys(id, address string) {
	a.library.message.Set("Scanning " + address + "…")
	go func() {
		keys, err := a.w.scanSavedHost(a.w.ctx, id)
		a.update(func() {
			if err != nil {
				a.library.message.Set(err.Error())
				return
			}
			a.library.message.Set("")
			var lines []string
			for _, key := range keys {
				lines = append(lines, strings.Fields(key.Key)[0]+" "+key.Fingerprint)
			}
			a.ask(&confirmRequest{
				title:   "Replace saved keys for this host?",
				message: "Verify these fingerprints with the SSH server administrator before trusting them.\n\n" + strings.Join(lines, "\n"),
				ok:      "Trust keys",
				onOK: a.libraryAction(func() error {
					data, err := a.w.trustHostKeys(keys[0].Host, keys[0].Port, keys, true)
					if err != nil {
						return err
					}
					a.data.Set(data)
					return nil
				}),
			})
		})
	}()
}

// The record editor.

type editorField struct {
	spec    fieldSpec
	text    *ui.Signal[string]
	checked *ui.Signal[bool]
}

func (a *nativeApp) editorDialog() {
	ui.DialogFor(a.editing, func(r *editorRequest, panel ui.Element) {
		panel.Label(r.title).Style(dialogMedium)
		ui.Text(r.title).Style(titleStyle)
		fields := make([]editorField, len(r.fields))
		ui.ScrollView().Style(s.MaxHeight(480)).Children(func() {
			ui.Column().Style(s.Gap(10), s.Padding(2, 4)).Children(func() {
				var protocol, engine *ui.Signal[string]
				for i, spec := range r.fields {
					fields[i] = newEditorField(r, spec)
					if spec.key == "ssh_engine" {
						engine = fields[i].text
					}
					if spec.key == "ssh_agent" && engine != nil {
						ui.Show(func() bool { return spec.shown(protocol.Get()) && engine.Get() == previewEngine }, func() { a.editorControl(r, fields[i]) })
						continue
					}
					if spec.key == "protocol" {
						protocol = fields[i].text
					}
					if len(spec.protocols) == 0 || protocol == nil {
						a.editorControl(r, fields[i])
						continue
					}
					ui.Show(func() bool { return spec.shown(protocol.Get()) }, func() { a.editorControl(r, fields[i]) })
				}
			})
		})
		if r.openFile != "" {
			ui.Button("Open file…").OnClick(func() { a.loadEditorFile(r, fields) })
		}
		ui.Show(func() bool { return r.problem.Get() != "" }, func() {
			ui.Text(r.problem).Role(ui.RoleAlert).Style(errorText)
		})
		busy := ui.NewSignal(false)
		ui.Row().Style(buttonRow).Children(func() {
			ui.Button("Cancel").OnClick(func() { a.editing.Set(nil) })
			ui.PrimaryButton(func() string {
				if busy.Get() {
					return "Saving…"
				}
				return "Save"
			}).Label("Save").Disabled(busy).OnClick(func() {
				r.problem.Set("")
				value, err := readEditor(r.values, fields)
				if err != nil {
					r.problem.Set(err.Error())
					return
				}
				busy.Set(true)
				// Saving can take a while (an RSA key, an import, the
				// keychain); the window keeps drawing meanwhile.
				go func() {
					done, err := r.submit(value)
					a.update(func() {
						busy.Set(false)
						if err != nil && !errors.Is(err, errKeepEditing) {
							r.problem.Set(err.Error())
							return
						}
						if done != nil {
							done()
						}
						if err == nil && a.editing.Peek() == r {
							a.editing.Set(nil)
						}
					})
				}()
			})
		})
	})
}

// newEditorField holds a field's value, from the record's.
func newEditorField(r *editorRequest, spec fieldSpec) editorField {
	current := lookupField(r.values, spec.key)
	// A port or choice of another protocol is not this one's.
	if current == nil || ((spec.key == "port" || spec.kind == "select") && !spec.shown(text(r.values["protocol"]))) {
		current = spec.fallback
	}
	f := editorField{spec: spec}
	if spec.kind == "checkbox" {
		on, _ := current.(bool)
		f.checked = ui.NewSignal(on)
		return f
	}
	value := text(current)
	if spec.key == "ssh_engine" {
		if value == "builtin" {
			value = previewEngine
		} else {
			value = systemEngine
		}
	}
	if spec.kind == "select" && value == "" && len(spec.options) > 0 {
		value = spec.options[0]
	}
	f.text = ui.NewSignal(value)
	return f
}

// editorControl makes a field's control.
func (a *nativeApp) editorControl(r *editorRequest, f editorField) {
	spec := f.spec
	if spec.kind == "checkbox" {
		ui.Checkbox(f.checked, spec.label)
		return
	}
	ui.Column().Style(fieldStyle).Children(func() {
		ui.Text(spec.label)
		switch {
		case spec.kind == "macro":
			chosen := ui.NewSignal(cmp.Or(f.text.Peek(), noMacro))
			ui.Watch(chosen.Get, func(name, _ string) {
				if name == noMacro {
					name = ""
				}
				f.text.Set(name)
			})
			options := append([]string{noMacro}, a.w.macroNames()...)
			if !slices.Contains(options, chosen.Peek()) {
				options = append(options, chosen.Peek())
			}
			ui.Select(chosen, options).Label(spec.label)
		case spec.kind == "folder":
			a.folderField(f.text)
		case spec.kind == "select":
			ui.Select(f.text, spec.options).Label(spec.label)
			if spec.key == "ssh_engine" {
				ui.Show(func() bool { return f.text.Get() == previewEngine }, func() {
					ui.Text("Built-in SSH ignores OpenSSH configuration. Enter a direct address and a username here or in the identity.").Style(smallMuted)
				})
			}
			if spec.key == "password_level" {
				ui.Text("For automatic sign-on. 0 or 1 uppercases the password. A wrong level counts as a failed sign-on, which can disable the user.").Style(smallMuted)
			}
		case strings.HasPrefix(spec.kind, "@"):
			a.referenceSelect(f.text, spec, text(r.values["id"]))
		case spec.kind == "textarea":
			ui.TextArea(f.text).Label(spec.label).Style(s.MinHeight(96), s.MaxHeight(220))
		case spec.suggestions != nil:
			// The list is made off the main thread: a serial port scan touches /dev.
			options := ui.NewSignalFunc([]string(nil), slices.Equal[[]string])
			c, data := ui.Current(), a.data.Peek()
			go func() {
				list := spec.suggestions(data)
				c.Post(func() { options.Set(list) })
			}()
			suggestInput(f.text, options.Get).Label(spec.label)
		default:
			ui.TextInput(f.text).Password(spec.kind == "password").Label(spec.label)
		}
	})
}

// folderField shows and chooses a host's download folder.
func (a *nativeApp) folderField(folder *ui.Signal[string]) {
	ui.Text(func() string {
		if folder.Get() == "" {
			return "Not set: the folder in Settings, or the system's Downloads."
		}
		return plainText(folder.Get())
	}).Style(smallMuted, s.BreakAll(true))
	ui.Row().Style(s.Gap(8)).Children(func() {
		folderButtons(folder.Get, func() {
			from, _, _ := downloadFolder(folder.Peek(), a.data.Peek().Settings.DownloadFolder)
			a.chooseFolder(a.win, from, folder.Set)
		}, func() { folder.Set("") }, "This host has no folder of its own.", "Download to the folder in Settings.")
	})
}

// referenceSelect chooses a record of another collection by its ID, or
// none, not offering the record being edited.
func (a *nativeApp) referenceSelect(selected *ui.Signal[string], spec fieldSpec, self string) {
	type option struct{ id, name string }
	options := []option{{"", "None"}}
	for _, r := range records(a.data.Peek(), spec.kind[1:]) {
		if spec.kind == "@rules" && !strings.EqualFold(text(r["kind"]), "local") {
			continue
		}
		if id := text(r["id"]); id != self {
			name := recordName(r)
			if spec.kind == "@rules" && text(r["label"]) == "" {
				name = ruleRoute(a.data.Peek(), id)
			}
			options = append(options, option{id, name})
		}
	}
	nameOf := func(id string) string {
		for _, o := range options {
			if o.id == id {
				return o.name
			}
		}
		return id
	}
	sel := ui.SelectBase(selected)
	sel.Trigger.Label(spec.label).Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Padding(5, 10), s.Radius(6),
		s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.MinHeight(30),
		s.Hover(s.Background(s.Palette.SurfaceHover))).Children(func() {
		ui.Text(func() string { return nameOf(selected.Get()) }).Style(s.Grow(1))
		ui.Text("▾").Style(mutedText)
	})
	sel.Popup(func(panel ui.Element) {
		panel.Style(s.Padding(4), s.Radius(8), s.Background(s.Palette.Surface), s.BorderWidth(1),
			s.BorderColor(s.Palette.Border), s.MinWidth(220), s.MaxHeight(320), s.Overflow(s.Scroll))
		for _, o := range options {
			sel.Item(o.id).Label(o.name).Style(s.Padding(5, 10), s.Radius(5), s.Focused(s.Background(s.Palette.SurfaceHover)),
				s.Checked(s.TextColor(s.Palette.Accent))).Children(func() { ui.Text(o.name) })
		}
	})
}

// suggestInput is a text field that keeps whatever is typed, listing
// options below it: all of them on a click or Down, those containing what
// is typed as the user types. ui.Combobox would put its last choice back
// over a value typed that is not an option.
func suggestInput(value *ui.Signal[string], options func() []string) *ui.TextInputElement {
	cb := ui.ComboboxBase(value)
	cb.Input.Style(s.Padding(5, 10), s.Radius(6), s.Background(s.Palette.Surface), s.BorderWidth(1),
		s.BorderColor(s.Palette.Border), s.MinHeight(30), s.Focused(s.BorderColor(s.Palette.Accent)))
	cb.Popup(func(panel ui.Element) {
		panel.Style(s.Padding(4), s.Radius(8), s.Background(s.Palette.Surface), s.BorderWidth(1),
			s.BorderColor(s.Palette.Border), s.MaxHeight(280), s.Overflow(s.Scroll))
		ui.For(func() []string { return matchingOptions(options(), cb.Filter()) }, func(o string) string { return o }, func(o string) {
			cb.Item(o).Label(o).Style(s.Padding(5, 10), s.Radius(5), s.Checked(s.Background(s.Palette.SurfaceHover))).
				Children(func() { ui.Text(o) })
		})
	})
	return cb.Input
}

// matchingOptions returns the options containing typed, ignoring case, or
// all of them when nothing is typed.
func matchingOptions(options []string, typed string) []string {
	typed = strings.ToLower(strings.TrimSpace(typed))
	if typed == "" {
		return options
	}
	var found []string
	for _, o := range options {
		if strings.Contains(strings.ToLower(o), typed) {
			found = append(found, o)
		}
	}
	return found
}

// readEditor returns the record with the editor's values, converted as the
// web Library converted them.
func readEditor(values record, fields []editorField) (record, error) {
	updated := record{}
	for key, value := range values {
		updated[key] = value
	}
	protocol := ""
	for _, f := range fields {
		if f.spec.key == "protocol" {
			protocol = f.text.Peek()
		}
	}
	for _, f := range fields {
		if !f.spec.shown(protocol) {
			continue
		}
		var value any
		switch {
		case f.spec.key == "ssh_engine":
			value = "openssh"
			if f.text.Peek() == previewEngine {
				value = "builtin"
			}
		case f.spec.kind == "checkbox":
			value = f.checked.Peek()
		case f.spec.kind == "number":
			number, err := parseNumber(f.text.Peek())
			if err != nil {
				return nil, fmt.Errorf("%s must be a number", f.spec.label)
			}
			value = number
		case strings.HasPrefix(f.spec.kind, "@") && f.spec.key != "host_id":
			if id := f.text.Peek(); id != "" {
				value = id
			}
		default:
			value = f.text.Peek()
		}
		parent, child, nested := strings.Cut(f.spec.key, ".")
		if !nested {
			updated[f.spec.key] = value
			continue
		}
		if strings.HasSuffix(child, "_bits") {
			number, err := parseNumber(text(value))
			if err != nil {
				return nil, fmt.Errorf("%s must be a number", f.spec.label)
			}
			value = number
		}
		inner := record{}
		if previous, ok := updated[parent].(map[string]any); ok {
			for k, v := range previous {
				inner[k] = v
			}
		}
		inner[child] = value
		updated[parent] = inner
	}
	return updated, nil
}

// parseNumber reads a number as JavaScript's Number does for a field:
// blank is zero.
func parseNumber(value string) (float64, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, nil
	}
	return strconv.ParseFloat(value, 64)
}

// loadEditorFile fills the editor's file field from a file the user picks.
func (a *nativeApp) loadEditorFile(r *editorRequest, fields []editorField) {
	var target *ui.Signal[string]
	for _, f := range fields {
		if f.spec.key == r.openFile {
			target = f.text
		}
	}
	if target == nil {
		return
	}
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: a.win, Title: r.title})
		if err != nil || len(paths) == 0 {
			if err != nil {
				a.update(func() { r.problem.Set(err.Error()) })
			}
			return
		}
		contents, err := readSmallFile(paths[0], 1<<20)
		a.update(func() {
			if err != nil {
				r.problem.Set(err.Error())
				return
			}
			target.Set(contents)
		})
	}()
}

func readSmallFile(path string, limit int64) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if info.Size() > limit {
		return "", fmt.Errorf("%s is larger than %d KiB", info.Name(), limit>>10)
	}
	contents, err := os.ReadFile(path)
	return string(contents), err
}

// sameKnownHostRecord reports whether two known host records are the same entry.
func sameKnownHostRecord(a, b record) bool {
	return text(a["host"]) == text(b["host"]) && text(a["port"]) == text(b["port"]) && text(a["key"]) == text(b["key"])
}
