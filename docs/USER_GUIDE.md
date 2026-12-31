```
 ╔══════════════════════════════════════════════════════════════════╗
 ║                                                                  ║
 ║    K A L I U M T E R M                                           ║
 ║                                                                  ║
 ║    U S E R ' S   G U I D E                                       ║
 ║    and Reference Manual                                          ║
 ║                                                                  ║
 ║    Version 0.7     ·     For Windows, macOS and Linux            ║
 ║                                                                  ║
 ║    SSH · Telnet · TN3270 · TN5250 · Serial · SFTP · FTP          ║
 ║                                                                  ║
 ╚══════════════════════════════════════════════════════════════════╝
                        Kalium Software  ·  2026
```

**Thank you for choosing KaliumTerm!** You did not pay for it, but we are thanking you anyway. Please take a moment to read this manual before calling Technical Support. There is no Technical Support.

> ☛ **NOTE** marks something useful. ⚠ **WARNING** marks something that can cost you data, a locked user profile, or your afternoon.

---

## TABLE OF CONTENTS

1. [Getting Started](#chapter-1--getting-started)
2. [The Screen and You](#chapter-2--the-screen-and-you)
3. [The Library: Hosts, Keys and Identities](#chapter-3--the-library-hosts-keys-and-identities)
4. [Passwords and Automatic Login](#chapter-4--passwords-and-automatic-login)
5. [Snippets](#chapter-5--snippets)
6. [SSH, Telnet, Serial and Port Forwarding](#chapter-6--ssh-telnet-serial-and-port-forwarding)
7. [Moving Files with SFTP and FTP](#chapter-7--moving-files-with-sftp-and-ftp)
8. [The Mainframe (MVS, z/OS)](#chapter-8--the-mainframe-mvs-zos)
9. [IBM i (AS/400)](#chapter-9--ibm-i-as400)
10. [Macros and Key Bindings (5250)](#chapter-10--macros-and-key-bindings-5250)
11. [Settings](#chapter-11--settings)
12. [Troubleshooting](#chapter-12--troubleshooting)
13. [Safety and Security](#chapter-13--safety-and-security)
- [Appendix A: Keyboard Reference](#appendix-a--keyboard-reference)
- [Appendix B: Where Your Data Lives](#appendix-b--where-your-data-lives)
- [Registration Card](#registration-card)

---

## CHAPTER 1 · Getting Started

### 1.1 What you need

- A computer with Windows (x86-64), macOS, or Linux (x86-64).
- For SSH and SFTP: OpenSSH, or the Built-in SSH preview (section 6.2).
- Something to connect to. A toaster with a serial port qualifies.

No diskettes are included. Do not ask for diskette 2.

### 1.2 Installing

Download from the [releases page](https://github.com/kaliumsoft/KaliumTerm/releases/latest).

| System | What to do |
| --- | --- |
| Windows | Run `kaliumterm-windows-amd64-setup.exe`, then open KaliumTerm from the Start menu. |
| macOS | Open the `.dmg` for your Mac (`arm64` for Apple Silicon, `amd64` for Intel) and drag KaliumTerm into Applications. The images are not notarized, so macOS may block the first start. |
| Linux | `sudo sh ./kaliumterm-linux-amd64-install.sh`, or add `--user` and drop `sudo` to install only for you. |

### 1.3 Your first session

1. Start KaliumTerm.
2. Press **Ctrl+Shift+N** (Connect…).
3. Choose a protocol, type the host, and connect.

That is the whole ceremony. With no session open, the window shows your saved hosts as cards. Click a card to connect.

### 1.4 Updates

KaliumTerm looks for a new release when it starts and asks before downloading. **About KaliumTerm → Check for updates** checks at any time.

### 1.5 Starting from a command line

```sh
kaliumterm               # opens the window and gives your prompt back
kaliumterm --foreground  # keeps the terminal until the app quits (to see its log)
KALIUMTERM_DATA=/path kaliumterm   # use a separate library, for testing
```

### 1.6 Things to know on day one

- Closing a running session asks first. **Don't ask again** silences it.
- Selecting text copies it, and a right-click pastes. Both can be turned off (chapter 11).
- A link needs **Ctrl+click**, not a plain click (except hotspots on 5250 screens).

---

## CHAPTER 2 · The Screen and You

```
 ┌─ ≡ ─┬─ tab: nas ● ─┬─ tab: pub400 ● ─┬─ + ────────── ⌨  SFTP  ▣  _ □ × ┐
 │                                     │                                  │
 │   $ ls                              │              MAIN MENU           │
 │   backups  media  notes.md          │   Select one of the following:   │
 │                                     │                                  │
 │        pane 1                       │        pane 2                    │
 ├─────────────────────────────────────┴──────────────────────────────────┤
 │   keypad (3270 and 5250 sessions)                                      │
 └────────────────────────────────────────────────────────────────────────┘
```

### 2.1 Tabs

- The **dot** is green while the session runs and grey once it has ended.
- **Double-click** a tab to rename it. A blank name restores the original.
- **Right-click** a tab to duplicate, reconnect, move to a new window, change settings, or close.
- Drag a tab out of the window to give it a window of its own.

### 2.2 Split panes

Use the layout button (▣) to split side by side or top and bottom. You can also drag a tab onto a pane: the half it will occupy lights up. Drag the divider to resize.

### 2.3 Typing into many sessions at once

Press **⌨** (Send keystrokes) and tick the sessions. What you type in one ticked session goes to all of them.

> ⚠ **WARNING!** That includes passwords. Press **Stop** when you finish. `rm -rf` typed into twelve servers is a very efficient way to meet new people.

### 2.4 Finding, copying, linking

- **Find in terminal** (tab or terminal menu) searches the scrollback, with optional regular expressions.
- **Ctrl+click** (Command+click on macOS) opens a web link. In SSH sessions it can also download a file path.
- Pasting an **image** into an SSH session uploads it and types its remote path.

### 2.5 The home screen

With no session open you see your saved hosts as cards.

- **Sort by** last use (the default), name, address or group.
- **Show groups** splits the cards into sections.
- **Add host** and **New group** are right there.
- Right-click a card, or press its **⋯** button, for more.

**Icons.** KaliumTerm reads the login banner and draws an icon for the system: Ubuntu, Debian, Fedora, Red Hat, Arch, Alpine, Proxmox, TrueNAS, OpenWrt, FreeBSD, macOS, Windows and more. It runs no commands on your server. Wrong guess? Pick from the **Icon** menu, or **Detect automatically**.

### 2.6 Buttons and menus

| Control | What it gives you |
| --- | --- |
| **≡** | New local shell, Connect…, Sessions, Library, Send keystrokes, Settings…, About |
| **+** | Library on Hosts |
| **SFTP** | File browser for saved and connected hosts |
| **⌨** | Send keystrokes |
| **▣** | Split layout |

### 2.7 The tab menu

| Item | Does |
| --- | --- |
| Find in terminal | Search the scrollback |
| Rename tab… | A name of your choosing |
| Session settings… | Appearance and terminal settings for this tab only |
| Receive keystrokes | Include this tab in Send keystrokes |
| Duplicate session / in new window | The same connection again |
| Start SFTP, Start FTP, IBM i data… | Files and data, where the protocol has them |
| IND$FILE transfer…, Host files (TSO)… | 3270 only |
| Screen, Macros | 5250 only |
| Move to new window / Move to window | Rearranging the furniture |
| Reconnect / Stop reconnecting | After a lost connection |
| Layout | Split side by side, top and bottom, or one pane |
| Close | Goodbye |

Shift with a right-click opens the terminal's own menu. **Reset terminal**, there and in the tab's menu, puts back the terminal's modes when a killed program leaves them on, as when moving the mouse types `35;42;32M`. It keeps the scrollback and the connection, and sends nothing to the host. Press Enter after a reset, before you paste, so that the shell turns bracketed paste back on. It is not offered for 3270, 5250 screen or printer sessions.

### 2.8 Splits in depth

- Splitting asks what goes in the new pane: an open session, a new local shell or a new connection.
- The pane you type in has an accent border and a lit tab.
- Drop a tab of the split in the middle of another pane to swap them.
- Drag a tab out of a split (to another tab or the empty title bar) to separate it.
- With a split open, choosing the other direction rearranges all panes into one row or column.

### 2.9 Several windows

Drag a tab outside the window. Each window has its own tabs, and all share your hosts and settings. Drop a tab on another window's title bar to move it there, or on a pane to split it. A window closes when its last tab leaves.

### 2.10 When a connection drops

If a connection breaks unexpectedly, KaliumTerm reconnects and shows its progress; **Stop reconnecting** ends that. An ended session offers **Reconnect** and **Close** at the bottom of the pane. A 5250 session with automatic sign-on is never reconnected by itself (see 4.4).

### 2.11 Pictures in your terminal

Programs that speak the Kitty graphics protocol can show images, for example `kitten icat photo.png`. The iTerm2 image protocol is not supported.

Pasting an image into a **local** shell types the path of a private temporary file. In an **SSH** session, the image is uploaded to a private folder under `/tmp` on the host and its path is typed. Ask your AI assistant to look at it, or just admire it.

### 2.12 Downloading with a click

In an SSH session, **Ctrl+click** a file path or a `file:` link. KaliumTerm asks, then copies it to your Downloads folder. **Change folder…** picks another one, and closing the session offers to remember it for that host. A path to a folder opens the folder.

---

## CHAPTER 3 · The Library: Hosts, Keys and Identities

Press **Ctrl+Shift+L**. The Library holds everything you would otherwise keep on a yellow sticky note.

| Section | What goes in it |
| --- | --- |
| Hosts | Saved connections |
| Identities | A user name (and key) shared by several hosts |
| Keys | SSH private and public keys |
| Snippets | Saved commands |
| Port forwarding | Local, remote and dynamic tunnels |
| Known hosts | SSH host keys you trust |
| Session logs | A history of your connections |

### 3.1 Adding a host

1. **Library → Hosts → Add host**.
2. Choose the **Protocol**. The form changes to show only what that protocol uses.
3. Fill in **Label** and **Address**.
4. Optionally set **Group** and **Tags**.
5. Press **Save**.

Search the list at the top. Each row offers **Connect** and **Edit**; right-click for more.

### 3.2 Groups

A group exists while at least one host is in it. On the home screen, **New group** names a group and moves the hosts you select into it, and **Show groups** splits the cards into sections.

### 3.3 Importing

Arriving from another program? Use **Import SSH config**, **Import PuTTY sessions** or **Import Termius data**. Passwords and private keys are imported from Termius only if you tick the box.

> ☛ **NOTE** On Linux, importing Termius secrets needs `secret-tool`.

### 3.4 Identities

An identity is a user name kept in one place. Create it, save its password on it, then pick it in each host's **Identity** field.

On IBM i hosts, the identity's password is used when the host's **Username** is blank or the same as the identity's. A different user name on the host uses the host's own password.

### 3.5 Every field of a host

| Field | Protocols | Meaning |
| --- | --- | --- |
| Label | all | The name you see |
| Protocol | all | SSH, Telnet, 3270, 5250, Serial, Local |
| Address | network, serial | Host name, IP address or serial device |
| Port | network | Blank or default for the protocol |
| Username | SSH, Telnet, 5250 | Who you are |
| Identity | SSH, 5250 | Shared user name (and key) |
| SSH engine | SSH | System OpenSSH or Built-in SSH (Preview) |
| Use SSH agent | SSH | Instead of the selected key (Built-in SSH) |
| Key | SSH | A key from the Library |
| Jump host | SSH | Go through another saved host |
| Startup snippet | SSH | Run at connect |
| Download folder | SSH | Where clicked files go |
| Terminal type | SSH, Telnet, Serial, Local | The `TERM` value |
| Latin-1 | SSH, Telnet, Serial, Local | For hosts that do not speak UTF-8 |
| Shell | Local | Which shell to run |
| Baud rate | Serial | Blank uses Settings |
| Group, Tags | all | For organizing and searching |
| Skip close confirmation | all | No "are you sure?" for this host |

The 3270 fields are in chapter 8, and the 5250 fields in chapter 9.

### 3.6 Keys in depth

- **Import SSH key:** choose **Open file…** or paste a private or public key. The public half is derived from a private key.
- **Generate SSH key:** Ed25519 (recommended) or RSA.
- **Passphrase** on the key saves it for you.
- Replacing a saved private key asks first. The old one cannot be recovered.

### 3.7 Known hosts

On a saved SSH host, **Verify keys** scans its public keys and shows fingerprints. Compare them with what the server's administrator tells you before trusting them. **Known hosts** lists what you trust, and you can add or delete entries.

### 3.8 Session logs

The Library keeps a history: title, target, start time and outcome. It is a list of connections, **not** a recording of what was typed or shown.

- Filter by **Host**, **User**, **Newer than** and **Older than** (a date, or an age such as `7d`).
- Tick entries, then **Export…** (CSV) or **Delete selected**.

### 3.9 Importing in depth

- **SSH config:** paste the text or open the file. Settings that are not imported (a key or jump host, for example) are reported, so you can set them by hand.
- **PuTTY sessions:** from Windows.
- **Termius:** JSON or IndexedDB data; secrets only if you tick the box.

---

## CHAPTER 4 · Passwords and Automatic Login

### 4.1 Saving a password

1. In the Library, find the host or identity.
2. Open its row menu (**More**) and choose **Password** (**Passphrase** for a key).
3. Type it and save. Saving it blank removes it.

> ☛ **NOTE** If you change a host's address, port, protocol, user name or identity, its saved password is disconnected from it. Save it again. This is so that your password does not follow you to a stranger's server.

### 4.2 Where passwords go

Windows Credential Manager, the macOS Keychain, or Linux Secret Service through `secret-tool` (package `libsecret-tools`).

> ⚠ **WARNING!** Without `secret-tool`, KaliumTerm warns you and saves each password **unencrypted** in the `secrets` folder of its config folder. Only your user can read it, but backups of the folder contain it. After installing `secret-tool`, save the password again.

### 4.3 How automatic login works, per protocol

| Protocol | Automatic login |
| --- | --- |
| SSH | Uses your key or agent. A saved password or passphrase is answered for you. One-time codes are always asked. |
| Telnet | The saved user name and password are each sent once, when the server asks. |
| TN3270 | None. Type your `LOGON` like your ancestors did. |
| TN5250 | **Sign on automatically**, below. |

Does your Telnet server ask in another language? Add the prompt in **Settings → Connections**: write `Benutzer` for the prompt `Benutzer:`.

### 4.4 IBM i automatic sign-on

1. Edit the 5250 host.
2. Set **Username** (or choose an **Identity**) and save the password.
3. Tick **Sign on automatically with the user name and saved password**.
4. Set **Host password level (QPWDLVL)**: `2 or 3` keeps upper and lower case; `0 or 1` uppercases.
5. Optionally set a sign-on **program**, **menu** and **current library**.

The host must allow it (system value `QRMTSIGN`).

> ⚠ **WARNING!** A wrong password **or a wrong password level** counts as a failed sign-on. A few of those disable your user profile, and then you must find the one person who can enable it. That person is at lunch. KaliumTerm tries once and never reconnects these sessions by itself.

### 4.5 One-time codes and prompts

When SSH asks for a code, a window asks you. Codes are never saved. Passwords you typed in a session are kept in memory only, so SFTP can use them without asking again.

### 4.6 Removing a password

Choose **Password** on the record, leave it blank, save, and confirm **Remove**. Deleting a host deletes its saved password too.

---

## CHAPTER 5 · Snippets

A snippet is a command you are tired of typing.

### 5.1 Creating a snippet

1. **Library → Snippets → Add snippet**.
2. Give it a **Name** and, if you like, a **Package** (a label for sorting).
3. Write the **Script**, one command per line.
4. **Save**.

Example:

```sh
uptime
df -h /
```

### 5.2 Running it

- **Run in active session:** find the snippet in the Library and press the button. Each line is typed, followed by Enter.
- **At connect (SSH only):** edit the host and pick it under **Startup snippet**.

> ⚠ **WARNING!** A snippet is typed exactly as written. It does not wait for one command to finish, and it does not ask "are you sure?". Make sure the right tab is active.

---

## CHAPTER 6 · SSH, Telnet, Serial and Port Forwarding

### 6.1 SSH and host keys

SSH uses your system's OpenSSH, so your aliases and configuration work. If a host key is unknown or changed, the connection **stops** and shows fingerprints:

- **Save and connect** trusts a new host.
- **Replace and connect** removes the old keys first.
- **Don't connect** is the right answer when in doubt.

Your `~/.ssh/known_hosts` is never edited.

### 6.2 Built-in SSH (Preview)

No OpenSSH installed? Edit the host and set **SSH engine** to **Built-in SSH (Preview)**. It ignores OpenSSH configuration, so give a direct address and user name. Jump hosts must use it too.

### 6.3 Keys

**Library → Keys** offers **Import SSH key** and **Generate SSH key** (Ed25519 or RSA). Pick the key in a host's **Key** field.

### 6.4 Jump hosts

Set **Jump host** on a saved SSH host to go through another saved host.

### 6.5 Port forwarding

**Library → Port forwarding → Add rule**.

| Field | Meaning |
| --- | --- |
| Type | **Local**, **Remote** or **Dynamic** (SOCKS5) |
| SSH host | The saved host that carries the tunnel |
| Bind address, port | Where it listens (usually `127.0.0.1`) |
| Destination, port | Where it goes |

Press **Start**. It stays open until you press **Stop**. 3270 and 5250 hosts can start a Local forward for you, with **Start local port forward first**.

### 6.6 Telnet, Serial, local shell

- **Telnet:** address, port 23. It is not encrypted. Everyone knows. Now you do too.
- **Serial:** pick the **Device** and **Baud rate**. Defaults live in **Settings → Serial**.
- **Local:** your own shell. **Ctrl+Shift+T** opens one.

### 6.7 Serial settings

| Setting | Choices |
| --- | --- |
| Device | The ports found on your computer, or type one |
| Baud rate | 300 to 921600 |
| Data bits | 5, 6, 7, 8 |
| Stop bits | 1, 2 |
| Parity | None, Even, Odd |
| Flow control | None, Hardware, Software |
| Latin-1 | For old equipment |

On Linux, your user usually needs to be in the `dialout` group.

### 6.8 Forwarding in practice

**Local:** reach a database behind a server. Listen on `127.0.0.1:15432`, destination `localhost:5432`, via your server.

**Remote:** let the server reach a service on your computer.

**Dynamic:** a SOCKS5 proxy; point your browser at the bind port.

A running rule has its own tab. **Show** jumps to it and **Stop** ends it.

---

## CHAPTER 7 · Moving Files with SFTP and FTP

Press the **SFTP** button, or use the menu of a connected tab. You get two panes: your computer on the left, the host on the right. Users of a certain blue file manager will feel at home.

| Key | Action |
| --- | --- |
| Tab | Switch pane |
| Enter / Backspace | Open folder / go up |
| Insert, Ctrl+click, Shift+click | Mark files |
| F2 | Rename |
| F3 | File info |
| F5 | Copy to the other side |
| F6 | Move to the other side |
| F7 | New folder |
| F8 | Delete |
| F10 | Close |
| Ctrl+R | List again |

You can also drag between panes, or drop files from your desktop onto the host pane. Transfers queue, and your terminals stay usable.

> ☛ **NOTE** A moved file is deleted only after its copy has the same size. Symbolic links are skipped.

For **FTP and FTPS** (IBM i hosts, or **Quick connect**):

- **FTPS explicit** (port 21) is the default. **FTPS implicit** uses port 990.
- **Plain FTP** sends your password and files unencrypted. It asks first. Say no.

### 7.1 Which button?

| You have | Use |
| --- | --- |
| A saved SSH host | **SFTP** button, or **SFTP** on the host row |
| A connected SSH session | Tab menu → **Start SFTP** |
| A server you never saved | **SFTP → Quick connect**, `user@host` |
| An IBM i host | **SFTP** or **FTP** (chapter 9) |
| An MVS/TSO session | **Host files (TSO)…** (chapter 8) |

SFTP logs in on its own connection, using the password you typed or saved, and otherwise asks.

### 7.2 While files are moving

- Transfers **queue**. Keep browsing, or go back to your terminal.
- If a file exists, choose **Skip**, **Skip all**, **Overwrite** or **Overwrite all**.
- **Cancel** stops the running transfer.
- Closing the window during a transfer asks first.
- Folders are copied, moved and deleted with everything in them.
- Deleting cannot be undone. There is no Recycle Bin on the other side.
- Uploads are written beside the target and renamed, so a failed upload keeps the old file (IBM i members excepted).

---

## CHAPTER 8 · The Mainframe (MVS, z/OS)

### 8.1 Connecting

Choose **3270** in Quick connect, or save a host.

- A blank port means **992 with TLS**. Other ports are plain TN3270.
- **Use STARTTLS** (saved hosts) upgrades a plain connection, usually on port 23.
- **Model:** 2 (24×80), 3 (32×80), 4 (43×80), 5 (27×132).
- **LU names:** comma-separated, tried in order.
- Old hosts: **Minimum TLS version** can be lowered. It is weak; use it only if you must.

Practising at home with TK5? Try `localhost`, port `3270`.

### 8.2 The keypad

Below the screen you find PF1–PF24, PA1–PA3, Dup, Field Mark, Cursor Select, Compose and Enter. Your keyboard works too; see Appendix A.

### 8.3 IND$FILE transfer

1. Sign on and get to the **TSO READY** prompt (or your VM or CICS equivalent). The keyboard must be unlocked.
2. Press **IND$FILE…** on the keypad, or use the tab menu.
3. Choose **Download** or **Upload**.
4. Type the **Host file name**.
5. Choose the host type: `tso`, `vm` or `cics`.
6. Tick **Text** to translate characters and line ends. Leave it off for binary files.
7. For uploads, **Append** adds to the host file.
8. **Choose file…**, then **Start**.

A progress bar shows the bytes. **Cancel** stops it; if part of a download is kept, the message says where.

> ⚠ **WARNING!** Uploading replaces the host file if it exists.

> ☛ **NOTE** Forgot to tick **Text**? Your JCL will arrive as modern art.

### 8.4 Host files (TSO)

Press **Files…** on the keypad for a two-pane view of your datasets. Type a **Dataset prefix** (such as your user ID) and press Enter.

- **Open** shows the members of a dataset; **Up** goes back.
- **Download** and **Upload** use IND$FILE for you.
- **Delete** asks first. Deleting a dataset deletes all its members.

The session must be at `READY`. KaliumTerm types TSO commands for you, so leave the screen alone while it works.

### 8.5 Printing (3287)

Give a saved 3270 host a **Printer output file** and it becomes a printer session. Print jobs are added to that file.

### 8.6 All the 3270 host options

| Option | Meaning |
| --- | --- |
| Port, Use STARTTLS | See 8.1 |
| Minimum TLS version | 1.2; lower only for old hosts |
| Accept any certificate | Unsafe: the server is not verified |
| Start local port forward first | Tunnel through SSH |
| Model | Screen size |
| Code page | 037, 1047, 1140, or double-byte 930, 933, 935, 937, 939 |
| LU names | Tried in order |
| Terminal type override | Send another terminal type than the model implies |
| Typeahead | Keep what you type while the keyboard is locked |
| Null space, Disable TN3270E | Compatibility switches; leave off unless needed |
| Printer output file | Makes it a printer session |
| Associate with the LU name(s) | Printer tied to a display LU |

### 8.7 3270 through SSH

1. Create a **Local** rule: `127.0.0.1:13270` to `localhost:3270` on the SSH server.
2. On the 3270 host, pick it under **Start local port forward first**.
3. Use address `127.0.0.1`, port `13270`.

KaliumTerm starts the tunnel, waits for it, then connects. The tunnel stays up until you stop it.

---

## CHAPTER 9 · IBM i (AS/400)

> ☛ **NOTE** IBM i support is new. Some features (printer sessions, the graphical interface, double-byte code pages, STARTTLS, SFTP) still need brave testers.

### 9.1 Connecting

Choose **5250** in Quick connect, or save a host.

- A blank port means **992 with TLS**.
- **Model:** 0 is 24×80; 1 also allows 27×132.
- **Code page:** 037 by default. Spanish speakers may want 284, German 273, and so on.
- **Device name:** names your display device.
- **Graphical interface:** lets the host send windows, menus and buttons.

Just looking? [PUB400.COM](https://pub400.com) offers free IBM i accounts.

### 9.2 The status line

| You see | It means |
| --- | --- |
| `X SYSTEM` | The host is thinking. Wait. |
| `X …` (other) | Keyboard locked after a mistake. Press **Esc** (Reset). |
| `X PASTE STOPPED` | Your paste had more text than there were fields. |
| `INSERT` | Insert mode is on. |
| `MSG` | You have a message waiting. |
| `REC` | A macro is recording. |

### 9.3 Screen tricks (the Screen menu)

- **Hotspots:** click `F3=Exit` to press F3. Web and mail addresses open too.
- **Mouse:** double-click sends Enter; the wheel rolls pages.
- **Sum selected area:** drag a rectangle over a column of numbers. No calculator.
- **Save as text / PNG**, **Print to PDF**, **Copy screen**.
- **Ruler**, **Crosshair**, **Column separators**.
- **Hex map:** shows the characters of your code page (single-byte code pages only).
- **Display messages:** types `DSPMSG`, only from a command line (`===>`).

### 9.4 Printing

Give a saved 5250 host a **Printer output file** (full path). Jobs are appended to it as text. Set **host print transform** (such as `*HPII`) to have the host produce printer data instead.

### 9.5 Files on IBM i

A saved 5250 host has **SFTP** and **FTP** buttons.

- **SFTP** needs `sshd` on the host and reaches the IFS. Set **SSH port** if it is not 22 (PUB400 uses 2222). The 5250 password is never sent to SSH.
- **FTP** needs no SSH. Libraries appear under `/QSYS.LIB`, for example `/QSYS.LIB/MYLIB.LIB/QCLSRC.FILE`. Files are sent as raw bytes: the server does not convert text.

> ⚠ **WARNING!** A member is written **in place**. If the upload fails, the member is left incomplete. Keep a copy.

### 9.6 IBM i data (the good stuff)

Choose **IBM i data…** in the tab menu of a connected session, or in **More** on a saved host. It uses FTP.

**Export a file member**

1. Type `LIBRARY/FILE` or `LIBRARY/FILE.MEMBER`, for example `QIWS/QCUSTCDT`.
2. **Load file**, and tick the fields you want.
3. Save as **CSV**, **Excel** or **HTML**.

**Export a query**

1. Type one `SELECT` or `WITH` statement.
2. **Run query**, then save.

**Spooled files**

1. **List spooled files** shows your newest 500.
2. **Open** one, then save it as **text** or **PDF**.

> ☛ **NOTE** You need authority for `MKDIR`, `CPYTOIMPF` and, for queries and spooled files, `RUNSQL`. Results are limited to 64 MiB and 200,000 records.

### 9.7 All the 5250 host options

| Option | Meaning |
| --- | --- |
| Port, Use STARTTLS | 992 is TLS; STARTTLS normally uses 23 |
| Minimum TLS version, Accept any certificate | As for 3270 |
| Start local port forward first | Tunnel through SSH |
| Model, Code page, Device name | See 9.1 |
| Graphical interface | See 9.8 |
| Run macro on connect | See chapter 10 |
| Printer output file, transform, font | See 9.4 |
| Username, Identity | Used by sign-on and FTP |
| Sign on automatically, password level, program, menu, library | See 4.4 |
| SSH port, FTP port, FTP security | See 9.5 |

**Code pages:** 037, 273, 277, 278, 280, 284, 285, 297, 424, 500, 870, 871, 875, 1025, 1026, 1047, 1112, 1140–1149. Double-byte (model 0 only): 930, 933, 935, 937, 939, 1364, 1388, 1399, 5026, 5035. Hebrew (424) shows in the order the host sends it.

### 9.8 The graphical interface

Turn it on and the host may draw windows, menu bars, radio buttons, check boxes, push buttons and scroll bars (as text characters, this is 5250 after all). Move with arrows or Tab. **Space**, or the choice's letter or number, selects; **Delete** deselects; **Enter** accepts. A click selects a choice.

### 9.9 Typing and pasting on a 5250 screen

- A paste **never** sends Enter or a function key.
- Text that does not fit a field flows into the next. Tabs and new lines move between fields.
- Text left over after the last field is dropped, and `X PASTE STOPPED` appears.
- `X WRONG WIDTH` (double-byte sessions) means that position wants the other character width.
- **Ctrl+A** is a prefix: Ctrl+A then a letter equals Alt+letter; Ctrl+A then F1–F12 gives F13–F24.

### 9.10 The 5250 keypad

F1–F24, PA1–PA3, Attn, SysReq, Field Exit, Field Minus, Dup, Erase, Print, Roll Up, Down, Left and Right, previous and next word, and cursor keys. Scroll it sideways in a narrow pane. Hide buttons you never use in **Settings → 5250**.

### 9.11 Sums, in detail

Drag a rectangle, then **Sum selected area…**. Words that are numbers are added, with a leading or trailing minus. The result says how many words were skipped, and **Copy total** takes it with you. Set the decimal and grouping separators in **Settings → 5250**.

### 9.12 Export details

- In CSV, text that a spreadsheet could read as a formula gets a leading apostrophe.
- Excel files keep text as text, and numbers over 15 digits stay exact as text.
- Packed, zoned, binary and date fields are converted by the host. CCSID 65535 data is not converted.
- A temporary folder `/tmp/kaliumterm-…` is created on the host and removed afterwards. If removal fails, the message names what is left.
- A single command may take about two minutes at most.
- A query may only read: statements that change data and `QCMDEXC` are refused. This stops accidents, not mischief.

---

## CHAPTER 10 · Macros and Key Bindings (5250)

*Macros are a 5250 feature. SSH users have snippets (Chapter 5).*

### 10.1 Recording

1. Get to the screen where your routine starts.
2. Tab menu → **Macros → Record macro**.
3. Do the thing. Type, press keys, use the keypad.
4. **Stop and save…** and give it a name.

### 10.2 Playing

- Choose it in **Macros**.
- Press its key, if you bound one in **Settings → 5250**.
- Run it automatically: edit the host and set **Run macro on connect**.

Press any key, or choose **Cancel macro**, to stop.

### 10.3 What macros will not do

**Passwords are never recorded.** Recording ends at the first character typed into a hidden field. Playback stops there so you can type it yourself. Want to be signed on automatically? Use automatic sign-on (4.4), then run your macro on connect.

### 10.4 Changing keys

**Settings → 5250** lists every action. **Add key…**, then press the key. A **×** removes a binding. **Reset to defaults…** restores the default keys and removes macro keys.

### 10.5 Managing macros

Rename and delete macros in **Settings → 5250**. Renaming updates the keys and hosts that use the macro. A macro plays only in its own session, even with Send keystrokes on. It waits for the keyboard to unlock after each key sent to the host, and stops on a keyboard error or when the session ends. Progress shows above the keypad.

Macros live in `tn5250.json`. Text you type in **visible** fields is saved as typed, so do not record secrets into ordinary fields.

---

## CHAPTER 11 · Settings

Press **Ctrl+,**. Changes apply to open terminals at once.

| Section | You can change |
| --- | --- |
| Appearance | Language, dark or light, 17 color schemes, font, size, line height, ligatures |
| Terminal | Cursor, scrollback, copy on select, right-click paste, links, download folder |
| Connections | Keepalive, Telnet login prompts, local shell |
| Serial | Default port settings |
| 5250 | Keys, macros, screen options, keypad buttons |

> ☛ **NOTE** Pick **CRT Amber** for the authentic 1987 experience. Scanlines included. Radiation not included.

Right-click a tab and choose **Session settings…** to change one session only.

### 11.1 Every setting

**Appearance:** language (11.2); interface theme (Dark, Light, Match system); terminal theme (17, including CRT Green, Amber and DOS); font family; font size (10–32, default 14); line height; ligatures.

**Terminal:** cursor shape (Block, Bar, Underline) and blinking; copy on select; right-click paste; open links; **Programs can copy** (lets tmux or vim over SSH set your clipboard; only for hosts you trust); scrollback lines (up to 100,000, default 40,000); confirm closing; download folder.

**Connections:** terminal type (default `xterm-256color`); keepalive interval (default 60 s, 0 is off); extra Telnet user and password prompts; local shell.

**Serial:** see 6.7.

**5250:** keys, macros, hotspots, ruler, crosshair, column separators, double click, mouse wheel, sum separators, keypad buttons.

With GPU acceleration, CRT themes add phosphor bloom and a rolling refresh band. **Reduced motion** turns the band off.

### 11.2 Language

**Settings → Appearance → Language.** Restart KaliumTerm to apply it. **System default** follows your computer.

| Choice | File |
| --- | --- |
| English (US) | `en` |
| English (UK) | `en-GB` |
| Español (Latinoamérica) | `es` |
| Español (España) | `es-ES` |

A text without a translation shows in English. Your sessions are not translated: the mainframe will keep speaking mainframe.

**Add or change a translation:** create a `lang` folder in your data folder (Appendix B) and put a `<code>.json` file in it, such as `pt-BR.json`:

```json
{
  "_name": "Português (Brasil)",
  "Cancel": "Cancelar"
}
```

The left side is the English text, exactly as the program shows it. A regional file such as `es-AR.json` needs only the lines that differ from `es`. A broken file is ignored. To share your translation with everyone, see [TRANSLATING.md](TRANSLATING.md).

---

## CHAPTER 12 · Troubleshooting

| Problem | Try this |
| --- | --- |
| "The terminal is unavailable" | The `libghostty-vt` library did not load. Reinstall, or go online once so it can be downloaded. |
| "Automatic sign-on needs a user name and a saved password" | Save the password on the host or its identity (4.1, 3.4). |
| Sign-on refused with `0004` | Wrong password or password level. **Do not keep trying.** |
| Printer session refused (`8902` and friends) | The host would not give you that device. Ask your administrator. |
| No answer from a STARTTLS host | It may not support STARTTLS. Try TLS on 992. |
| Certificate error | Fix the certificate. **Accept any certificate** works, but then anybody can be your server. |
| SFTP fails on IBM i | Is `sshd` running? Is the SSH port right? Try FTP. |
| Characters look wrong on 3270 or 5250 | Pick the host's code page. |
| It is something else | [Report it](https://github.com/kaliumsoft/KaliumTerm/issues). Include the version from **About KaliumTerm**. |

Have you tried reconnecting it? (We had to ask.)

---

## CHAPTER 13 · Safety and Security

- KaliumTerm never edits your `~/.ssh/known_hosts`.
- Unknown or changed host keys stop the connection.
- Telnet, plain FTP and plain TN3270/TN5250 are **not encrypted**. Use TLS, STARTTLS or SSH.
- Saved passwords go to the system's password store, or, with no password tool, to unencrypted files (4.2).
- Macros never record hidden fields. Automatic sign-on is tried once.
- Updates are checked against the SHA-256 digest GitHub publishes. You are asked before anything is downloaded; **Skip this version** stops the nagging.
- Backing up? Copy the folder in Appendix B. It may contain unencrypted passwords.

---

## APPENDIX A · Keyboard Reference

*Cut along the dotted line and tape to your monitor.*

```
- - - - - - - - - - - - - - - - ✂ - - - - - - - - - - - - - - - - -
```

### Application (Command instead of Ctrl on macOS)

| Keys | Action |
| --- | --- |
| Ctrl+Shift+T | New local shell |
| Ctrl+Shift+N | Connect… |
| Ctrl+Shift+L | Library |
| Ctrl+Shift+W | Close tab |
| Ctrl+, | Settings |

### Terminal

| Keys (Linux, Windows) | macOS | Action |
| --- | --- | --- |
| Ctrl+Shift+C, Ctrl+Insert | Command+C | Copy |
| Ctrl+Shift+V, Shift+Insert | Command+V | Paste |
| Ctrl+Shift+A | Command+A | Select all |
| Ctrl+= / Ctrl+- / Ctrl+0 | Command+= / - / 0 | Font larger, smaller, reset |

### 3270

| 3270 | Key |
| --- | --- |
| Enter / Newline | Enter / Ctrl+J, Alt+N |
| Tab / Back tab | Tab / Shift+Tab |
| Erase EOF | End |
| Insert mode | Insert, Alt+I |
| Erase input | Alt+E |
| Reset | Esc, Alt+R |
| PF1–PF12 / PF13–PF24 | F1–F12 / Shift+F1–F12 |
| PA1, PA2, PA3 | Alt+1, Alt+2, Alt+3 |
| Clear | Alt+C |
| Attn / SysReq | Alt+A / Alt+S |
| Dup / Field Mark | Alt+D / Alt+F |
| Cursor Select | Alt+L |
| Compose | Alt+O, then two characters |

Ctrl+A then a letter does the same as Alt+letter.

### 5250 (defaults)

| 5250 | Key |
| --- | --- |
| F1–F24 | F1–F12, Shift+F1–F12 |
| Roll Down / Roll Up | PgUp / PgDn |
| Roll Left / Right | Ctrl+PgUp / Ctrl+PgDn |
| Previous / next word | Ctrl+Left / Ctrl+Right |
| Reset | Esc, Alt+R |
| Field Exit / Field Minus | Ctrl+X / Ctrl+K |
| Erase EOF | End, Ctrl+E |
| New Line | Shift+Enter, Alt+N, Ctrl+N |
| Clear | Alt+C, Ctrl+L |
| Attn / SysReq / Help | Alt+A / Alt+S, Ctrl+O / Ctrl+U |
| Dup / Erase Input | Alt+D / Alt+E |

PA1–PA3 and Print are on the keypad only, until you bind them.

---

## APPENDIX B · Where Your Data Lives

| System | Folder |
| --- | --- |
| Linux | `~/.local/share/kaliumterm` |
| macOS | `~/Library/Application Support/kaliumterm` |
| Windows | `%AppData%\kaliumterm` |

| Item | Contents |
| --- | --- |
| `data.json` | Hosts, identities, snippets, rules, settings |
| `tn5250.json` | 5250 macros and key changes |
| `lang/` | Your own translation files (11.2) |
| `secrets/` | Unencrypted passwords, **only** if there is no password tool |

Set `KALIUMTERM_DATA` to use another folder.

---

## REGISTRATION CARD

```
 ┌───────────────────────────────────────────────────────────────┐
 │  Please complete and mail (do not mail this).                 │
 │                                                               │
 │  Name: ______________________________                         │
 │                                                               │
 │  Where did you hear about KaliumTerm?                         │
 │     [ ] BBS   [ ] Magazine cover disk   [ ] A forum flame     │
 │                                                               │
 │  Your computer has:                                           │
 │     [ ] 640K (enough for anybody)   [ ] More                  │
 │                                                               │
 │  Favourite key:  [ ] F3   [ ] F12   [ ] Esc, repeatedly       │
 └───────────────────────────────────────────────────────────────┘
```

KaliumTerm is free software under the [GNU AGPL, version 3 only](../LICENSE). No warranty, express or implied, including the warranty that your mainframe will like you.

```
 C:\> EXIT_
```
