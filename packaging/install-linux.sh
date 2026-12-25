#!/bin/sh
set -eu

case "$#:${1-}" in
    0:) prefix=/usr/local ;;
    1:--user) prefix=${HOME:?HOME is required for --user}/.local ;;
    *) printf 'Usage: sh %s [--user]\n' "$0" >&2; exit 1 ;;
esac

payload_line=$(awk '/^# KALIUMTERM_ARCHIVE_FOLLOWS$/ { print NR + 1; exit }' "$0")
if [ -z "$payload_line" ] || [ "$(uname -s)" != Linux ] || [ "$(uname -m)" != x86_64 ]; then
    echo 'This installer requires a Linux x86-64 system and a bundled archive.' >&2
    exit 1
fi

bindir=$prefix/bin
mkdir -p -- "$bindir"
staged=$(mktemp -d "$bindir/.kaliumterm.XXXXXX")
trap 'rm -rf -- "$staged"' EXIT
trap 'exit 1' HUP INT TERM
tail -n "+$payload_line" -- "$0" > "$staged/payload.tar.gz"
for file in kaliumterm libghostty-vt.so KaliumTerm-LICENSE.txt Ghostty-LICENSE.txt; do
    if ! tar -xOzf "$staged/payload.tar.gz" -- "$file" > "$staged/$file" || [ ! -s "$staged/$file" ]; then
        printf 'Installer payload is missing or damaged: %s\n' "$file" >&2
        exit 1
    fi
done
chmod 0755 "$staged/kaliumterm"
chmod 0644 "$staged/libghostty-vt.so"
install -Dm0644 -T -- "$staged/Ghostty-LICENSE.txt" "$prefix/share/doc/kaliumterm/Ghostty-LICENSE.txt"
install -Dm0644 -T -- "$staged/KaliumTerm-LICENSE.txt" "$prefix/share/doc/kaliumterm/KaliumTerm-LICENSE.txt"
mv -fT -- "$staged/libghostty-vt.so" "$bindir/libghostty-vt.so"
mv -fT -- "$staged/kaliumterm" "$bindir/kaliumterm"
# KyroTerm is the former name. Its license shows that this installer put it
# there; a link in its place keeps shortcuts working.
old_doc=$prefix/share/doc/kyroterm
if [ -f "$bindir/kyroterm" ] && [ ! -L "$bindir/kyroterm" ] && [ -f "$old_doc/KyroTerm-LICENSE.txt" ]; then
    ln -s kaliumterm "$staged/kyroterm"
    mv -fT -- "$staged/kyroterm" "$bindir/kyroterm"
    rm -f -- "$old_doc/KyroTerm-LICENSE.txt" "$old_doc/Ghostty-LICENSE.txt"
    rmdir -- "$old_doc" 2>/dev/null || true
fi
printf 'Installed KaliumTerm to %s\n' "$bindir/kaliumterm"
exit 0
# KALIUMTERM_ARCHIVE_FOLLOWS
