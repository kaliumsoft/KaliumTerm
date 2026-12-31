# KaliumTerm

[Website](https://kaliumsoft.dev/kaliumterm/) · [User guide](docs/USER_GUIDE.md)

KaliumTerm opens as a native desktop window. The interface is built with [MyGo](https://github.com/egoist/mygo) v1.0.0-beta.15 in native UI mode, with no webview. Terminals use MyGo's terminal plugin, which renders with libghostty-vt.

## Install

KaliumTerm was formerly called KyroTerm, and it keeps your saved hosts and passwords. On macOS, remove the old `KyroTerm.app` by hand after installing.

- **Windows x86-64** — Run `kaliumterm-windows-amd64-setup.exe`, then open KaliumTerm from the Start menu.
- **macOS** — Open `kaliumterm-macos-arm64.dmg` on Apple Silicon or `kaliumterm-macos-amd64.dmg` on Intel. Drag KaliumTerm into Applications. The disk images are not notarized.

### Linux

Download `kaliumterm-linux-amd64-install.sh` from the GitHub release. On x86-64 Linux, run:

```sh
sudo sh ./kaliumterm-linux-amd64-install.sh
```

The script installs the bundled executable at `/usr/local/bin/kaliumterm`. To install just for your account, run `sh ./kaliumterm-linux-amd64-install.sh --user` without `sudo`. This installs to `~/.local/bin/kaliumterm`. Both modes install `libghostty-vt.so` beside the executable. Run `kaliumterm` if the install directory is on your `PATH`. SSH and SFTP default to system OpenSSH. Saved hosts can opt into [Built-in SSH](#transports-and-credentials).

### Updates

Release builds check GitHub for a newer stable release at startup. KaliumTerm asks before downloading and verifies the SHA-256 digest published by GitHub. Choose Skip this version to stop being asked about that release. The menu entry About KaliumTerm has a Check for updates button that always checks, and shows the build details (Go, MyGo, platform, flags) and the license. Development builds skip the startup check.

Linux installs retain their user or system scope. System updates require `pkexec`. On Windows, close KaliumTerm before continuing in setup. On macOS, quit and drag the app from the mounted disk image to Applications. Standalone binaries update in place and require a writable directory. Restart to use the new version.

## Build

Build with Go 1.27.3 or later, the minimum MyGo requires.

```sh
go build .                                  # development build
go test ./...
go build -ldflags=-H=windowsgui -o kaliumterm.exe .   # Windows release build, no console window
```

On Windows, the release build uses the GUI subsystem, so it starts without a console window. OpenSSH's password prompts still work, because they read the program's redirected standard output. `TestAskpassFromGUIExecutable` checks this.

## Inline images

KaliumTerm displays images sent with the [Kitty graphics protocol](https://sw.kovidgoyal.net/kitty/graphics-protocol/), including PNG payloads. An AI agent or command can display a file with `kitten icat image.png` when `kitten` is installed in that session. For a standalone Go `icat` command, see [dolmen-go/kittyimg](https://github.com/dolmen-go/kittyimg). Programs that emit iTerm2's separate image protocol are not supported.

To display a PNG without installing `kitten` or `icat`, paste this function into a Linux or macOS shell. It uses the system's `base64`, `tr` and `fold` commands. It sends the image directly through the terminal connection, so it also works over SSH; the PNG must be on the machine where the function runs.

```sh
pngcat() {
    [ "$#" -eq 1 ] && [ -f "$1" ] && [ -r "$1" ] || {
        printf 'Usage: pngcat image.png\n' >&2
        return 2
    }
    base64 < "$1" | tr -d '\r\n' | fold -w 4096 | (
        flags='a=T,f=100,q=2,'
        while IFS= read -r chunk || [ -n "$chunk" ]; do
            printf '\033_G%sm=1;%s\033\\' "$flags" "$chunk"
            flags=
        done
        printf '\033_Gm=0;\033\\\n'
    )
}

pngcat /path/to/image.png
```

This function accepts PNG files only; it does not convert other image formats.

Paste an image copied on Windows, macOS, or Linux into a local shell to insert a quoted path to a private temporary file. MyGo converts Windows bitmaps, macOS TIFF, and Linux image MIME formats to PNG for KaliumTerm. In an SSH session, KaliumTerm uploads the image over SFTP in the background without opening the Files window, then inserts its quoted remote path. Each paste gets a random PNG filename inside a unique private directory under `/tmp` on the remote host, or the system temporary directory for local shells. Authentication prompts appear in the terminal window if needed. Successful files remain available for the program that reads the pasted path; temporary-file cleanup is left to the operating system.

### libghostty-vt

The terminal needs the libghostty-vt shared library (`ghostty-vt.dll` on Windows, `libghostty-vt.so` on Linux, `libghostty-vt.dylib` on macOS). MyGo looks for it in this order:

1. `$MYGO_GHOSTTY_VT`
2. the app's resources directory
3. next to the executable
4. a checked download cache: `%LocalAppData%\mygo\natives\<sha256>` on Windows

A plain `go build` executable downloads the library into that cache on first start. To run offline, ship the library next to `kaliumterm.exe`. `mygo build` bundles it for you. The Windows library in this folder is the one MyGo pins (SHA-256 `53e8e2dd…665da41`). If the library cannot load, KaliumTerm still opens, and the panes say the terminal is unavailable.

## Run

Run the executable to open the KaliumTerm window. Started from a terminal, it returns the prompt at once: the window runs in a process of its own, which closing the terminal does not end. Add `--foreground` to keep the terminal until the app quits, for example to see its log. The window has:

- **Tabs,** in the style of Tabby. Each tab has a status dot (green while the session runs, grey once it has ended) and a close button at its trailing edge. The tab of the session you are typing in is lit, with an accent line on top. The tabs of a split stay side by side, in the order of its panes, joined into one slab with a faint line, stronger while the split is on screen. Drop one on another tab of the split to swap their panes. Drop it on a tab outside the split, or on the empty title bar, to take it out. A tab dropped on a split goes before or after it, without joining. When the tabs do not fit, an arrow at either end shows there are more that way: click it to scroll, or hold it (or right-click it) to list them and pick one. The mouse wheel over the tabs scrolls them too.
- **Its own title bar.** The tab strip drags the window, and KaliumTerm draws the minimize, maximize and close buttons, as Termius does. macOS keeps its traffic lights.
- **Panes without a header,** since the tab names the session. The pane you are typing in has an accent border, its tab is the lit one, and the layout button fills its place and acts on it. When a session ends, a strip at the bottom of its pane offers Reconnect and Close. The layout button at the end of the title bar, which draws how the window is split, splits the pane side by side or top and bottom, or goes back to one pane. Splitting asks what goes in the new pane: another open session, a new local shell, or a new connection. With a split open, side by side or top and bottom instead rearranges its panes into one row or column of equal size. To add another pane, drag a tab onto a pane: it goes beside the edge nearest the pointer, and the half it will take is highlighted. Dropping a tab of the split in the middle of another pane swaps the two. Panes can be split again. Panes split together form a group. A tab outside the group shows alone, and clicking a tab of the group brings it back. Drag a divider to resize.
- **Links.** Ctrl+click (Command+click on macOS) an http or https link in a terminal to open it in your browser. In an SSH session, Ctrl+click (Command+click on macOS) a file path or a file: link to download the file: KaliumTerm asks first, then copies it in an SFTP window to your Downloads folder, wherever your system keeps it, or your home folder if there is none. **Change folder…** in that question picks another folder, which the session then remembers. When you close the session, KaliumTerm offers to save it for its saved host; you can also set or clear a host’s **Download folder** in the host editor. **Download folder** in Settings → Terminal picks one for all hosts without their own. A path to a folder opens that folder. Other kinds of link do nothing. Turn this off with **Open links** in Settings → Terminal.
- **Session settings.** Right-click a tab and choose **Session settings…**. The first edit copies all current Appearance and Terminal preferences for that session, including clipboard permissions. Reconnects and duplicates inherit those preferences. Choose **Use global settings** to follow global changes again. Closing the session discards its overrides.
- **Rename a tab.** Double-click a tab, or right-click it and choose **Rename tab…**. Press Enter to save. Leave the name blank to restore the original. The name stays through reconnects. Saved hosts and session logs keep their original names.
- **Several windows.** Drag a tab out of the window to open it in a new one, with its own tabs, Library and menu. Drop a tab on another tab to put it in that place (see **Tabs** for the tabs of a split). Drop it on a pane to split that pane, in this window or another. Drop it on the title bar of another window or on an empty window to add it there without splitting. A window closes when its last tab leaves. All windows belong to one program and share your hosts and settings. Closing one ends its sessions, after asking.
- **Send keystrokes,** to type once into several terminals. The **⌨** button, the ≡ menu and the View menu list the sessions of every window, with **All** and **None**; a tab's menu has **Receive keystrokes**. What you type or paste in a checked terminal goes to every checked one, **passwords you type too**; typing in an unchecked one stays there. While two or more are checked, every window says so, with **Stop**. Special keys are sent as the terminal you type in encodes them, so a session in another mode may read some differently.
- **A tab menu.** Right-click a tab to move it to a new or another window, to duplicate it, to reconnect an ended session, to change the layout, or to close it.
- **A ≡ menu** with New local shell, Connect…, Sessions (a list of open sessions in this window) and Library.
- **Library and SFTP buttons.** **SFTP** lists your saved SSH hosts and connected SSH sessions, with a search box. Click one to open its files in a window with two panes: this computer on the left, the host on the right. **Quick connect** browses any other server: type `user@host` or an SSH config alias, and a port if needed.
- **SFTP window.** Start it from the SFTP button, or from the menu of a session tab once that session is connected. SFTP logs in on its own connection. It uses the password you typed in the session, which KaliumTerm keeps only in memory, or the saved one, and otherwise asks. One-time codes are always asked for. **Tab** switches panes, **Enter** opens a folder and **Backspace** goes up. Mark items with **Insert** or Ctrl+click (Command on macOS), or a range with Shift+click. **F2** renames, **F3** shows file info, **F5** copies and **F6** moves to the other side (this computer on the left, the server on the right), **F7** makes a folder, **F8** deletes, **F10** closes, and Ctrl+R lists again. Each has a button too, and right-clicking an entry shows the same actions. The Copy and Move buttons and menu items name where the files go, and before anything is transferred KaliumTerm shows the full source and destination paths. A moved file is deleted only after its copy has the same size. Drag entries from one pane to the other to copy them, or drop files from your file manager on the host's pane. Folders are copied, moved and deleted with their contents. Symbolic links are never followed: copying skips them. Transfers queue, and you can keep browsing or use your terminals meanwhile.
- **A + button** after the tabs. It opens **Library** on Hosts. Choose a saved host or **Quick connect…** for SSH, Telnet, 3270, 5250, Serial or SFTP.
- **A menu bar with shortcuts:**
  - New local shell: Ctrl+Shift+T
  - Connect…: Ctrl+Shift+N
  - Library: Ctrl+Shift+L
  - Close tab: Ctrl+Shift+W

When no session is open, the window shows your saved hosts as cards. Click a card to connect. Cards are sorted by last use by default; you can also sort by name, address, or group.

- **Last use** comes from the session logs, plus any connections made since the app started.
- **Show groups** splits the cards into sections by group.
- **New group** names a group and moves the hosts you select into it.

A group exists only while at least one host is in it, because a host's group is stored on the host record.

Hosts show an icon for their operating system in the cards and in the Library.

- **Detection.** KaliumTerm reads the system from the login banner, the first 4 KiB a session prints (for example "Welcome to Ubuntu 22.04"). It runs no commands on the server. A host shows a generic server icon until a banner names its system.
- **Systems it recognizes:** Ubuntu, Debian, Raspberry Pi OS, Fedora, CentOS, Red Hat, Rocky, Alma, Amazon Linux, Arch, Manjaro, Alpine, openSUSE, Mint, Kali, NixOS, Gentoo, Proxmox, TrueNAS, Synology, OpenWrt, FreeBSD, OpenBSD, macOS, Windows and generic Linux.
- **Choosing an icon.** Right-click a card, or use its **⋯** button, then pick from the **Icon** menu. A chosen icon is not replaced by detection. Pick **Detect automatically** to detect it again.
- **Storage.** Icons are saved in `host-os.json` next to `data.json`. The saved data's format does not change, so the Rust application still reads it.
- **Look.** Icons are colored monogram tiles drawn by KaliumTerm, not other apps' logos.

Closing a running session asks first. **Don't ask again** stops the question: for a saved host it sets `skip_close_confirm` on that host; for other sessions it sets it in the settings.

An SSH host can have its own **Download folder**, for the files you download from its terminal; set or clear it in the host editor. If you picked another folder with **Change folder…** during a session, closing the session, its window or KaliumTerm offers to save it for the host. Nothing is saved unless you say so, and nothing is asked when the system shuts down or you log out.

### Connect to a 5250 host

Choose **5250** in **Quick connect** or **Library → Hosts → Add host**, for IBM i (AS/400) hosts. Support is early. A blank port defaults to `992` with TLS; other ports use a plain connection. **Use STARTTLS**, in Quick connect and on saved hosts, upgrades the connection to TLS before anything else is sent, and fails if the host does not offer it. Saved hosts can set the screen model, code page, device name, TLS options, automatic sign-on and a local port forward. The **Keepalive interval** in Settings applies to 5250 connections too.

**Code pages** (CCSID, saved hosts): 037 (the default), 273, 277, 278, 280, 284, 285, 297, 424, 500, 870, 871, 875, 1025, 1026, 1047, 1112, 1140–1149 and the double-byte ones below. Hebrew (424) text shows in the order the host sends it.

**STARTTLS, printer sessions, the graphical interface, the code pages other than 037, automatic sign-on, keepalive and Roll Left/Right have not been tried against a real host.**

- **Automatic sign-on** (saved hosts, off by default) skips the sign-on display, if the host allows it (system value `QRMTSIGN`). It uses the host's user name, or its identity's, and the password saved with it; program, menu and current library are optional. Set **Host password level** to the host's `QPWDLVL`: the default, 2 or 3, keeps the password's case, and 0 or 1 uppercases it. **A wrong level counts as a failed sign-on, and a few of those disable the user.** With TLS the password travels inside it; without TLS only an encrypted substitute is sent, which is weak by today's standards, so prefer TLS. A refusal shows the host's code, such as `0004` (invalid password). The password is tried once: these sessions never reconnect by themselves, so use **Reconnect** yourself.

- **Graphical interface** (saved hosts, off by default) lets the host send windows, menus, radio buttons, check boxes, push buttons and scroll bars. They are drawn as text characters. Move to a choice with the arrows or Tab, then press Space or its letter or number to select it, Delete to deselect it, or Enter. Clicking a choice selects it (check boxes toggle). A paste stops at a selection field.
- **Double-byte code pages**: 930, 933, 935, 937, 939, 1364, 1388, 1399, 5026 and 5035, with model 0 only. Full-width characters can be typed and pasted where the field takes them; `X WRONG WIDTH` means the position takes the other width (press Esc).
- **Printer session**: give a saved host a **Printer output file** (full path). Print jobs are appended to it, as text with form feeds between pages; a new file is private to you. **Device name** names the printer device. **Host print transform**, such as `*HPII`, makes the host convert the data, which is then saved unchanged. **Printer font** sets IBMFONT. A refusal by the host shows its code, such as `8902` (device not available). The session takes no typing, and does not reconnect after the file cannot be written.

| Key | Action |
| --- | --- |
| Enter, Tab, Shift+Tab, arrows, Home, Backspace, Del, Ins | as labelled |
| F1–F12, Shift+F1–F12 | F1–F24 (also Esc then `1`–`9` `0` `-` `=` for F1–F12, and Ctrl+A then F1–F12 for F13–F24) |
| PgUp, PgDn | Roll Down, Roll Up |
| Ctrl+PgUp, Ctrl+PgDn | Roll Left, Roll Right |
| Ctrl+Left, Ctrl+Right | Previous word, next word |
| Esc, Alt+R | Reset |
| Ctrl+X, Ctrl+K | Field Exit, Field Minus |
| End or Ctrl+E | Erase EOF |
| Shift+Enter, Alt+N or Ctrl+N | New Line |
| Alt+C or Ctrl+L | Clear |
| Alt+A, Alt+S or Ctrl+O, Ctrl+U | Attn, SysReq, Help |
| Alt+D, Alt+E | Dup, Erase Input |

Ctrl+A is a prefix: Ctrl+A then a letter does the same as Alt+letter. A paste never sends Enter or a function key, even when it fills a field that would send Enter if typed. Text that does not fit a field flows into the next one; tabs and new lines move between fields. Text left over after the last field is dropped, and `X PASTE STOPPED` shows.

A **keypad** below the terminal has F1–F24, PA1–PA3, the attention and field keys, Print, Roll Up, Down, Left and Right, previous and next word, and the cursor keys. Scroll it sideways in a narrow pane. PA1–PA3 and Print have no default key binding.

#### 5250 screen

The screen actions are in **Screen**, in the session's tab menu and in the terminal's menu (Shift and secondary click). Each can also be bound to a key in **Settings → 5250**.

- **Hotspots** (on): `http` and `https` addresses, e-mail addresses and legends such as `F3=Exit` are underlined. A click opens the address, or sends the function key. Only web and e-mail addresses open, and only with link opening on. Addresses in input fields, hidden fields or wrapped over two rows are not detected.
- **Mouse**: a double click sends Enter, and the wheel sends Roll Up and Roll Down. Each can be turned off.
- **Selection**: drag over the screen to select a rectangle, then **Copy selected area** or **Sum selected area…**. The sum adds the words that are numbers, with a trailing or leading minus, and says how many other words it skipped. Choose the decimal and grouping separators in **Settings → 5250**. Shift and drag still selects whole lines.
- **Save as text** and **Save as PNG image** save the screen; **Copy screen** copies it. Hidden fields stay blank. An existing file is replaced only after you agree.
- **Print to PDF**: KaliumTerm cannot send a screen to a printer, so this saves one A4 landscape page. Characters outside Western European print as `?`.
- **Ruler** underlines the cursor's row, **Crosshair** shades its row and column, and **Column separators** shows a dot in blank column separator positions.
- **Hex map** shows the session's code page; click a character to type it. It is not available for double-byte code pages.
- **Display messages** types `DSPMSG` and presses Enter, replacing what the command line holds. It works only with the cursor on a command line (after `===>`).
- **Keypad buttons**: choose which show in **Settings → 5250**.

Closing a running session asks first, so there is no separate sign-off question.

#### Change 5250 keys

**Settings → 5250** lists every action with its keys. **Add key…** then press the key; if it is already bound, you are asked before it moves. A key button with **×** removes that binding. **Reset to defaults…** restores the table above and removes macro keys. A key is refused, with the reason, when it types text, when a 5250 session cannot tell it from another key (such as Ctrl+I and Tab), or when KaliumTerm or the terminal uses it (such as Shift+Insert). On macOS, Alt (Option) combinations cannot be bound.

#### 5250 macros

In a 5250 session's tab menu, **Macros → Record macro** records what you type and the actions you use, from the keyboard or the keypad. **Stop and save…** names it. Play it from **Macros**, from a key bound in **Settings → 5250**, or on connect with a saved host's **Run macro on connect**. Rename and delete macros in **Settings → 5250**.

- **Passwords are never saved.** A paste that may reach a hidden field counts as typing into one. Recording ends at the first character typed into a hidden field. Playback stops there for you to type and continue by hand. Text typed into visible fields is saved as typed.
- Playback waits for the keyboard to unlock after each key sent to the host. It stops on a keyboard error, when the session ends, and when you press a key or choose **Cancel macro**. That key is not sent. Progress shows above the keypad and in the status line.
- A macro plays only in its own session, even with **Send keystrokes** on.
- Macros and key changes are saved in `tn5250.json`, in the folder of the saved data, readable only by you. If the file cannot be read, the default keys apply and the file is left unchanged.

#### Files on an IBM i host

A saved 5250 host has **SFTP** and **FTP** buttons in the Library and in the SFTP picker. A connected 5250 session's tab menu has **Start SFTP** and **Start FTP**. **Quick connect** takes SFTP or any FTP mode. All open the same two-pane window as SFTP.

- **SFTP** uses SSH on the same address, so the host needs `sshd`. It reaches the IFS. The port is 22 unless you set **SSH port** (PUB400, for example, uses 2222). It logs in as SSH always does, with the host's identity if it has one. The saved 5250 password is never sent.
- **FTP** needs no SSH. **FTPS explicit** (AUTH TLS, port 21) is the default; **FTPS implicit** uses port 990. The certificate is verified, unless the host accepts any certificate, and data connections are encrypted too. There is no fallback to plain text. **Plain FTP** sends your password and files unencrypted, and asks before it does. Set **FTP port** and **FTP security** on the host. FTP logs in with the host's user name, or its identity's, and the saved password; otherwise it asks. Only passive mode and binary transfers are used.
- On IBM i, FTP uses IFS path names (`SITE NAMEFMT 1`), so libraries are under `/QSYS.LIB`, as in `/QSYS.LIB/MYLIB.LIB/QCLSRC.FILE`. Members are written in place, so a failed upload can leave one incomplete. The server does not convert the text: files arrive as their bytes are.
- A host reached through a port forward has no file buttons that work: use **Quick connect** with the address and port that serve files.

#### IBM i data

**IBM i data…** is in the tab menu of a connected 5250 session, and in the **More** menu of a saved 5250 host. It works over FTP only, with the host's FTP security, port and login.

- **Export a file member.** Enter `LIBRARY/FILE` or `LIBRARY/FILE.MEMBER` and choose **Load file**. Check the fields to keep, then save as CSV, Excel (`.xlsx`) or HTML.
- **Export a query.** Enter one `SELECT` or `WITH` statement in printable ASCII, without comments, and choose **Run query**. Statements that change data (including `FINAL TABLE (INSERT …)`) and `QCMDEXC` are refused. This prevents accidents; it is not a permission check, so a function your statement calls can still change things.
- **Spooled files.** **List spooled files** shows your newest 500. **Open** reads one, to save as text or PDF. Nothing is deleted or held. The PDF starts a new page every 66 lines, because the host's text does not mark page breaks.

The host does the conversion: KaliumTerm sends CL commands with FTP `RCMD`, and `CPYTOIMPF` writes a UTF-8 file, so packed, zoned, binary and date fields arrive as text. Data in CCSID 65535 fields is not converted. The temporary file is in a private folder `/tmp/kaliumterm-…`, which is removed afterwards with the objects made in `QTEMP`; if that fails, the message names what remains. A result is limited to 64 MiB and 200,000 records, and a single command to about two minutes. In CSV, text that a spreadsheet would read as a formula gets a leading apostrophe; in Excel files, text is stored as text.

This needs IBM i authority to run `MKDIR`, `CPYTOIMPF` and, for queries and spooled files, `RUNSQL`.

### Connect to a 3270 host

Choose **3270** in **Quick connect** or **Library → Hosts → Add host**. Enter the hostname and port separately. For a local TK5 system listening on port 3270, enter `localhost` and `3270`. A blank port defaults to `992` with direct TLS. Other ports use plain TN3270. Saved hosts can enable **Use STARTTLS** to negotiate STARTTLS before the TLS upgrade; this setting is per host.

![MVS 3.8j TK5 logon screen with the TK5 banner and Logon prompt](docs/screenshots/tk5-logon.png)

*MVS 3.8j on TK5, rendered by [Kalium3270](https://github.com/kaliumsoft/Kalium3270).*

To connect through SSH, save a **Local** rule under **Library → Port forwarding**. For example, forward `127.0.0.1:13270` to `localhost:3270` on the SSH server. Select that rule under **Start local port forward first** and enter `127.0.0.1` and `13270` in the 3270 connection form.

3270 sessions show a keypad below the terminal, with PF1–PF24, PA1–PA3, Dup, Field Mark, Cursor Select, Compose, editing, navigation and Enter keys. Scroll the keypad horizontally in narrow panes.

KaliumTerm starts the forward in its own tab or reuses it if already running. It waits for the listener, then connects to the address and port you entered. If the forward fails, the connection stops. The forward stays open until you stop it.

### Unknown or changed host keys

SSH checks host keys strictly. If the host key changes, the dialog shows the server’s new fingerprint alongside previously saved fingerprints when available. Choose **Review host key** on the failed tab to reopen the dialog.

- **Save and connect**: adds keys for an unknown host to KaliumTerm's known hosts.
- **Replace and connect**: removes the keys saved for that host and port first. It is offered when keys are already saved or the key changed.
- **Don't connect**: leaves the connection failed.

Built-in SSH shows the key from the handshake. For a changed key with system OpenSSH, KaliumTerm offers only scanned keys that match the reported fingerprint. Compare fingerprints with the server's administrator before trusting them. Your `~/.ssh/known_hosts` file is never edited.

### Transports and credentials

Under **Library → Keys → Import SSH key**, choose **Open file…** or paste an existing private or public SSH key and give it a label. Private-key imports derive the public key automatically; encrypted keys keep their encryption. Use the key's **Passphrase** action to save its passphrase.

Select **Built-in SSH (Preview)** in a saved SSH host’s editor to use a terminal, Files, or local, remote and dynamic forwarding without installing OpenSSH. Enter the address and supply a username on the host or its identity. Choose Built-in SSH for every jump host in the route. Dynamic forwarding supports SOCKS5 CONNECT and resolves names on the remote side. An empty bind address defaults to `127.0.0.1`.

Built-in SSH ignores OpenSSH configuration. Use **System OpenSSH** for aliases, ProxyCommand and authentication methods that require the system client. Quick Connect and unsaved Files destinations use System OpenSSH. To switch back, edit the saved host and change its SSH engine. A failed connection never switches engines automatically.

Changing a saved host’s address, port, protocol, username or identity disconnects its previous host password. Save the new password from the host’s **Password** action. Credentials on a shared identity remain with that identity.

The serial and local terminal transports use the operating system directly. Linux saves passwords in the system keyring with `secret-tool` (package `libsecret-tools`). Without it, KaliumTerm warns and saves them unencrypted one file per password in the `secrets` folder of its config folder, readable only by your user. Build with cgo enabled on macOS to use the native Keychain.

## Library

Search the host list and choose **Connect** or **Edit** on a row. SSH hosts also offer **SFTP**. Right-click a row for more actions.

The Library manages saved hosts, keys, identities, port forwards, snippets, known hosts, settings and session logs. Use **Verify keys** on a saved SSH host to scan its public keys. Compare the fingerprints before trusting them.

Import OpenSSH configuration from pasted text or a file. You can also import Windows PuTTY sessions, and Termius JSON or IndexedDB data. The Termius importer uses the local OS keychain to read protected records. It imports passwords and private keys only when you select that option.

## Settings

Open **Settings…** from the ≡ menu, or press Ctrl+, (Command+, on macOS). Settings opens in a window of its own, so you can move it off the terminals, or onto another screen, and watch them change. Opening it again brings that window to the front. Changes save and apply to open terminals at once. The window has four sections:

- **Appearance:** interface theme (dark, light or match system), language (system default, English (US or UK), Spanish (Latin America or Spain) or one you add; takes effect after a restart; see [Translating KaliumTerm](docs/TRANSLATING.md)), 17 terminal color schemes with a live preview (choose **CRT Green**, **CRT Amber** or **CRT DOS** for scanlines, a soft phosphor tint and darker edges), font family, font size (10 to 32), line height and ligatures. With GPU acceleration, CRT themes add phosphor bloom, curved scanlines and a rolling refresh band. Reduced motion disables the band.
- **Terminal:** cursor shape and blinking, scrollback, copy on select, right-click paste, terminal type, links, and the download folder for them (not set per session).
- **Connections:** keepalive, extra prompts for the Telnet login, and the local shell. A Telnet host's username and saved password are sent once each, when the server asks. Write `Benutzer` for the prompt `Benutzer:`, and `User>` for `User>`.
- **Serial:** default serial port options.

The native terminal has no option to brighten bold text, so it ignores the saved **Brighten bold colors** setting. Native scrollback is a byte budget of about 160 bytes per configured line.

## Data

KaliumTerm reads the Rust application's saved data format and keeps it in a folder named `kaliumterm`. When it starts, KaliumTerm renames a data folder from a former name (`kyroterm`, or else `kryoterm`) to `kaliumterm`, and it moves each saved password from the old keychain names (`kyroterm`, `kryoterm`) to `kaliumterm` the first time it reads it. The Rust application still uses its own name, `termdeck`, so it does not share this data. Set `KALIUMTERM_DATA` to an alternate directory to test with a separate library. Close the Rust application before you edit the same library in Go.

## Automation

Builds tagged `e2e` include MyGo's automation plugin. Set `MYGO_AUTOMATION` to a socket path and drive the window with `mygo-automation`:

```sh
go build -tags e2e -o kaliumterm-e2e.exe .
```

## License

KaliumTerm is licensed under the [GNU Affero General Public License, version 3 only](LICENSE). The bundled Ghostty terminal library is distributed under its MIT license. GitHub releases link to the source for each release tag, including the MyGo patches and release build workflow.
