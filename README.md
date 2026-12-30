# KaliumTerm

[Website](https://kaliumsoft.dev/kaliumterm/)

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
- **A + button** after the tabs. It opens **Library** on Hosts. Choose a saved host or **Quick connect…** for SSH, Telnet, 3270, Serial or SFTP.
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

The serial and local terminal transports use the operating system directly. Linux credential storage requires `secret-tool`. Build with cgo enabled on macOS to use the native Keychain.

## Library

Search the host list and choose **Connect** or **Edit** on a row. SSH hosts also offer **SFTP**. Right-click a row for more actions.

The Library manages saved hosts, keys, identities, port forwards, snippets, known hosts, settings and session logs. Use **Verify keys** on a saved SSH host to scan its public keys. Compare the fingerprints before trusting them.

Import OpenSSH configuration from pasted text or a file. You can also import Windows PuTTY sessions, and Termius JSON or IndexedDB data. The Termius importer uses the local OS keychain to read protected records. It imports passwords and private keys only when you select that option.

## Settings

Open **Settings…** from the ≡ menu, or press Ctrl+, (Command+, on macOS). Settings opens in a window of its own, so you can move it off the terminals, or onto another screen, and watch them change. Opening it again brings that window to the front. Changes save and apply to open terminals at once. The window has four sections:

- **Appearance:** interface theme (dark, light or match system), 17 terminal color schemes with a live preview (choose **CRT Green**, **CRT Amber** or **CRT DOS** for scanlines, a soft phosphor tint and darker edges), font family, font size (10 to 32), line height and ligatures. With GPU acceleration, CRT themes add phosphor bloom, curved scanlines and a rolling refresh band. Reduced motion disables the band.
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
