# Translating KaliumTerm

The interface ships in English (US and UK) and Spanish (Latin American and
Spain). A language is one flat JSON file
of `"English text": "translation"` pairs. A text with no translation shows in
English, so a partial file works.

## Regional variants

| File | Language | Content |
|------|----------|---------|
| `en.json` | English (US) | every text, the template |
| `en-GB.json` | English (UK) | only what differs |
| `es.json` | Español (Latinoamérica) | every text |
| `es-ES.json` | Español (España) | only what differs |

A regional file such as `es-ES.json` or a new `es-AR.json` needs only the
texts that differ, and `_name`. A text it lacks comes from its base language
(`es`), then from English. A `es.json` of your own also reaches `es-ES`,
except for the texts `es-ES` has itself.

With the language set to the system's, `es_ES` shows `es-ES`, other `es_*`
show `es`, and `en_GB`, `en_IE`, `en_AU`, `en_NZ`, `en_IN` and `en_ZA` show
`en-GB`.

## Add a language

1. Copy `i18n/locales/en.json` to `<code>.json`, where `<code>` is the language
   tag: `fr`, `de`, `pt-BR`.
2. Set `_name` to the language's own name, such as `Français`.
3. Translate the values. Never change the keys.

## Rules

- Keep the format verbs (`%s`, `%d`, `%w`) of the English text. To reorder
  them, number them: `%[2]s ... %[1]s`. Write a percent sign in a text with
  verbs as `%%`. A translation whose verbs differ is ignored.
- Keep names of protocols, products and keys (SSH, SFTP, TN5250, Ctrl) as they
  are.
- `2 Jan 2006` is a [Go date layout](https://pkg.go.dev/time#Layout). Month
  names stay English, so prefer a numeric layout such as `2/1/2006`.
- Texts in pairs such as `(%d pane)` and `(%d panes)` are the singular and the
  plural. There are only these two forms.

## Try it without building

Put the file in the `lang` folder of KaliumTerm's data folder (the one with its
saved data, `KALIUMTERM_DATA` if set):

- Linux: `~/.local/share/kaliumterm/lang/` (or under `XDG_DATA_HOME`)
- macOS: `~/Library/Application Support/kaliumterm/lang/`
- Windows: `%AppData%\kaliumterm\lang\`

Restart KaliumTerm and choose the language in Settings → Appearance →
Language. A file with the code of a built-in language overrides the texts it
has. A malformed file, or one over 1 MiB, is ignored and logged.

## Open a pull request

Add the file to `i18n/locales/` and run `go test ./i18n`, which lists missing
and unused texts and mismatched verbs. A built-in language must be complete; a
regional one (with `-` in its name) may be partial.

## For developers

- Wrap a displayed literal in `i18n.T("...")`, or `i18n.N(one, other, n)`.
- Never translate a value that is saved or compared. Mark it with
  `i18n.K("...")` where it is defined, and call `i18n.T` where it is shown.
- Do not call `i18n.T` in a package-level variable: the language is not loaded
  yet.
- After changing texts, run `go generate ./i18n` to rewrite `en.json`, then
  update the other languages.

## What stays in English

Names of protocols, products, keys and color schemes; what is sent to a host
(TSO, FTP and CL commands); the 5250 status line; exported data; program logs;
SSH prompts that mimic OpenSSH's; messages of the libraries and of the system;
and titles saved in session logs, such as "Local shell".
