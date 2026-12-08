//go:build embed || unit

package web

import (
	"bytes"
	"io"
	"io/fs"
	"path"
	"strings"
)

// contextBase is the context path with a trailing slash ("/" or "/gatex/").
func contextBase(cp string) string {
	if cp == "/" {
		return "/"
	}
	return cp + "/"
}

// contextFileExts are the app files that can carry the build-time base.
var contextFileExts = map[string]bool{
	".html": true, ".js": true, ".mjs": true, ".css": true, ".json": true, ".map": true,
	".svg": true, ".txt": true, ".webmanifest": true,
}

// withContextBase returns fsys with ContextPathPlaceholder replaced by base ("/" or "/gatex/") in
// every text file that contains it. The files are read once, here; the rest pass through.
func withContextBase(fsys fs.FS, base string) (fs.FS, error) {
	placeholder := []byte(ContextPathPlaceholder)
	repl := []byte(base)
	files := map[string][]byte{}
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !contextFileExts[strings.ToLower(path.Ext(p))] {
			return err
		}
		data, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		if bytes.Contains(data, placeholder) {
			files[p] = bytes.ReplaceAll(data, placeholder, repl)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &contextBaseFS{FS: fsys, files: files}, nil
}

type contextBaseFS struct {
	fs.FS
	files map[string][]byte
}

func (f *contextBaseFS) Open(name string) (fs.File, error) {
	data, ok := f.files[name]
	if !ok {
		return f.FS.Open(name)
	}
	orig, err := f.FS.Open(name)
	if err != nil {
		return nil, err
	}
	info, err := orig.Stat()
	_ = orig.Close()
	if err != nil {
		return nil, err
	}
	return &memFile{Reader: bytes.NewReader(data), info: memFileInfo{FileInfo: info, size: int64(len(data))}}, nil
}

type memFile struct {
	*bytes.Reader
	info memFileInfo
}

func (m *memFile) Stat() (fs.FileInfo, error) { return m.info, nil }
func (m *memFile) Close() error               { return nil }

var _ io.ReadSeeker = (*memFile)(nil)

type memFileInfo struct {
	fs.FileInfo
	size int64
}

func (i memFileInfo) Size() int64 { return i.size }
