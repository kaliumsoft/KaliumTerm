# Future ideas

- Display images in the terminal, with support similar to iTerm2.
- Drag a file onto the terminal and transfer it to the remote host over SFTP or SCP.
- Track the current remote user, host, and working directory in the terminal.

## Feasibility notes

- **Paste images:** Implemented. MyGo normalizes Windows bitmaps, macOS TIFF, and Linux image MIME formats to PNG. Local shells receive a quoted path inside a unique private system-temp directory. SSH sessions upload in the background to a random PNG filename inside a unique private directory under remote `/tmp`, then paste the quoted remote path. Authentication prompts appear in the terminal window without opening Files.
- **Display images:** Supported by the current MyGo terminal plugin: it decodes and paints Kitty graphics, including PNG payloads. Its protocol rendering tests pass. AI agents and programs should emit Kitty graphics sequences (for example through `kitten icat`); iTerm2's separate image protocol is not supported. Release builds bundle the pinned Ghostty library on Linux, Windows, and macOS. Verify the protocol in packaged builds on each platform as part of release QA.
- **Drag files into terminal:** Feasible. MyGo exposes terminal `OnDrop` with local file paths. For a local shell, paste quoted paths directly. For SSH sessions, upload with SFTP then paste quoted remote paths. SCP adds no value to the existing SSH transfer path. Drops onto the Files window already transfer files between local and remote panes.
- **Track remote user, host, and path:** Start without hooks by showing the configured SSH login user and destination host, plus the current directory when the shell reports OSC 7. MyGo already parses OSC 7 into `Terminal.Dir()` and has `OnDirChange`, but KaliumTerm does not use it yet. This gives useful path tracking for shells that already emit OSC 7, without changing remote startup files. It cannot reliably detect `sudo`, nested SSH, or shell user changes. Dynamic user/host tracking can follow later with optional shell integration and OSC 1337 parsing; OSC 7 can also carry a host, but that host field alone does not reliably identify the current user.

### iTerm2 references

- [Shell Integration](https://iterm2.com/documentation-shell-integration.html): scripts report prompt boundaries, command status, user, host, and current directory. SSH Integration can load these scripts on remote hosts.
- [Proprietary Escape Codes](https://iterm2.com/documentation-escape-codes.html): OSC 133 marks prompt/command boundaries; OSC 1337 `RemoteHost` reports user and host; OSC 7 reports host and path together.
