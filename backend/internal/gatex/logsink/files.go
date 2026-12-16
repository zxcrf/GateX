package logsink

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	fileHourLayout = "2006010215"
	writeBufBytes  = 1 << 20
)

// hourFiles writes the hourly files. Only the export goroutine uses it.
type hourFiles struct {
	dir    string
	prefix string
	loc    *time.Location
	offset time.Duration
	open   map[time.Time]*hourFile // by the start of the data hour
}

type hourFile struct {
	tmp, final string
	f          *os.File
	w          *bufio.Writer
}

func newHourFiles(cfg *Config) *hourFiles {
	return &hourFiles{dir: cfg.OutputDir, prefix: cfg.FilePrefix, loc: cfg.Location, offset: cfg.HourOffset, open: map[time.Time]*hourFile{}}
}

// hourOf is the start of the hour (in the configured zone) t falls in.
func (h *hourFiles) hourOf(t time.Time) time.Time {
	l := t.In(h.loc)
	return time.Date(l.Year(), l.Month(), l.Day(), l.Hour(), 0, 0, 0, h.loc)
}

// nameOf is the final file name of the data hour starting at hour.
func (h *hourFiles) nameOf(hour time.Time) string {
	return h.prefix + hour.Add(h.offset).In(h.loc).Format(fileHourLayout) + fileSuffix
}

// hourOfName is the data hour of a file name, the inverse of nameOf.
func (h *hourFiles) hourOfName(name string) (time.Time, bool) {
	s, ok := strings.CutPrefix(name, h.prefix)
	if !ok {
		return time.Time{}, false
	}
	s, ok = strings.CutSuffix(s, fileSuffix)
	if !ok || len(s) != len(fileHourLayout) {
		return time.Time{}, false
	}
	t, err := time.ParseInLocation(fileHourLayout, s, h.loc)
	if err != nil {
		return time.Time{}, false
	}
	return h.hourOf(t.Add(-h.offset)), true
}

// write appends one line to the file of the hour completed falls in.
func (h *hourFiles) write(completed time.Time, line []byte) error {
	hour := h.hourOf(completed)
	f := h.open[hour]
	if f == nil {
		final := filepath.Join(h.dir, h.nameOf(hour))
		tmp := final + tempSuffix
		file, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			return err
		}
		f = &hourFile{tmp: tmp, final: final, f: file, w: bufio.NewWriterSize(file, writeBufBytes)}
		h.open[hour] = f
	}
	if _, err := f.w.Write(line); err != nil {
		return err
	}
	return f.w.WriteByte('\n')
}

// flush hands every buffered line to the operating system.
func (h *hourFiles) flush() error {
	var errs []error
	for _, f := range h.open {
		if err := f.w.Flush(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// finalize closes and renames the files of every hour that ended at or before
// done (all of their requests are exported), and the temporary files a
// previous run left for such hours. It returns the final names, oldest first.
func (h *hourFiles) finalize(done time.Time) ([]string, error) {
	var names []string
	var errs []error
	for hour, f := range h.open {
		if hour.Add(time.Hour).After(done) {
			continue
		}
		if err := f.w.Flush(); err != nil {
			errs = append(errs, err)
			continue
		}
		if err := f.f.Sync(); err != nil {
			errs = append(errs, err)
			continue
		}
		if err := f.f.Close(); err != nil {
			errs = append(errs, err)
			continue
		}
		delete(h.open, hour)
		if err := publish(f.tmp, f.final); err != nil {
			errs = append(errs, err)
			continue
		}
		names = append(names, filepath.Base(f.final))
	}
	// Leftovers of a run that stopped between saving its position and renaming.
	entries, err := os.ReadDir(h.dir)
	if err != nil {
		errs = append(errs, err)
	}
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), tempSuffix)
		if !ok || e.IsDir() {
			continue
		}
		hour, ok := h.hourOfName(name)
		if !ok || hour.Add(time.Hour).After(done) {
			continue
		}
		if _, open := h.open[hour]; open {
			continue
		}
		final := filepath.Join(h.dir, name)
		if err := publish(final+tempSuffix, final); err != nil {
			errs = append(errs, err)
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)
	return names, errors.Join(errs...)
}

// close flushes and closes the open files, keeping them temporary: the next
// run appends to them.
func (h *hourFiles) close() error {
	var errs []error
	for hour, f := range h.open {
		if err := f.w.Flush(); err != nil {
			errs = append(errs, err)
		}
		if err := f.f.Close(); err != nil {
			errs = append(errs, err)
		}
		delete(h.open, hour)
	}
	return errors.Join(errs...)
}

// publish renames tmp to final. A final file that already exists (written by
// an earlier run of the same hour) is never overwritten: tmp is appended to it.
func publish(tmp, final string) error {
	if _, err := os.Stat(final); errors.Is(err, os.ErrNotExist) {
		return os.Rename(tmp, final)
	} else if err != nil {
		return err
	}
	src, err := os.Open(tmp)
	if err != nil {
		return err
	}
	dst, err := os.OpenFile(final, os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		_ = src.Close()
		return err
	}
	_, err = io.Copy(dst, src)
	_ = src.Close()
	if err == nil {
		err = dst.Sync()
	}
	if cerr := dst.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("appending %s to the existing %s: %w", filepath.Base(tmp), filepath.Base(final), err)
	}
	return os.Remove(tmp)
}
