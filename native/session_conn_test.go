package native

import (
	"bytes"
	"io"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeInput records what a session's program is sent and the size of its
// pseudo-terminal.
type fakeInput struct {
	mu         sync.Mutex
	written    bytes.Buffer
	rows, cols uint16
}

func (f *fakeInput) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.written.Write(p)
}

func (f *fakeInput) Close() error { return nil }

func (f *fakeInput) Resize(rows, cols uint16) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rows, f.cols = rows, cols
	return nil
}

func (f *fakeInput) String() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.written.String()
}

// readAvailable reads from c until it has want bytes or a second passed.
func readAvailable(t *testing.T, c io.Reader, want int) string {
	t.Helper()
	got := make(chan string, 1)
	go func() {
		var out []byte
		buffer := make([]byte, 256)
		for len(out) < want {
			n, err := c.Read(buffer)
			out = append(out, buffer[:n]...)
			if err != nil {
				break
			}
		}
		got <- string(out)
	}()
	select {
	case text := <-got:
		return text
	case <-time.After(time.Second):
		t.Fatalf("read of %d bytes timed out", want)
		return ""
	}
}

func TestSessionConnFanOutAndReplay(t *testing.T) {
	input := &fakeInput{}
	s := &session{info: sessionInfo{Interactive: true}, input: input, cancel: func() {}}
	_, _ = s.Write([]byte("before "))
	first := s.attach()
	second := s.attach()
	_, _ = s.Write([]byte("after"))
	for _, c := range []*sessionConn{first, second} {
		if got := readAvailable(t, c, len("before after")); got != "before after" {
			t.Fatalf("subscriber read %q", got)
		}
	}
	// A detached view stops receiving and the session keeps running.
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if n, err := first.Read(make([]byte, 8)); n != 0 || err != io.EOF {
		t.Fatalf("closed conn read %d, %v", n, err)
	}
	if _, ok := s.subscribers[first]; ok {
		t.Fatal("closed conn still subscribed")
	}
	_, _ = s.Write([]byte("!"))
	if got := readAvailable(t, second, 1); got != "!" {
		t.Fatalf("remaining subscriber read %q", got)
	}
	if s.closed {
		t.Fatal("closing a view closed the session")
	}
	// The end of the session ends the reads, after what came before.
	_, _ = s.Write([]byte("bye"))
	s.mu.Lock()
	s.closed = true
	for c := range s.subscribers {
		c.finish()
	}
	s.mu.Unlock()
	if got := readAvailable(t, second, 10); got != "bye" {
		t.Fatalf("read before EOF %q", got)
	}
}

func TestSessionConnDiscardedOutput(t *testing.T) {
	s := &session{info: sessionInfo{Interactive: true}, offset: 42, output: []byte("tail")}
	c := s.attach()
	want := discardedNotice + "tail"
	if got := readAvailable(t, c, len(want)); got != want {
		t.Fatalf("replay %q", got)
	}
}

func TestSessionConnLatin1(t *testing.T) {
	input := &fakeInput{}
	s := &session{info: sessionInfo{Interactive: true, Latin1: true}, input: input}
	c := s.attach()
	_, _ = s.Write([]byte{'c', 'a', 'f', 0xe9, ' ', 0xff})
	if got := readAvailable(t, c, len("café ÿ")); got != "café ÿ" {
		t.Fatalf("Latin-1 output shown as %q", got)
	}
	if n, err := c.Write([]byte("é€x")); err != nil || n != len("é€x") {
		t.Fatalf("write %d, %v", n, err)
	}
	if got := input.String(); got != "\xe9?x" {
		t.Fatalf("Latin-1 input sent as %q", got)
	}
}

func TestSessionConnResizeOrder(t *testing.T) {
	input := &fakeInput{}
	s := &session{info: sessionInfo{Interactive: true}, input: input}
	c := s.attach()
	if err := c.Resize(132, 43); err != nil {
		t.Fatal(err)
	}
	if input.rows != 43 || input.cols != 132 {
		t.Fatalf("pseudo-terminal sized %d rows × %d cols", input.rows, input.cols)
	}
	if err := c.Resize(0, 10); err == nil {
		t.Fatal("accepted an empty size")
	}
}

func TestSessionConnNonInteractive(t *testing.T) {
	input := &fakeInput{}
	s := &session{info: sessionInfo{}, input: input, local: true}
	c := s.attach()
	_, _ = s.Write([]byte("one\ntwo\r\nthree\r"))
	_, _ = s.Write([]byte("\nfour\n"))
	want := "one\r\ntwo\r\nthree\r\nfour\r\n"
	if got := readAvailable(t, c, len(want)); got != want {
		t.Fatalf("pipe output shown as %q", got)
	}
	// What is typed into the view of a pipe goes nowhere; the command
	// line writes to the session.
	if n, err := c.Write([]byte("typed")); err != nil || n != 5 || input.String() != "" {
		t.Fatalf("typed into a pipe: %d, %v, %q", n, err, input.String())
	}
	if err := s.writeInput([]byte("dir\n")); err != nil {
		t.Fatal(err)
	}
	want = "dir\n"
	if runtime.GOOS == "windows" {
		want = "dir\r\n"
	}
	if got := input.String(); got != want {
		t.Fatalf("command sent as %q, want %q", got, want)
	}
}

func TestSessionConnHandoff(t *testing.T) {
	s := &session{info: sessionInfo{Interactive: true}, input: &fakeInput{}}
	old := s.attach()
	_, _ = s.Write([]byte("unread"))
	next := old.handoff()
	_, _ = s.Write([]byte(" more"))
	if got := readAvailable(t, next, len("unread more")); got != "unread more" {
		t.Fatalf("handed-off read %q", got)
	}
	if n, err := old.Read(make([]byte, 4)); n != 0 || err != io.EOF {
		t.Fatalf("old conn read %d, %v", n, err)
	}
	if len(s.subscribers) != 1 {
		t.Fatalf("%d subscribers", len(s.subscribers))
	}
}

func TestSessionConnBacklogLimit(t *testing.T) {
	s := &session{info: sessionInfo{Interactive: true}, input: &fakeInput{}}
	c := s.attach()
	chunk := strings.Repeat("x", 1<<20)
	for range 5 {
		_, _ = s.Write([]byte(chunk))
	}
	c.mu.Lock()
	pending := string(c.pending)
	c.mu.Unlock()
	if len(pending) > connBacklog+len(discardedNotice)+2 || !strings.HasPrefix(pending, "\r\n"+discardedNotice) {
		t.Fatalf("backlog of %d bytes, starting %q", len(pending), pending[:min(40, len(pending))])
	}
}

func TestSessionConnLatin1SplitWrite(t *testing.T) {
	input := &fakeInput{}
	s := &session{info: sessionInfo{Interactive: true, Latin1: true}, input: input}
	c := s.attach()
	// "é" (C3 A9) and "€" (E2 82 AC) split across writes, as a paste
	// sent in pieces.
	for _, piece := range [][]byte{{'a', 0xc3}, {0xa9, 0xe2}, {0x82}, {0xac, 'b'}} {
		if n, err := c.Write(piece); err != nil || n != len(piece) {
			t.Fatalf("write %d, %v", n, err)
		}
	}
	if got := input.String(); got != "a\xe9?b" {
		t.Fatalf("split input sent as %q", got)
	}
	// A broken sequence is still a '?' once a later byte shows it.
	_, _ = c.Write([]byte{0xc3})
	_, _ = c.Write([]byte{'x'})
	if got := input.String(); got != "a\xe9?b?x" {
		t.Fatalf("broken input sent as %q", got)
	}
}

func TestSafeCut(t *testing.T) {
	for _, test := range []struct{ in, want string }{
		{"\x1b[31mtail of line\nnext line", "next line"},
		{"\xa9rest", "rest"},
		{"\x82\xacrest", "rest"},
		{"plain", "plain"},
		{strings.Repeat("x", safeCutLine+10) + "\nlate", strings.Repeat("x", safeCutLine+10) + "\nlate"},
		{"", ""},
	} {
		if got := string(safeCut([]byte(test.in))); got != test.want {
			t.Errorf("safeCut(%q) = %q, want %q", test.in[:min(20, len(test.in))], got[:min(20, len(got))], test.want[:min(20, len(test.want))])
		}
	}
}

func TestSessionConnReplayAfterDiscardStartsCleanly(t *testing.T) {
	s := &session{info: sessionInfo{Interactive: true}, offset: 10, output: []byte("31mhalf an escape\r\nwhole line\r\n")}
	c := s.attach()
	want := discardedNotice + "whole line\r\n"
	if got := readAvailable(t, c, len(want)); got != want {
		t.Fatalf("replay %q", got)
	}
}

func TestSessionConnBacklogCutsAtLine(t *testing.T) {
	s := &session{info: sessionInfo{Interactive: true}, input: &fakeInput{}}
	c := s.attach()
	line := "\x1b[32m" + strings.Repeat("é", 40) + "\x1b[0m\r\n"
	for range connBacklog/len(line) + 50 {
		_, _ = s.Write([]byte(line))
	}
	c.mu.Lock()
	pending := string(c.pending)
	c.mu.Unlock()
	rest, ok := strings.CutPrefix(pending, "\r\n"+discardedNotice)
	if !ok || !strings.HasPrefix(rest, line) {
		t.Fatalf("backlog continues with %q", rest[:min(40, len(rest))])
	}
}

func TestGatedConnHoldsReadsUntilRelease(t *testing.T) {
	input := &fakeInput{}
	s := &session{info: sessionInfo{Interactive: true}, input: input}
	old := s.attach()
	g := newGatedConn(old)
	read := make(chan string, 1)
	go func() {
		buffer := make([]byte, 64)
		n, _ := g.Read(buffer)
		read <- string(buffer[:n])
	}()
	next := old.handoff()
	g.retarget(next)
	_, _ = s.Write([]byte("live"))
	select {
	case got := <-read:
		t.Fatalf("read %q before release", got)
	case <-time.After(50 * time.Millisecond):
	}
	// Writes and resizes reach the session meanwhile.
	if _, err := g.Write([]byte("k")); err != nil || input.String() != "k" {
		t.Fatalf("write before release: %v, %q", err, input.String())
	}
	if err := g.Resize(80, 24); err != nil || input.rows != 24 || input.cols != 80 {
		t.Fatalf("resize before release: %v", err)
	}
	g.release()
	select {
	case got := <-read:
		if got != "live" {
			t.Fatalf("read %q", got)
		}
	case <-time.After(time.Second):
		t.Fatal("read did not resume")
	}
	if err := g.Close(); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.subscribers[next]; ok {
		t.Fatal("closing a released gate left its connection subscribed")
	}
}

func TestGatedConnClosedBeforeRelease(t *testing.T) {
	s := &session{info: sessionInfo{Interactive: true}, input: &fakeInput{}}
	c := s.attach()
	g := newGatedConn(c)
	if err := g.Close(); err != nil {
		t.Fatal(err)
	}
	if n, err := g.Read(make([]byte, 4)); n != 0 || err != io.EOF {
		t.Fatalf("read %d, %v", n, err)
	}
	if _, ok := s.subscribers[c]; !ok {
		t.Fatal("an unreleased gate closed its owner's connection")
	}
}
