package native

import (
	"context"
	"github.com/egoist/mygo/ui"
)

type challenge struct {
	message string
	echo    bool
	reply   chan *string
}

func (s *session) challenge(ctx context.Context, message string, echo bool) (string, bool) {
	q := &challenge{message, echo, make(chan *string, 1)}
	select {
	case s.challenges <- q:
	case <-ctx.Done():
		return "", false
	}
	select {
	case answer := <-q.reply:
		if answer != nil {
			return *answer, true
		}
	case <-ctx.Done():
	}
	return "", false
}

func challengeDialog(shown *ui.Signal[*challenge]) {
	ui.DialogFor(shown, func(q *challenge, panel ui.Element) {
		panel.Label("SSH authentication").Style(dialogMedium)
		ui.Text("SSH authentication").Style(titleStyle)
		ui.Text(q.message)
		value := ui.NewSignal("")
		answered := false
		ui.OnCleanup(func() {
			if !answered {
				q.reply <- nil
			}
			value.Set("")
		})
		submit := func() {
			if answered {
				return
			}
			answered = true
			answer := value.Peek()
			shown.Set(nil)
			q.reply <- &answer
		}
		ui.TextInput(value).Password(!q.echo).OnSubmit(submit).Label("Answer").Focus()
		ui.Row().Style(buttonRow).Children(func() {
			ui.Button("Cancel").OnClick(func() { shown.Set(nil) })
			ui.PrimaryButton("Continue").OnClick(submit)
		})
	})
}
