package native

import (
	"errors"
	"slices"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kaliumterm/i18n"
	"kaliumterm/serial"
	"kaliumterm/storage"
)

var connectProtocols = []string{"SSH", "Telnet", "3270", "5250", i18n.K("Serial"), "SFTP", ftpExplicit, ftpImplicit, ftpPlain}

// connectForm is the Connect dialog's state, which outlives the dialog as
// the web form did: it resets after a connection.
type connectForm struct {
	open        *ui.Signal[bool]
	protocol    *ui.Signal[string]
	destination *ui.Signal[string]
	port        *ui.Signal[string]
	forward     *ui.Signal[string]
	sshPort     *ui.Signal[string] // a 5250 host's file ports
	ftpPort     *ui.Signal[string]
	startTLS    *ui.Signal[bool] // for a 5250 host
	problem     *ui.Signal[string]
	busy        *ui.Signal[bool]
	devices     *ui.Signal[[]string]
}

func newConnectForm() *connectForm {
	return &connectForm{
		open: ui.NewSignal(false), protocol: ui.NewSignal("SSH"), destination: ui.NewSignal(""),
		port: ui.NewSignal(""), forward: ui.NewSignal(""), sshPort: ui.NewSignal(""), ftpPort: ui.NewSignal(""), startTLS: ui.NewSignal(false), problem: ui.NewSignal(""), busy: ui.NewSignal(false),
		devices: ui.NewSignalFunc([]string(nil), slices.Equal[[]string]),
	}
}

func (f *connectForm) reset() {
	f.protocol.Set("SSH")
	f.destination.Set("")
	f.port.Set("")
	f.forward.Set("")
	f.sshPort.Set("")
	f.ftpPort.Set("")
	f.startTLS.Set(false)
	f.problem.Set("")
}

func (a *nativeApp) openConnect() {
	a.connect.problem.Set("")
	a.connect.open.Set(true)
}

// openConnectAs opens the connect dialog set to protocol.
func (a *nativeApp) openConnectAs(protocol string) {
	a.connect.protocol.Set(protocol)
	a.openConnect()
}

func (a *nativeApp) connectionScreen(t *tab) {
	ui.Column().Style(fillStyle, s.Background(s.Palette.Background)).Children(func() {
		ui.Spacer()
		ui.ScrollView().Style(s.Width(s.Fill), s.MinHeight(0), s.Shrink(1), s.Align(s.Center), s.Padding(12)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.MaxWidth(380), s.Align(s.Center), s.Gap(8),
				s.Padding(16), s.Radius(12), s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
					ui.Spinner().Label(i18n.T("Connection progress")).Style(s.TextColor(s.Palette.Accent))
					ui.Text(func() string { return i18n.T(t.sessionState()) + "…" }).Style(titleStyle).Role(ui.RoleStatus)
				})
				ui.Text(t.title).Style(s.Width(s.Fill), s.TextAlign(s.Center), s.MaxLines(2)).TooltipTruncated()
				ui.Show(t.retrying, func() {
					ui.Text(i18n.T("Connection lost. Waiting %s between attempts.", reconnectPause)).
						Style(mutedText, s.TextAlign(s.Center))
					ui.Button(i18n.T("Stop reconnecting")).OnClick(t.stopReconnecting)
				}, func() {
					ui.Row().Style(s.Gap(8), s.Wrap(true), s.GapY(8), s.Justify(s.Center)).Children(func() {
						ui.Button(i18n.T("Cancel connection")).OnClick(func() { a.closeAndOffer(t) })
						ui.Button(i18n.T("Show terminal")).OnClick(func() { t.connecting.Set(false) })
					})
				})
			})
		})
		ui.Spacer()
	})
}

// connectRequest turns the form into session options, as the web form
// did, or into a file transfer target for SFTP.
func connectRequest(protocol, destination, port string) (options sessionOptions, files *fileTarget, err error) {
	destination = strings.TrimSpace(destination)
	if destination == "" {
		return options, nil, errors.New(i18n.T("Enter an SSH host or config alias"))
	}
	port = strings.TrimSpace(port)
	if (protocol == "3270" || protocol == "5250") && port == "" {
		port = strconv.Itoa(storage.Default3270Port)
	}
	if protocol == "Serial" {
		baud := 0
		if port != "" {
			if baud, err = strconv.Atoi(port); err != nil || baud < 0 || baud > 4_000_000 {
				return options, nil, errors.New(i18n.T("Enter a baud rate up to 4000000"))
			}
		}
		return sessionOptions{Protocol: "serial", Address: destination, Baud: baud}, nil, nil
	}
	var number uint64
	if port != "" {
		// Parsed at 16 bits, so the conversions below cannot overflow.
		if number, err = strconv.ParseUint(port, 10, 16); err != nil {
			return options, nil, errors.New(i18n.T("Enter a port from 1 to 65535"))
		}
	}
	switch protocol {
	case "SFTP":
		return options, &fileTarget{Destination: destination, Port: uint16(number)}, nil
	case ftpExplicit, ftpImplicit, ftpPlain:
		return options, &fileTarget{Destination: destination, Port: uint16(number), FTP: protocol}, nil
	default:
		return sessionOptions{Protocol: strings.ToLower(protocol), Address: destination, Port: uint16(number)}, nil, nil
	}
}

// optionalPort is a port typed, or 0 for none.
func optionalPort(port string) (uint16, error) {
	if port = strings.TrimSpace(port); port == "" {
		return 0, nil
	}
	n, err := strconv.ParseUint(port, 10, 16)
	if err != nil {
		return 0, errors.New(i18n.T("Enter a port from 1 to 65535"))
	}
	return uint16(n), nil
}

func (a *nativeApp) submitConnect() {
	f := a.connect
	if f.busy.Peek() {
		return
	}
	f.problem.Set("")
	options, target, err := connectRequest(f.protocol.Peek(), f.destination.Peek(), f.port.Peek())
	if err != nil {
		f.problem.Set(err.Error())
		return
	}
	if target != nil {
		title := strings.TrimSpace(f.destination.Peek())
		f.open.Set(false)
		f.reset()
		a.openFiles(*target, title)
		return
	}
	if options.Protocol == storage.Protocol3270 || options.Protocol == storage.Protocol5250 {
		options.ForwardID = f.forward.Peek()
	}
	if options.Protocol == storage.Protocol5250 {
		options.StartTLS = f.startTLS.Peek()
		if options.StartTLS && strings.TrimSpace(f.port.Peek()) == "" {
			options.Port = 23 // STARTTLS begins in plain Telnet; 992 is implicit TLS
		}
		if options.SSHPort, err = optionalPort(f.sshPort.Peek()); err == nil {
			options.FTPPort, err = optionalPort(f.ftpPort.Peek())
		}
		if err != nil {
			f.problem.Set(err.Error())
			return
		}
	}
	f.busy.Set(true)
	a.start(options, func(info sessionInfo, err error) {
		f.busy.Set(false)
		if err != nil {
			if !f.open.Peek() {
				a.report(err)
				return
			}
			f.problem.Set(err.Error())
			return
		}
		a.placeNew(info.ID)
		f.open.Set(false)
		f.reset()
	})
}

func (a *nativeApp) connectDialog() {
	f := a.connect
	c := ui.Current()
	ui.Watch(f.protocol.Get, func(protocol, previous string) {
		if protocol == previous {
			return
		}
		f.port.Set("")
		f.forward.Set("")
		if protocol == "Serial" {
			go func() {
				devices := serial.Devices()
				c.Post(func() { f.devices.Set(devices) })
			}()
		}
	})
	serial := func() bool { return f.protocol.Get() == "Serial" }
	ui.Dialog(f.open, func(panel ui.Element) {
		panel.Label(i18n.T("Connect")).Style(s.Width(440), s.Gap(8))
		ui.Text(i18n.T("Connect")).Style(titleStyle)
		ui.Column().Style(fieldStyle).Children(func() {
			ui.Text(i18n.T("Protocol"))
			ui.SelectNamed(f.protocol, connectProtocols, translate).Label(i18n.T("Protocol"))
		})
		ui.Column().Style(fieldStyle).Children(func() {
			ui.Text(func() string {
				if serial() {
					return i18n.T("Serial device")
				}
				if f.protocol.Get() == "3270" {
					return i18n.T("TN3270 host")
				}
				if f.protocol.Get() == "5250" {
					return i18n.T("TN5250 host")
				}
				if isFTP(f.protocol.Get()) {
					return i18n.T("FTP host, or user@host")
				}
				return i18n.T("Host or SSH config alias")
			})
			placeholder := func() string {
				switch f.protocol.Get() {
				case "Serial":
					return i18n.T("COM3 or /dev/ttyUSB0")
				case "Telnet":
					return "example.com"
				case "3270":
					return "mainframe.example.com"
				case "5250", ftpExplicit, ftpImplicit, ftpPlain:
					return "ibmi.example.com"
				}
				return "user@example.com"
			}
			ui.Show(serial, func() {
				ui.Autocomplete(f.destination, f.devices).Placeholder(placeholder).MaxLength(320).
					OnSubmit(a.submitConnect).Label(i18n.T("Serial device")).Focus()
			}, func() {
				ui.TextInput(f.destination).Placeholder(placeholder).MaxLength(320).
					OnSubmit(a.submitConnect).Label(i18n.T("Host or SSH config alias")).Focus()
			})
		})
		ui.Column().Style(fieldStyle).Children(func() {
			ui.Text(func() string {
				if serial() {
					return i18n.T("Baud rate")
				}
				return i18n.T("Port")
			})
			ui.TextInput(f.port).OnSubmit(a.submitConnect).Placeholder(func() string {
				switch f.protocol.Get() {
				case "Serial":
					return "9600"
				case "Telnet":
					return "23"
				case "3270":
					return i18n.T("992 (TLS) or 23")
				case "5250":
					if f.startTLS.Get() {
						return "23"
					}
					return i18n.T("992 (TLS) or 23")
				case ftpExplicit, ftpPlain:
					return "21"
				case ftpImplicit:
					return "990"
				}
				return "22"
			}).Label(i18n.T("Port"))
		})
		ui.Show(func() bool { p := f.protocol.Get(); return p == storage.Protocol3270 || p == storage.Protocol5250 }, func() {
			forward := localized([]fieldSpec{forwardField})[0]
			ui.Text(forward.label)
			a.referenceSelect(f.forward, forward, "")
		})
		ui.Show(func() bool { return f.protocol.Get() == storage.Protocol5250 }, func() {
			ui.Checkbox(f.startTLS, i18n.T("Use STARTTLS"))
			ui.Row().Style(s.Gap(8)).Children(func() {
				ui.TextInput(f.sshPort).Placeholder(i18n.T("SSH port for SFTP: 22")).Label(i18n.T("SSH port")).Style(s.Grow(1), s.MinWidth(0))
				ui.TextInput(f.ftpPort).Placeholder(i18n.T("FTP port: 21")).Label(i18n.T("FTP port")).Style(s.Grow(1), s.MinWidth(0))
			})
		})
		ui.Show(func() bool { return f.protocol.Get() == ftpPlain }, func() {
			ui.Text(i18n.T("Plain FTP sends your password and files unencrypted.")).Style(errorText)
		})
		ui.Show(func() bool { p := f.protocol.Get(); return p == "SSH" || p == "SFTP" }, func() {
			ui.Text(i18n.T("Uses your OpenSSH keys, agent and known hosts.")).Style(mutedText)
		})
		ui.Show(func() bool { return f.problem.Get() != "" }, func() {
			ui.Text(f.problem).Style(errorText).Role(ui.RoleAlert)
		})
		ui.Row().Style(buttonRow).Children(func() {
			ui.Button(i18n.T("Cancel")).OnClick(func() { f.open.Set(false) })
			ui.PrimaryButton(func() string {
				if f.busy.Get() {
					return i18n.T("Connecting…")
				}
				return i18n.T("Connect")
			}).Label(i18n.T("Connect")).Disabled(f.busy).OnClick(a.submitConnect)
		})
	})
}
