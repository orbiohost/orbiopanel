package commands

import (
	"archive/zip"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"syscall"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"

	"github.com/orbiopanel/orbiopanel/apps/agent/internal/pathsafe"
)

// openRead opens rel for reading without blocking on a FIFO the account
// may have put there; O_NONBLOCK changes nothing for regular files.
func openRead(r *os.Root, rel string) (*os.File, error) {
	return r.OpenFile(rel, os.O_RDONLY|syscall.O_NONBLOCK, 0)
}

// archiveName validates a zip entry name and returns it as a clean
// relative path ("" with ok for the archive's root folder entry). Names
// are untrusted: anything absolute, with "..", control characters or
// otherwise unsafe makes the whole archive unsafe.
func archiveName(raw string) (name string, dir bool, err error) {
	n := strings.ReplaceAll(raw, `\`, "/")
	dir = strings.HasSuffix(n, "/")
	n = strings.TrimSuffix(n, "/")
	if n == "" || strings.Contains(n, "//") {
		return "", dir, errArchiveUnsafe
	}
	c, err := pathsafe.Clean(n)
	if err != nil || c == "." || c != n {
		return "", dir, errArchiveUnsafe
	}
	return c, dir, nil
}

// ArchivePaths zips entries that share one parent folder into a new file.
func (s *Service) ArchivePaths(ctx context.Context, req *agentv1.ArchivePathsRequest) (*agentv1.ArchivePathsResponse, error) {
	if len(req.GetPaths()) == 0 || len(req.GetPaths()) > maxPathsPerCall {
		return nil, errTooMany
	}
	var parent string
	paths := make([]string, 0, len(req.GetPaths()))
	for i, raw := range req.GetPaths() {
		p, err := relPath(raw)
		if err != nil {
			return nil, err
		}
		if p == "." {
			return nil, errInvalidPath
		}
		if err := readable(p); err != nil {
			return nil, err
		}
		if i == 0 {
			parent = path.Dir(p)
		} else if path.Dir(p) != parent {
			return nil, errArchiveSameFolder
		}
		paths = append(paths, p)
	}
	slices.Sort(paths)
	paths = slices.Compact(paths)
	dest, err := relPath(req.GetDest())
	if err != nil {
		return nil, err
	}
	if err := changeable(dest); err != nil {
		return nil, err
	}
	out := &agentv1.ArchivePathsResponse{}
	err = s.inHome(ctx, req.GetAccount(), func(r *os.Root) error {
		if _, err := r.Lstat(dest); err == nil {
			return errPathExists
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		tmp := path.Join(path.Dir(dest), ".orbio-"+randHex(8)+".tmp")
		f, err := createFile(r, tmp, 0o644)
		if err != nil {
			return err
		}
		a := &archiver{ctx: ctx, r: r, skip: tmp, zw: zip.NewWriter(f)}
		werr := func() error {
			for _, p := range paths {
				if err := a.add(p, path.Base(p), 0); err != nil {
					return err
				}
			}
			if err := a.zw.Close(); err != nil {
				return err
			}
			return f.Sync()
		}()
		if cerr := f.Close(); werr == nil {
			werr = cerr
		}
		if werr == nil {
			werr = placeNew(r, tmp, dest)
		}
		if werr != nil {
			_ = r.Remove(tmp)
			return werr
		}
		out.Files, out.Skipped = a.files, a.skipped
		out.Info, err = entryOf(r, dest, dest)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

type archiver struct {
	ctx     context.Context
	r       *os.Root
	skip    string // the archive being written
	zw      *zip.Writer
	entries int
	bytes   uint64
	files   uint32
	skipped uint32
}

func (a *archiver) count() error {
	a.entries++
	if a.entries > maxArchiveEntries {
		return errTooMany
	}
	return a.ctx.Err()
}

func (a *archiver) add(rel, name string, depth int) error {
	if rel == a.skip {
		return nil
	}
	if depth > maxWalkDepth {
		return errArchiveTooLarge
	}
	fi, err := a.r.Lstat(rel)
	if err != nil {
		return err
	}
	switch {
	case fi.IsDir():
		if err := a.count(); err != nil {
			return err
		}
		h := &zip.FileHeader{Name: name + "/", Modified: fi.ModTime()}
		h.SetMode(fs.ModeDir | fi.Mode().Perm())
		if _, err := a.zw.CreateHeader(h); err != nil {
			return err
		}
		d, err := openRead(a.r, rel)
		if err != nil {
			return err
		}
		names, err := d.Readdirnames(maxArchiveEntries + 1)
		_ = d.Close()
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		slices.Sort(names)
		for _, n := range names {
			if err := a.add(rel+"/"+n, name+"/"+n, depth+1); err != nil {
				return err
			}
		}
		return nil
	case fi.Mode().IsRegular():
		if err := a.count(); err != nil {
			return err
		}
		size := uint64(fi.Size()) //nolint:gosec // sizes are non-negative
		a.bytes += size
		if a.bytes > maxArchiveBytes {
			return errArchiveTooLarge
		}
		f, err := openRead(a.r, rel)
		if err != nil {
			return err
		}
		defer f.Close()
		if ofi, err := f.Stat(); err != nil || !ofi.Mode().IsRegular() {
			a.skipped++ // replaced while walking
			return nil
		}
		h := &zip.FileHeader{Name: name, Method: zip.Deflate, Modified: fi.ModTime()}
		h.SetMode(fi.Mode().Perm())
		w, err := a.zw.CreateHeader(h)
		if err != nil {
			return err
		}
		if _, err := io.Copy(w, io.LimitReader(f, fi.Size())); err != nil {
			return err
		}
		a.files++
		return nil
	}
	a.skipped++ // symlinks and special files are not archived
	return nil
}

type zipEntry struct {
	f    *zip.File
	name string
	dir  bool
}

// checkArchive validates every entry before anything is written.
func checkArchive(zr *zip.Reader, size int64) ([]zipEntry, uint32, error) {
	if len(zr.File) > maxArchiveEntries {
		return nil, 0, errTooMany
	}
	var total uint64
	var skipped uint32
	entries := make([]zipEntry, 0, len(zr.File))
	for _, f := range zr.File {
		name, dir, err := archiveName(f.Name)
		if err != nil {
			return nil, 0, err
		}
		mode := f.Mode()
		dir = dir || mode.IsDir()
		if !dir && !mode.IsRegular() {
			skipped++ // symlinks and special files are never created
			continue
		}
		if f.Flags&0x1 != 0 || (f.Method != zip.Store && f.Method != zip.Deflate) {
			return nil, 0, errArchiveInvalid
		}
		total += f.UncompressedSize64
		if total > maxArchiveBytes {
			return nil, 0, errArchiveTooLarge
		}
		entries = append(entries, zipEntry{f: f, name: name, dir: dir})
	}
	if total > 1<<20 && total/maxArchiveRatio > uint64(size) { //nolint:gosec // size is non-negative
		return nil, 0, errArchiveTooLarge
	}
	return entries, skipped, nil
}

// ExtractArchive unpacks a zip file into a new folder.
func (s *Service) ExtractArchive(ctx context.Context, req *agentv1.ExtractArchiveRequest) (*agentv1.ExtractArchiveResponse, error) {
	src, err := relPath(req.GetPath())
	if err != nil {
		return nil, err
	}
	if err := readable(src); err != nil {
		return nil, err
	}
	dest, err := relPath(req.GetDest())
	if err != nil {
		return nil, err
	}
	if err := changeable(dest); err != nil {
		return nil, err
	}
	out := &agentv1.ExtractArchiveResponse{}
	err = s.inHome(ctx, req.GetAccount(), func(r *os.Root) error {
		f, err := openRead(r, src)
		if err != nil {
			return err
		}
		defer f.Close()
		fi, err := f.Stat()
		if err != nil {
			return err
		}
		if !fi.Mode().IsRegular() {
			return errNotFile
		}
		zr, err := zip.NewReader(f, fi.Size())
		if err != nil {
			return errArchiveInvalid
		}
		entries, skipped, err := checkArchive(zr, fi.Size())
		if err != nil {
			return err
		}
		if err := makeDir(r, dest, 0o755); err != nil {
			return err
		}
		files, err := extractAll(ctx, r, dest, entries)
		if err != nil {
			_ = r.RemoveAll(dest)
			return err
		}
		out.Files, out.Skipped = files, skipped
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func extractAll(ctx context.Context, r *os.Root, dest string, entries []zipEntry) (uint32, error) {
	var files uint32
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		target := dest + "/" + e.name
		if e.dir {
			if err := mkdirAll(r, target); err != nil {
				return 0, err
			}
			continue
		}
		if err := mkdirAll(r, path.Dir(target)); err != nil {
			return 0, err
		}
		if err := extractFile(r, target, e.f); err != nil {
			return 0, err
		}
		files++
	}
	return files, nil
}

func extractFile(r *os.Root, target string, zf *zip.File) error {
	mode := fs.FileMode(0o644)
	if zf.Mode().Perm()&0o100 != 0 {
		mode = 0o755
	}
	rc, err := zf.Open()
	if err != nil {
		return errArchiveInvalid
	}
	defer rc.Close()
	w, err := createFile(r, target, mode)
	if err != nil {
		return err
	}
	// Never trust the declared size: stop one byte past it.
	n, err := io.Copy(w, io.LimitReader(rc, int64(zf.UncompressedSize64)+1)) //nolint:gosec // bounded by maxArchiveBytes
	if cerr := w.Close(); err == nil {
		err = cerr
	}
	switch {
	case err != nil && (errors.Is(err, zip.ErrChecksum) || errors.Is(err, zip.ErrFormat) || errors.Is(err, io.ErrUnexpectedEOF)):
		return errArchiveInvalid
	case err != nil:
		return err
	case uint64(n) != zf.UncompressedSize64: //nolint:gosec // n is non-negative
		return errArchiveInvalid
	}
	return nil
}
