package native

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	kalium3270 "github.com/kaliumsoft/Kalium3270"
	kalium5250 "github.com/kaliumsoft/Kalium5250"

	"kaliumterm/i18n"
)

// printerInput is the input of a 3287 or 5250 printer session, which takes no typing.
type printerInput struct{}

func (printerInput) Write(p []byte) (int, error) { return len(p), nil }
func (printerInput) Close() error                { return nil }

// openSpool opens a printer's output file for appending, so that nothing
// printed earlier is lost. A pipe or device would block or swallow the output.
func openSpool(path string) (*os.File, error) {
	if !filepath.IsAbs(path) {
		return nil, errors.New(i18n.T("enter the full path of the printer output file"))
	}
	info, err := os.Stat(path)
	switch {
	case err == nil && !info.Mode().IsRegular():
		return nil, fmt.Errorf(i18n.T("printer output %s is not a regular file"), path)
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return nil, err
	}
	return os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
}

// openPrinter connects s as the printer cfg describes, printing to path.
// wait returns once the session ended and the file is closed.
func openPrinter(ctx context.Context, cfg kalium3270.Config, path string, s *session) (wait func() error, _ error) {
	file, err := openSpool(path)
	if err != nil {
		return nil, err
	}
	// A job can end before Dial returns the session its status comes from.
	opened := make(chan struct{})
	defer close(opened)
	var printer *kalium3270.Session
	cfg.Printer.Output = file
	cfg.Printer.EndJob = func() error {
		<-opened
		if printer != nil {
			// PrinterStatus only reads counters, so it is safe here; it
			// counts this job once EndJob has returned.
			status := printer.PrinterStatus()
			fmt.Fprintf(s, i18n.T("%s  Job %d completed, %d bytes written in this session\n"),
				time.Now().Format(time.DateTime), status.Jobs+1, status.Bytes)
		}
		return nil
	}
	printer, err = dialMainframe(ctx, cfg)
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	fmt.Fprintf(s, i18n.T("3287 printer session, waiting for print jobs.\nOutput file: %s\n"), plainText(path))
	context.AfterFunc(ctx, func() { _ = printer.Close() })
	return func() error {
		<-printer.Done() // the library writes no more
		return errors.Join(printer.Err(), file.Close())
	}, nil
}

// openMidrangePrinter is openPrinter for TN5250. A refusal by the host is
// returned as it came, with its startup response code.
func openMidrangePrinter(ctx context.Context, cfg kalium5250.Config, path string, s *session) (wait func() error, _ error) {
	file, err := openSpool(path)
	if err != nil {
		return nil, err
	}
	// A job can end before Dial returns the session its status comes from.
	opened := make(chan struct{})
	defer close(opened)
	var printer *kalium5250.Session
	cfg.Printer.Output = file
	cfg.Printer.EndJob = func() error {
		<-opened
		if printer != nil {
			status := printer.PrinterStatus() // counts this job after EndJob returns
			fmt.Fprintf(s, i18n.T("%s  Job %d completed, %d bytes written in this session\n"),
				time.Now().Format(time.DateTime), status.Jobs+1, status.Bytes)
		}
		return nil
	}
	printer, err = dialMidrange(ctx, cfg)
	if err != nil {
		_ = file.Close()
		var refused *kalium5250.StartupError
		if errors.As(err, &refused) {
			return nil, refused
		}
		return nil, err
	}
	fmt.Fprintf(s, i18n.T("5250 printer session, waiting for print jobs.\nOutput file: %s\n"), plainText(path))
	context.AfterFunc(ctx, func() { _ = printer.Close() })
	return func() error {
		<-printer.Done() // the library writes no more
		err := printer.Err()
		// Either end closing is normal, unless it cut a job off.
		if (errors.Is(err, kalium5250.ErrClosed) || errors.Is(err, io.EOF)) &&
			!errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, kalium5250.ErrPrinterOutput) {
			err = nil
		}
		return errors.Join(err, file.Close())
	}, nil
}
