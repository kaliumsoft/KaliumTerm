package native

import (
	"regexp"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kaliumterm/i18n"
)

func (a *nativeApp) findInTerminal(t *tab) {
	if !a.visible(t.id) {
		a.show(t.id)
	}
	t.findOpen.Set(true)
}

func terminalFindDialog(t *tab) {
	ui.Dialog(t.findOpen, func(panel ui.Element) {
		panel.Label(i18n.T("Find in terminal")).Style(s.Width(580), s.Gap(10))
		query, results, status := ui.NewSignal(""), ui.NewSignal(""), ui.NewSignal("")
		regex := ui.NewSignal(false)
		find := func() {
			if t.term == nil {
				results.Set("")
				status.Set(i18n.T("The terminal is unavailable."))
				return
			}
			matches, message := findTerminalText(t.term.Text(), query.Peek(), regex.Peek())
			results.Set(matches)
			status.Set(message)
		}
		ui.Text(i18n.T("Find in terminal")).Style(titleStyle)
		input := ui.TextInput(query).Placeholder(i18n.T("Search terminal buffer")).OnSubmit(find)
		input.Label(i18n.T("Search terminal buffer"))
		input.Focus()
		ui.Checkbox(regex, i18n.T("Regular expression"))
		ui.Text(status).Style(mutedText)
		ui.TextArea(results).ReadOnly(true).Lines(8, 8).Label(i18n.T("Search results"))
		ui.Row().Style(buttonRow).Children(func() {
			ui.Button(i18n.T("Close")).OnClick(func() { t.findOpen.Set(false) })
			ui.PrimaryButton(i18n.T("Find")).OnClick(find)
		})
	})
}

// findTerminalText lists matching lines in buffer order, including all lines
// covered by a multiline match. Several matches on one line share that line.
func findTerminalText(buffer, query string, regex bool) (string, string) {
	if query == "" {
		return "", i18n.T("Enter a search pattern.")
	}
	if !regex {
		query = "(?i)" + regexp.QuoteMeta(query)
	}
	pattern, err := regexp.Compile(query)
	if err != nil {
		return "", i18n.T("Invalid regular expression: %s", err.Error())
	}
	const limit = 1000
	matches := pattern.FindAllStringIndex(buffer, limit+1)
	if len(matches) == 0 {
		return "", i18n.T("No matches.")
	}
	var results strings.Builder
	end := -1
	for _, match := range matches[:min(len(matches), limit)] {
		start := strings.LastIndexByte(buffer[:match[0]], '\n') + 1
		if start > end {
			if end >= 0 {
				results.WriteByte('\n')
			}
			end = start
		}
		lineEnd := len(buffer)
		if offset := strings.IndexByte(buffer[match[1]:], '\n'); offset >= 0 {
			lineEnd = match[1] + offset
		}
		if lineEnd > end {
			results.WriteString(buffer[end:lineEnd])
			end = lineEnd
		}
	}
	if len(matches) > limit {
		return results.String(), i18n.T("Showing the first %d matches.", limit)
	}
	if len(matches) == 1 {
		return results.String(), i18n.T("1 match.")
	}
	return results.String(), i18n.T("%d matches.", len(matches))
}
