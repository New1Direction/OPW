package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"weightlink/wire"
)

type measuredFile struct {
	Path  string `json:"path"`
	Bytes int64  `json:"bytes"`
	Hash  string `json:"sha256"`
}
type manifest struct {
	Format string         `json:"format"`
	Model  string         `json:"model"`
	Files  []measuredFile `json:"files"`
}
type measurement struct {
	digest    string
	dirs      map[string]fs.FileInfo
	protected bool
	files     map[string]fs.FileInfo
}

func hash64(b []byte) string {
	sum := sha256.Sum256(b)
	return base64.RawURLEncoding.EncodeToString(sum[:])
}
func snapshotSame(a, b fs.FileInfo) bool {
	return a != nil && b != nil && a.Mode().IsRegular() && b.Mode().IsRegular() && os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}
func (m *measurement) unchanged() bool {
	for path, saved := range m.dirs {
		fi, e := os.Lstat(path)
		if e != nil || !fi.IsDir() || !os.SameFile(saved, fi) || !fi.ModTime().Equal(saved.ModTime()) || (m.protected && !readOnlyVolume(path)) {
			return false
		}
	}
	for path, saved := range m.files {
		fi, e := os.Lstat(path)
		if e != nil || !snapshotSame(saved, fi) || (m.protected && !readOnlyVolume(path)) {
			return false
		}
	}
	return true
}

type interruptReader struct {
	ctx context.Context
	r   io.Reader
}

func (c interruptReader) Read(b []byte) (int, error) {
	if e := c.ctx.Err(); e != nil {
		return 0, e
	}
	return c.r.Read(b)
}

// The manifest lives in the model bundle and covers every other regular file.
// Disallow symlinks and special files. A read-only mount is required in protected mode.
func scanBundle(ctx context.Context, path, model string, protected bool) (manifest, *measurement, error) {
	path = filepath.Clean(path)
	root := filepath.Dir(path)
	var spec = manifest{Format: "weightlink/weights/1", Model: model}
	m := &measurement{protected: protected, dirs: map[string]fs.FileInfo{}, files: map[string]fs.FileInfo{}}
	if !filepath.IsAbs(path) || root == "/" || !wire.ValidModel(model) {
		return spec, nil, errors.New("use an absolute manifest path inside the selected model directory and its exact model ID")
	}
	canonical, err := filepath.EvalSymlinks(root)
	if err != nil {
		return spec, nil, err
	}
	if canonical == "/" {
		return spec, nil, errors.New("choose a dedicated bundle, never the volume root")
	}
	root = canonical
	path = filepath.Join(root, filepath.Base(path))
	err = filepath.WalkDir(root, func(file string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if d.IsDir() {
			if len(m.dirs) >= 4096 {
				return errors.New("too many model directories")
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			m.dirs[file] = info
			return nil
		}
		if !d.Type().IsRegular() {
			return errors.New("model bundles cannot contain links or special files")
		}
		if file == path {
			return nil
		}
		if len(spec.Files) >= 4096 {
			return errors.New("too many model files")
		}
		rel, e := filepath.Rel(root, file)
		if e != nil || !fs.ValidPath(rel) || strings.ContainsAny(rel, "\n\r") {
			return errors.New("invalid model filename")
		}
		if protected && !readOnlyVolume(file) {
			return errors.New("protected model files require a read-only mount")
		}
		f, e := os.Open(file)
		if e != nil {
			return e
		}
		defer f.Close()
		fi, e := f.Stat()
		if e != nil || !fi.Mode().IsRegular() {
			return errors.New("invalid model file")
		}
		h := sha256.New()
		n, e := io.Copy(h, interruptReader{ctx, f})
		if e != nil {
			return e
		}
		after, e := os.Lstat(file)
		if e != nil || n != fi.Size() || !snapshotSame(fi, after) {
			return errors.New("model file changed while measuring")
		}
		m.files[file] = fi
		spec.Files = append(spec.Files, measuredFile{rel, n, base64.RawURLEncoding.EncodeToString(h.Sum(nil))})
		return nil
	})
	if err != nil {
		return spec, nil, err
	}
	if len(spec.Files) == 0 {
		return spec, nil, errors.New("empty model directory")
	}
	return spec, m, nil
}
func measure(ctx context.Context, path, model string, protected bool) (*measurement, error) {
	var declared manifest
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return nil, errors.New("expected a regular model manifest, up to 1 MiB")
	}
	b, err := os.ReadFile(path)
	if err != nil || decodeStrict(b, &declared) != nil || declared.Format != "weightlink/weights/1" || declared.Model != model {
		return nil, errors.New("manifest must match the selected model")
	}
	if protected && !readOnlyVolume(path) {
		return nil, errors.New("mount model bundle read-only")
	}
	got, m, err := scanBundle(ctx, path, model, protected)
	if err != nil {
		return nil, err
	}
	a, _ := json.Marshal(declared)
	actual, _ := json.Marshal(got)
	if !bytes.Equal(a, actual) {
		return nil, errors.New("model files do not match the manifest")
	}
	m.files[path] = info
	m.digest = hash64(b)
	if !m.unchanged() {
		return nil, errors.New("manifest or files changed")
	}
	return m, nil
}
func manifestCommand(ctx context.Context, args []string) error {
	f := flag.NewFlagSet("manifest", flag.ContinueOnError)
	path := f.String("out", "", "new manifest path inside a dedicated model directory")
	model := f.String("model", "", "exact service model ID")
	if err := f.Parse(args); err != nil {
		return err
	}
	if *path == "" || *model == "" || f.NArg() != 0 {
		return errors.New("supply --out and --model")
	}
	target, e := filepath.Abs(*path)
	if e != nil {
		return e
	}
	if _, e = os.Lstat(target); !os.IsNotExist(e) {
		return errors.New("choose a new manifest name")
	}
	m, _, e := scanBundle(ctx, target, *model, false)
	if e != nil {
		return e
	}
	b, e := json.MarshalIndent(m, "", "  ")
	if e != nil {
		return e
	}
	b = append(b, '\n')
	if len(b) > 1<<20 {
		return errors.New("manifest exceeds size limit")
	}
	if err := writePrivate(target, b); err != nil {
		return err
	}
	fmt.Println(hash64(b))
	return nil
}
