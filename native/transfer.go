package native

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Unix file types in sftpEntry.Mode.
const (
	modeType = 0o170000
	modeDir  = 0o040000
	modeFile = 0o100000
	modeLink = 0o120000
)

func (e sftpEntry) isLink() bool { return e.Mode&modeType == modeLink }

// isFile reports an ordinary file. A server that sends no mode leaves it 0.
func (e sftpEntry) isFile() bool {
	return !e.IsDir && (e.Mode&modeType == modeFile || e.Mode&modeType == 0)
}

// fileSystem is a side of the file manager: this computer or an SSH host.
// Its entries describe symbolic links themselves, never what they point to.
type fileSystem interface {
	// list resolves dir ("" is the start folder) and lists it.
	list(dir string) (string, []sftpEntry, error)
	lstat(name string) (sftpEntry, error)
	mkdir(name string) error
	rename(name, next string) error
	remove(name string, directory bool) error
	chmod(name string, mode uint32) error
	join(dir, name string) string
	parent(dir string) string
}

type localFiles struct{}

func localEntry(info fs.FileInfo) sftpEntry {
	e := sftpEntry{Name: info.Name(), Size: uint64(max(info.Size(), 0)), Modified: uint32(info.ModTime().Unix()), IsDir: info.IsDir()}
	switch {
	case info.IsDir():
		e.Mode = modeDir
	case info.Mode().IsRegular():
		e.Mode = modeFile
	case info.Mode()&fs.ModeSymlink != 0:
		e.Mode = modeLink
	default:
		e.Mode = 0o010000 // a pipe, socket, device or junction: not copied
	}
	// Go makes up permissions on Windows; the other side then uses its own defaults.
	if runtime.GOOS != "windows" {
		e.Mode |= uint32(info.Mode().Perm())
	}
	return e
}

func (localFiles) list(dir string) (string, []sftpEntry, error) {
	var err error
	if dir == "" {
		dir, err = os.UserHomeDir()
	} else {
		dir, err = filepath.Abs(dir)
	}
	if err != nil {
		return "", nil, err
	}
	found, err := os.ReadDir(dir)
	if err != nil {
		return "", nil, err
	}
	entries := make([]sftpEntry, 0, len(found))
	for _, f := range found {
		if info, err := f.Info(); err == nil { // else it went meanwhile
			entries = append(entries, localEntry(info))
		}
	}
	return dir, entries, nil
}

func (localFiles) lstat(name string) (sftpEntry, error) {
	info, err := os.Lstat(name)
	if err != nil {
		return sftpEntry{}, err
	}
	return localEntry(info), nil
}

func (localFiles) mkdir(name string) error              { return os.Mkdir(name, 0o755) }
func (localFiles) rename(name, next string) error       { return os.Rename(name, next) }
func (localFiles) remove(name string, _ bool) error     { return os.Remove(name) }
func (localFiles) chmod(name string, mode uint32) error { return os.Chmod(name, os.FileMode(mode)) }
func (localFiles) join(dir, name string) string         { return filepath.Join(dir, name) }
func (localFiles) parent(dir string) string             { return filepath.Dir(dir) }

func (f *fileSession) lstat(name string) (entry sftpEntry, err error) {
	err = f.run(name, func(c *sftpClient) error {
		entry, err = c.Lstat(name)
		return err
	})
	return entry, err
}

func (f *fileSession) chmod(name string, mode uint32) error {
	return f.run(name, func(c *sftpClient) error { return c.SetMode(name, mode) })
}

func (f *fileSession) join(dir, name string) string { return path.Join(dir, name) }
func (f *fileSession) parent(dir string) string     { return path.Dir(dir) }

// validateFilename accepts a single file or folder name.
func validateFilename(name string) error {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\x00") {
		return fmt.Errorf("Enter a single file or folder name")
	}
	return nil
}

// validLocalName accepts a name that makes one file inside its folder here.
// Names from a server are not trusted to.
func validLocalName(name string) bool {
	return validateFilename(name) == nil && filepath.IsLocal(name) && filepath.Base(name) == name &&
		(runtime.GOOS != "windows" || !strings.ContainsAny(name, `\:`))
}

// renameEntry renames without replacing: a local rename would silently.
func renameEntry(files fileSystem, dir, name, next string) error {
	_, local := files.(localFiles)
	if err := validateFilename(next); err != nil {
		return err
	}
	if local && !validLocalName(next) {
		return fmt.Errorf("%q cannot be used as a name here", next)
	}
	// On Windows and macOS a change of case alone finds the file itself.
	caseOnly := local && runtime.GOOS != "linux" && strings.EqualFold(name, next)
	if _, err := files.lstat(files.join(dir, next)); err == nil && !caseOnly {
		return fmt.Errorf("%s already exists", next)
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return files.rename(files.join(dir, name), files.join(dir, next))
}

type transferKind string

const (
	transferCopy   transferKind = "Copying"
	transferMove   transferKind = "Moving"
	transferDelete transferKind = "Deleting"
)

// conflictAnswer is what to do about a file that exists; all keeps the
// answer for the rest of the job.
type conflictAnswer struct{ overwrite, all bool }

type transferProgress struct {
	Name         string
	Files, Total int
	Bytes, Size  uint64
	Skipped      int
}

// transferJob copies, moves or deletes entries of a folder, with what is in
// them. An error stops it and leaves what was done.
type transferJob struct {
	kind     transferKind
	from, to fileSystem // to is nil for a delete; copies are between a local and a remote side
	fromDir  string
	toDir    string
	items    []sftpEntry
	conflict func(ctx context.Context, name string) (conflictAnswer, error)
	progress func(transferProgress)
	state    transferProgress
	always   *conflictAnswer
}

// transferNode is an entry with, for a folder, what it held when walked.
type transferNode struct {
	sftpEntry
	path     string
	children []*transferNode
}

const maxTransferDepth = 256

func (j *transferJob) run(ctx context.Context) error {
	nodes := make([]*transferNode, 0, len(j.items))
	for _, item := range j.items {
		n, err := j.walk(ctx, j.fromDir, item, 0)
		if err != nil {
			return err
		}
		nodes = append(nodes, n)
	}
	for _, n := range nodes {
		if j.kind == transferDelete {
			if err := j.delete(ctx, n); err != nil {
				return err
			}
		} else if _, err := j.copy(ctx, n, j.toDir); err != nil {
			return err
		}
	}
	return ctx.Err()
}

// walk reads the tree under an entry. Links are entries like files, so
// nothing outside the tree is reached.
func (j *transferJob) walk(ctx context.Context, dir string, entry sftpEntry, depth int) (*transferNode, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	n := &transferNode{sftpEntry: entry, path: j.from.join(dir, entry.Name)}
	if !entry.IsDir {
		j.state.Total++
		if j.kind != transferDelete && entry.isFile() {
			j.state.Size += entry.Size
		}
		return n, nil
	}
	if depth >= maxTransferDepth {
		return nil, fmt.Errorf("%s: folders are nested too deeply", n.path)
	}
	j.report(entry.Name)
	_, entries, err := j.from.list(n.path)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", n.path, err)
	}
	for _, e := range entries {
		child, err := j.walk(ctx, n.path, e, depth+1)
		if err != nil {
			return nil, err
		}
		n.children = append(n.children, child)
	}
	return n, nil
}

func (j *transferJob) report(name string) {
	j.state.Name = name
	if j.progress != nil {
		j.progress(j.state)
	}
}

func (j *transferJob) delete(ctx context.Context, n *transferNode) error {
	for _, child := range n.children {
		if err := j.delete(ctx, child); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	j.report(n.Name)
	if err := j.from.remove(n.path, n.IsDir); err != nil {
		return fmt.Errorf("%s: %w", n.path, err)
	}
	if !n.IsDir {
		j.state.Files++
		j.report(n.Name)
	}
	return nil
}

// copy copies n into dir and, for a move, removes it once copied. done is
// false when it, or something in it, was skipped.
func (j *transferJob) copy(ctx context.Context, n *transferNode, dir string) (done bool, err error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	j.report(n.Name)
	if !n.IsDir && !n.isFile() {
		j.state.Skipped++
		j.state.Files++
		j.report(n.Name)
		return false, nil
	}
	if _, local := j.to.(localFiles); local && !validLocalName(n.Name) {
		return false, fmt.Errorf("%q cannot be used as a name here", n.Name)
	}
	target := j.to.join(dir, n.Name)
	old, err := j.to.lstat(target)
	exists := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, fmt.Errorf("%s: %w", target, err)
	}
	if exists && (old.IsDir != n.IsDir || !old.IsDir && !old.isFile()) {
		return false, fmt.Errorf("%s already exists and is not the same kind of item", target)
	}
	if n.IsDir {
		done, err = j.copyFolder(ctx, n, target, exists)
	} else {
		done, err = j.copyFile(ctx, n, target, exists)
	}
	if err != nil || !done || j.kind != transferMove {
		return done, err
	}
	if !n.IsDir {
		// Both sides can be one folder, reached over SSH: the copy then
		// replaced the source. Deleting it would lose the file.
		now, err := j.from.lstat(n.path)
		if err != nil {
			return false, fmt.Errorf("%s: %w", n.path, err)
		}
		if now.Size != n.Size || now.Modified != n.Modified {
			return false, fmt.Errorf("%s changed while it was copied, so it was not deleted", n.path)
		}
		got, err := j.to.lstat(target)
		if err != nil {
			return false, fmt.Errorf("the copy of %s could not be checked, so it was not deleted: %w", n.path, err)
		}
		if !got.isFile() || got.Size != now.Size {
			return false, fmt.Errorf("the copy of %s is not the same size, so it was not deleted", n.path)
		}
	}
	if err := j.from.remove(n.path, n.IsDir); err != nil {
		return false, fmt.Errorf("copied, but could not delete %s: %w", n.path, err)
	}
	return true, nil
}

func (j *transferJob) copyFolder(ctx context.Context, n *transferNode, target string, exists bool) (bool, error) {
	if !exists {
		if err := j.to.mkdir(target); err != nil {
			return false, fmt.Errorf("%s: %w", target, err)
		}
	}
	all := true
	for _, child := range n.children {
		done, err := j.copy(ctx, child, target)
		if err != nil {
			return false, err
		}
		all = all && done
	}
	// Last, for a read-only folder to be filled first. A server without
	// permissions still has the files.
	if mode := n.Mode & 0o777; !exists && mode != 0 && runtime.GOOS != "windows" {
		_ = j.to.chmod(target, mode)
	}
	return all, nil
}

func (j *transferJob) copyFile(ctx context.Context, n *transferNode, target string, exists bool) (bool, error) {
	before := j.state.Bytes
	finish := func() {
		j.state.Files++
		j.state.Bytes = before + n.Size // whatever it had grown to
		j.report(n.Name)
	}
	if exists {
		answer := j.always
		if answer == nil {
			got, err := j.conflict(ctx, target)
			if err != nil {
				return false, err
			}
			if answer = &got; got.all {
				j.always = answer
			}
		}
		if !answer.overwrite {
			j.state.Skipped++
			finish()
			return false, nil
		}
	}
	count := func(bytes int) error {
		j.state.Bytes += uint64(bytes)
		j.report(n.Name)
		return ctx.Err()
	}
	var err error
	if remote, ok := j.to.(*fileSession); ok {
		err = uploadFrom(remote, n.path, target, n.Mode&0o777, count)
	} else {
		err = downloadTo(j.from.(*fileSession), n.path, target, count)
	}
	if err != nil {
		return false, fmt.Errorf("%s: %w", n.path, err)
	}
	finish()
	return true, nil
}

// countingReader and countingWriter report each piece, and end the copy
// with the error the report returns.
type countingReader struct {
	io.Reader
	count func(int) error
}

func (r countingReader) Read(p []byte) (int, error) {
	if err := r.count(0); err != nil {
		return 0, err
	}
	n, err := r.Reader.Read(p)
	if stop := r.count(n); stop != nil {
		return n, stop
	}
	return n, err
}

type countingWriter struct {
	io.Writer
	count func(int) error
}

func (w countingWriter) Write(p []byte) (int, error) {
	n, err := w.Writer.Write(p)
	if stop := w.count(n); err == nil {
		err = stop
	}
	return n, err
}

func uploadFrom(f *fileSession, local, remote string, mode uint32, count func(int) error) error {
	file, err := os.Open(local)
	if err != nil {
		return err
	}
	defer file.Close()
	return f.run(remote, func(c *sftpClient) error { return c.Upload(remote, countingReader{file, count}, mode) })
}

// downloadTo saves a remote file at name with its remote permissions,
// replacing it only once the download completed.
func downloadTo(f *fileSession, remote, name string, count func(int) error) error {
	file, err := os.CreateTemp(filepath.Dir(name), ".kaliumterm-download-*")
	if err != nil {
		return err
	}
	temp := file.Name()
	mode, err := f.download(remote, countingWriter{file, count})
	if err == nil {
		err = file.Sync() // a move deletes the remote file next
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil && mode != 0 {
		err = os.Chmod(temp, os.FileMode(mode))
	}
	if err == nil {
		err = os.Rename(temp, name)
	}
	if err != nil {
		_ = os.Remove(temp)
	}
	return err
}

// throttled passes on progress at most ten times a second.
func throttled(fn func(transferProgress)) func(transferProgress) {
	var last time.Time
	return func(p transferProgress) {
		if now := time.Now(); now.Sub(last) >= 100*time.Millisecond {
			last = now
			fn(p)
		}
	}
}
