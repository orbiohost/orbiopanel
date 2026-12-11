package commands

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/orbiopanel/orbiopanel/apps/agent/internal/pathsafe"
)

// FilesConfig limits the file manager.
type FilesConfig struct {
	// MaxUploadBytes caps one upload; 0 means DefaultMaxUpload.
	MaxUploadBytes uint64
}

// DefaultMaxUpload is the largest upload when no limit is configured.
const DefaultMaxUpload = 2 << 30

const (
	maxListEntries    = 10000
	maxEditBytes      = 5 << 20
	maxChunkBytes     = 4 << 20
	readChunkBytes    = 256 << 10
	maxPathsPerCall   = 100
	maxTrashList      = 1000
	maxTrashDelete    = 1000
	maxArchiveEntries = 50000
	maxArchiveBytes   = 4 << 30
	// An archive may expand to at most this many times its own size (zip bombs).
	maxArchiveRatio = 200
	maxLinkTarget   = 1024
	maxWalkDepth    = 64
	maxTrashMeta    = 8 << 10
	// maxFileOps bounds concurrent file calls: each holds its own OS thread.
	maxFileOps = 32

	trashTop   = "trash"
	tmpTop     = "tmp"
	uploadsDir = "tmp/orbio-uploads"

	defaultTrashAge  = 7 * 24 * time.Hour
	minTrashAge      = 24 * time.Hour
	defaultUploadAge = 24 * time.Hour
	minUploadAge     = time.Hour
)

// Stable error messages of the file commands; the API maps them to
// user-facing errors.
var (
	errInvalidPath       = status.Error(codes.InvalidArgument, "invalid_path")
	errPathNotFound      = status.Error(codes.NotFound, "path_not_found")
	errPathExists        = status.Error(codes.AlreadyExists, "path_exists")
	errNotDir            = status.Error(codes.FailedPrecondition, "not_a_directory")
	errNotFile           = status.Error(codes.FailedPrecondition, "not_a_file")
	errIsSymlink         = status.Error(codes.FailedPrecondition, "path_is_symlink")
	errPermission        = status.Error(codes.PermissionDenied, "permission_denied")
	errReserved          = status.Error(codes.FailedPrecondition, "reserved_path")
	errFolderBlocked     = status.Error(codes.FailedPrecondition, "managed_folder_blocked")
	errTooLarge          = status.Error(codes.FailedPrecondition, "file_too_large")
	errChanged           = status.Error(codes.Aborted, "file_changed")
	errDiskFull          = status.Error(codes.ResourceExhausted, "disk_full")
	errUploadID          = status.Error(codes.InvalidArgument, "invalid_upload")
	errUploadMissing     = status.Error(codes.NotFound, "upload_not_found")
	errUploadOffset      = status.Error(codes.FailedPrecondition, "upload_offset_mismatch")
	errUploadTooLarge    = status.Error(codes.FailedPrecondition, "upload_too_large")
	errUploadIncomplete  = status.Error(codes.FailedPrecondition, "upload_incomplete")
	errTrashMissing      = status.Error(codes.NotFound, "trash_not_found")
	errTooMany           = status.Error(codes.InvalidArgument, "too_many_entries")
	errInvalidMode       = status.Error(codes.InvalidArgument, "invalid_mode")
	errArchiveInvalid    = status.Error(codes.FailedPrecondition, "archive_invalid")
	errArchiveTooLarge   = status.Error(codes.FailedPrecondition, "archive_too_large")
	errArchiveUnsafe     = status.Error(codes.FailedPrecondition, "archive_unsafe")
	errArchiveSameFolder = status.Error(codes.InvalidArgument, "archive_mixed_folders")
)

var (
	uploadIDRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	trashIDRe  = regexp.MustCompile(`^[0-9]{8}T[0-9]{6}\.[0-9]{9}Z-[0-9a-f]{8}$`)
)

const trashIDTime = "20060102T150405.000000000Z"

// reservedTop are the home's own top-level folders. They cannot be moved,
// trashed or changed, and "tmp" and "trash" are written only by the agent.
var reservedTop = map[string]bool{"logs": true, tmpTop: true, trashTop: true}

// relPath validates a path relative to the home; "." is the home itself.
func relPath(p string) (string, error) {
	c, err := pathsafe.Clean(p)
	if err != nil {
		return "", errInvalidPath
	}
	return c, nil
}

func topOf(c string) string {
	top, _, _ := strings.Cut(c, "/")
	return top
}

// inManaged reports whether c is "tmp" or "trash" or inside them.
func inManaged(c string) bool {
	t := topOf(c)
	return t == tmpTop || t == trashTop
}

// changeable checks that c may be created, replaced, moved or trashed.
func changeable(c string) error {
	if c == "." || reservedTop[c] || inManaged(c) {
		return errReserved
	}
	return nil
}

// readable checks that c may be read as a source (archives, extraction).
func readable(c string) error {
	if inManaged(c) {
		return errReserved
	}
	return nil
}

// inHome runs fn inside the account's home as the account's Linux user.
func (s *Service) inHome(ctx context.Context, ref *agentv1.AccountRef, fn func(r *os.Root) error) error {
	return s.inHomeAs(ctx, ref, false, fn)
}

// inHomeAs is inHome; asRoot keeps root's rights, for the few steps that
// must make files the account cannot touch (malware quarantine). os.Root
// still keeps every path inside the home.
func (s *Service) inHomeAs(ctx context.Context, ref *agentv1.AccountRef, asRoot bool, fn func(r *os.Root) error) error {
	name, uid, err := s.checkRef(ref)
	if err != nil {
		return err
	}
	if !s.host.isRoot() {
		return errNotRoot
	}
	idx, err := s.passwd()
	if err != nil {
		return err
	}
	e, ok := idx.byName[LinuxUserPrefix+name]
	if !ok {
		return errMissing
	}
	if e.UID != uid {
		return errConflict
	}
	if s.fileOps != nil {
		select {
		case s.fileOps <- struct{}{}:
			defer func() { <-s.fileOps }()
		case <-ctx.Done():
			return status.FromContextError(ctx.Err()).Err()
		}
	}
	run := func() error {
		r, err := s.host.openHome(s.home(name), uid)
		if err != nil {
			return err
		}
		defer r.Close()
		return fsError(fn(r))
	}
	if asRoot {
		return run()
	}
	return s.host.asUser(uid, e.GID, run)
}

// fsError turns file system errors into stable codes.
func fsError(err error) error {
	if err == nil {
		return nil
	}
	if _, ok := status.FromError(err); ok {
		return err
	}
	if code := errnoCode(err); code != nil {
		return code
	}
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return errPathNotFound
	case errors.Is(err, fs.ErrExist):
		return errPathExists
	case errors.Is(err, fs.ErrPermission):
		return errPermission
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return status.FromContextError(err).Err()
	case strings.Contains(err.Error(), "escapes"):
		// os.Root refused a path (through a symlink) that leaves the home.
		return errInvalidPath
	}
	return status.Error(codes.Internal, "file_error")
}

func kindOf(m fs.FileMode) agentv1.FileKind {
	switch {
	case m.IsRegular():
		return agentv1.FileKind_FILE_KIND_FILE
	case m.IsDir():
		return agentv1.FileKind_FILE_KIND_DIR
	case m&fs.ModeSymlink != 0:
		return agentv1.FileKind_FILE_KIND_SYMLINK
	}
	return agentv1.FileKind_FILE_KIND_OTHER
}

func modeBits(m fs.FileMode) uint32 {
	b := uint32(m.Perm())
	if m&fs.ModeSetuid != 0 {
		b |= 0o4000
	}
	if m&fs.ModeSetgid != 0 {
		b |= 0o2000
	}
	if m&fs.ModeSticky != 0 {
		b |= 0o1000
	}
	return b
}

// entryOf describes rel without following a final symlink.
func entryOf(r *os.Root, rel, name string) (*agentv1.FileEntry, error) {
	fi, err := r.Lstat(rel)
	if err != nil {
		return nil, err
	}
	e := &agentv1.FileEntry{Name: name, Kind: kindOf(fi.Mode()), Mode: modeBits(fi.Mode()), MtimeUnixNano: fi.ModTime().UnixNano()}
	if fi.Mode().IsRegular() {
		e.Size = uint64(fi.Size()) //nolint:gosec // sizes are non-negative
	}
	if fi.Mode()&fs.ModeSymlink != 0 {
		if t, err := r.Readlink(rel); err == nil {
			e.LinkTarget = truncUTF8(t, maxLinkTarget)
		}
	}
	return e, nil
}

func truncUTF8(s string, n int) string {
	s = strings.ToValidUTF8(s, "�")
	for len(s) > n {
		_, size := utf8.DecodeLastRuneInString(s)
		s = s[:len(s)-size]
	}
	return s
}

// ListDir lists one directory of the home.
func (s *Service) ListDir(ctx context.Context, req *agentv1.ListDirRequest) (*agentv1.ListDirResponse, error) {
	p, err := relPath(req.GetPath())
	if err != nil {
		return nil, err
	}
	out := &agentv1.ListDirResponse{}
	err = s.inHome(ctx, req.GetAccount(), func(r *os.Root) error {
		f, err := openRead(r, p)
		if err != nil {
			return err
		}
		defer f.Close()
		fi, err := f.Stat()
		if err != nil {
			return err
		}
		if !fi.IsDir() {
			return errNotDir
		}
		names, err := f.Readdirnames(maxListEntries + 1)
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		if len(names) > maxListEntries {
			names, out.Truncated = names[:maxListEntries], true
		}
		for _, n := range names {
			if !utf8.ValidString(n) {
				out.Hidden++
				continue
			}
			e, err := entryOf(r, path.Join(p, n), n)
			if errors.Is(err, fs.ErrNotExist) {
				continue // removed while listing
			}
			if err != nil {
				return err
			}
			out.Entries = append(out.Entries, e)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(out.Entries, func(a, b *agentv1.FileEntry) int {
		ad, bd := a.GetKind() == agentv1.FileKind_FILE_KIND_DIR, b.GetKind() == agentv1.FileKind_FILE_KIND_DIR
		if ad != bd {
			if ad {
				return -1
			}
			return 1
		}
		if c := strings.Compare(strings.ToLower(a.GetName()), strings.ToLower(b.GetName())); c != 0 {
			return c
		}
		return strings.Compare(a.GetName(), b.GetName())
	})
	return out, nil
}

// ReadFile streams a regular file.
func (s *Service) ReadFile(req *agentv1.ReadFileRequest, stream grpc.ServerStreamingServer[agentv1.ReadFileResponse]) error {
	p, err := relPath(req.GetPath())
	if err != nil {
		return err
	}
	if p == "." {
		return errNotFile
	}
	return s.inHome(stream.Context(), req.GetAccount(), func(r *os.Root) error {
		lfi, err := r.Lstat(p)
		if err != nil {
			return err
		}
		f, err := openRead(r, p)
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
		size := uint64(fi.Size()) //nolint:gosec // sizes are non-negative
		limit := req.GetMaxBytes()
		if limit > 0 && size > limit {
			return errTooLarge
		}
		info := &agentv1.FileEntry{Name: p, Kind: agentv1.FileKind_FILE_KIND_FILE, Size: size, Mode: modeBits(fi.Mode()), MtimeUnixNano: fi.ModTime().UnixNano()}
		if lfi.Mode()&fs.ModeSymlink != 0 {
			info.Kind = agentv1.FileKind_FILE_KIND_SYMLINK
			if t, err := r.Readlink(p); err == nil {
				info.LinkTarget = truncUTF8(t, maxLinkTarget)
			}
		}
		if err := stream.Send(&agentv1.ReadFileResponse{Info: info}); err != nil {
			return err
		}
		var src io.Reader = f
		if limit > 0 {
			src = io.LimitReader(f, int64(limit)) //nolint:gosec // limit is at most a few MiB from the API
		}
		buf := make([]byte, readChunkBytes)
		for {
			n, err := src.Read(buf)
			if n > 0 {
				if serr := stream.Send(&agentv1.ReadFileResponse{Data: buf[:n]}); serr != nil {
					return serr
				}
			}
			if errors.Is(err, io.EOF) {
				return nil
			}
			if err != nil {
				return err
			}
		}
	})
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// createFile makes a new file with exactly mode (the agent's umask is 077).
func createFile(r *os.Root, rel string, mode fs.FileMode) (*os.File, error) {
	f, err := r.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return nil, err
	}
	if err := f.Chmod(mode); err != nil {
		_ = f.Close()
		_ = r.Remove(rel)
		return nil, err
	}
	return f, nil
}

func makeDir(r *os.Root, rel string, mode fs.FileMode) error {
	if err := r.Mkdir(rel, mode); err != nil {
		return err
	}
	return r.Chmod(rel, mode)
}

// mkdirAll creates rel and any missing parents (0755), refusing to pass
// through anything that is not a real directory.
func mkdirAll(r *os.Root, rel string) error {
	if rel == "." {
		return nil
	}
	fi, err := r.Lstat(rel)
	if err == nil {
		if fi.IsDir() {
			return nil
		}
		return errNotDir
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := mkdirAll(r, path.Dir(rel)); err != nil {
		return err
	}
	if err := makeDir(r, rel, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return nil
}

// placeNew moves the finished temporary file tmp to dest, which must not
// exist: a hard link fails if dest appeared in the meantime, so nothing
// is ever replaced by accident.
func placeNew(r *os.Root, tmp, dest string) error {
	if err := r.Link(tmp, dest); err != nil {
		return err
	}
	return r.Remove(tmp)
}

// existingFile checks that dest may be replaced and returns its mode.
func existingFile(fi fs.FileInfo) (fs.FileMode, error) {
	switch {
	case fi.Mode()&fs.ModeSymlink != 0:
		return 0, errIsSymlink
	case !fi.Mode().IsRegular():
		return 0, errNotFile
	}
	return fi.Mode().Perm(), nil
}

// WriteFile replaces or creates a whole file (the editor).
func (s *Service) WriteFile(ctx context.Context, req *agentv1.WriteFileRequest) (*agentv1.WriteFileResponse, error) {
	p, err := relPath(req.GetPath())
	if err != nil {
		return nil, err
	}
	if err := changeable(p); err != nil {
		return nil, err
	}
	if len(req.GetContent()) > maxEditBytes {
		return nil, errTooLarge
	}
	out := &agentv1.WriteFileResponse{}
	err = s.inHome(ctx, req.GetAccount(), func(r *os.Root) error {
		mode := fs.FileMode(0o644)
		cur, err := r.Lstat(p)
		exists := err == nil
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if exists {
			if req.GetCreate() {
				return errPathExists
			}
			if mode, err = existingFile(cur); err != nil {
				return err
			}
			if exp := req.GetExpectedMtimeUnixNano(); exp != 0 && cur.ModTime().UnixNano() != exp {
				return errChanged
			}
		}
		tmp := path.Join(path.Dir(p), ".orbio-"+randHex(8)+".tmp")
		f, err := createFile(r, tmp, mode)
		if err != nil {
			return err
		}
		_, werr := f.Write(req.GetContent())
		if werr == nil {
			werr = f.Sync()
		}
		if cerr := f.Close(); werr == nil {
			werr = cerr
		}
		if werr == nil {
			if exists {
				werr = r.Rename(tmp, p)
			} else {
				werr = placeNew(r, tmp, p)
			}
		}
		if werr != nil {
			_ = r.Remove(tmp)
			return werr
		}
		out.Info, err = entryOf(r, p, p)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// managedDir makes sure rel ("tmp", "trash", "tmp/orbio-uploads") is a
// real directory, creating it (0700) when missing. A file or symlink of
// that name is not used: the account may not redirect the agent's writes.
func managedDir(r *os.Root, rel string) error {
	for _, d := range []string{topOf(rel), rel} {
		fi, err := r.Lstat(d)
		switch {
		case err == nil && fi.IsDir():
			continue
		case err == nil:
			return errFolderBlocked
		case !errors.Is(err, fs.ErrNotExist):
			return err
		}
		if err := makeDir(r, d, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
	}
	return nil
}

func (s *Service) maxUpload() uint64 {
	if s.Files.MaxUploadBytes > 0 {
		return s.Files.MaxUploadBytes
	}
	return DefaultMaxUpload
}

func uploadPart(id string) string { return uploadsDir + "/" + id + ".part" }

// UploadChunk appends to a staged upload.
func (s *Service) UploadChunk(ctx context.Context, req *agentv1.UploadChunkRequest) (*agentv1.UploadChunkResponse, error) {
	id := req.GetUploadId()
	if !uploadIDRe.MatchString(id) {
		return nil, errUploadID
	}
	data := req.GetData()
	if len(data) > maxChunkBytes {
		return nil, errUploadTooLarge
	}
	limit := s.maxUpload()
	if m := req.GetMaxTotal(); m > 0 && m < limit {
		limit = m
	}
	off := req.GetOffset()
	out := &agentv1.UploadChunkResponse{}
	err := s.inHome(ctx, req.GetAccount(), func(r *os.Root) error {
		if err := managedDir(r, uploadsDir); err != nil {
			return err
		}
		rel := uploadPart(id)
		flags := os.O_WRONLY
		if off == 0 {
			flags |= os.O_CREATE
		}
		f, err := r.OpenFile(rel, flags, 0o600)
		if errors.Is(err, fs.ErrNotExist) {
			return errUploadMissing
		}
		if err != nil {
			return err
		}
		defer f.Close()
		fi, err := f.Stat()
		if err != nil {
			return err
		}
		if !fi.Mode().IsRegular() {
			return errUploadMissing
		}
		have := uint64(fi.Size()) //nolint:gosec // sizes are non-negative
		out.Received = have
		if len(data) == 0 {
			return nil // a status query: how much has arrived
		}
		if have != off {
			return errUploadOffset
		}
		if off+uint64(len(data)) > limit {
			_ = f.Close()
			_ = r.Remove(rel)
			return errUploadTooLarge
		}
		if _, err := f.Seek(0, io.SeekEnd); err != nil {
			return err
		}
		if _, err := f.Write(data); err != nil {
			return err
		}
		out.Received = off + uint64(len(data))
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// FinishUpload moves a complete upload to its destination.
func (s *Service) FinishUpload(ctx context.Context, req *agentv1.FinishUploadRequest) (*agentv1.FinishUploadResponse, error) {
	id := req.GetUploadId()
	if !uploadIDRe.MatchString(id) {
		return nil, errUploadID
	}
	dest, err := relPath(req.GetPath())
	if err != nil {
		return nil, err
	}
	if err := changeable(dest); err != nil {
		return nil, err
	}
	out := &agentv1.FinishUploadResponse{}
	err = s.inHome(ctx, req.GetAccount(), func(r *os.Root) error {
		part := uploadPart(id)
		pfi, err := r.Lstat(part)
		if errors.Is(err, fs.ErrNotExist) {
			return errUploadMissing
		}
		if err != nil {
			return err
		}
		if !pfi.Mode().IsRegular() || uint64(pfi.Size()) != req.GetSize() { //nolint:gosec // sizes are non-negative
			return errUploadIncomplete
		}
		mode := fs.FileMode(0o644)
		cur, err := r.Lstat(dest)
		exists := err == nil
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if exists {
			if !req.GetOverwrite() {
				return errPathExists
			}
			if mode, err = existingFile(cur); err != nil {
				return err
			}
		}
		if err := r.Chmod(part, mode); err != nil {
			return err
		}
		if exists {
			err = r.Rename(part, dest)
		} else {
			err = placeNew(r, part, dest)
		}
		if err != nil {
			return err
		}
		out.Info, err = entryOf(r, dest, dest)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// AbortUpload deletes a staged upload.
func (s *Service) AbortUpload(ctx context.Context, req *agentv1.AbortUploadRequest) (*agentv1.AbortUploadResponse, error) {
	id := req.GetUploadId()
	if !uploadIDRe.MatchString(id) {
		return nil, errUploadID
	}
	err := s.inHome(ctx, req.GetAccount(), func(r *os.Root) error {
		if err := r.Remove(uploadPart(id)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &agentv1.AbortUploadResponse{}, nil
}

// MakeDir creates one folder (its parent must exist).
func (s *Service) MakeDir(ctx context.Context, req *agentv1.MakeDirRequest) (*agentv1.MakeDirResponse, error) {
	p, err := relPath(req.GetPath())
	if err != nil {
		return nil, err
	}
	if err := changeable(p); err != nil {
		return nil, err
	}
	err = s.inHome(ctx, req.GetAccount(), func(r *os.Root) error { return makeDir(r, p, 0o755) })
	if err != nil {
		return nil, err
	}
	return &agentv1.MakeDirResponse{}, nil
}

// MovePath renames or moves an entry without replacing anything.
func (s *Service) MovePath(ctx context.Context, req *agentv1.MovePathRequest) (*agentv1.MovePathResponse, error) {
	from, err := relPath(req.GetFrom())
	if err != nil {
		return nil, err
	}
	to, err := relPath(req.GetTo())
	if err != nil {
		return nil, err
	}
	if err := changeable(from); err != nil {
		return nil, err
	}
	if err := changeable(to); err != nil {
		return nil, err
	}
	if to == from || strings.HasPrefix(to, from+"/") {
		return nil, errInvalidPath // onto itself or into itself
	}
	err = s.inHome(ctx, req.GetAccount(), func(r *os.Root) error {
		if _, err := r.Lstat(from); err != nil {
			return err
		}
		if _, err := r.Lstat(to); err == nil {
			return errPathExists
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return r.Rename(from, to)
	})
	if err != nil {
		return nil, err
	}
	return &agentv1.MovePathResponse{}, nil
}

// ChmodPath sets permission bits.
func (s *Service) ChmodPath(ctx context.Context, req *agentv1.ChmodPathRequest) (*agentv1.ChmodPathResponse, error) {
	p, err := relPath(req.GetPath())
	if err != nil {
		return nil, err
	}
	if err := changeable(p); err != nil {
		return nil, err
	}
	if req.GetMode() > 0o777 {
		return nil, errInvalidMode
	}
	err = s.inHome(ctx, req.GetAccount(), func(r *os.Root) error {
		fi, err := r.Lstat(p)
		if err != nil {
			return err
		}
		if fi.Mode()&fs.ModeSymlink != 0 {
			return errIsSymlink // chmod would change the link's target
		}
		return r.Chmod(p, fs.FileMode(req.GetMode()))
	})
	if err != nil {
		return nil, err
	}
	return &agentv1.ChmodPathResponse{}, nil
}

// trashMeta is stored next to each trash entry as trash/<id>.json.
type trashMeta struct {
	Path string `json:"path"`
}

func newTrashID(now time.Time) string {
	return now.UTC().Format(trashIDTime) + "-" + randHex(4)
}

func trashTime(id string) (time.Time, bool) {
	t, err := time.Parse(trashIDTime, id[:strings.LastIndexByte(id, '-')])
	return t, err == nil
}

// TrashPaths moves entries into trash/<id>/, with their original path in
// trash/<id>.json.
func (s *Service) TrashPaths(ctx context.Context, req *agentv1.TrashPathsRequest) (*agentv1.TrashPathsResponse, error) {
	if len(req.GetPaths()) == 0 || len(req.GetPaths()) > maxPathsPerCall {
		return nil, errTooMany
	}
	paths := make([]string, 0, len(req.GetPaths()))
	for _, raw := range req.GetPaths() {
		p, err := relPath(raw)
		if err != nil {
			return nil, err
		}
		if err := changeable(p); err != nil {
			return nil, err
		}
		paths = append(paths, p)
	}
	out := &agentv1.TrashPathsResponse{}
	err := s.inHome(ctx, req.GetAccount(), func(r *os.Root) error {
		if err := managedDir(r, trashTop); err != nil {
			return err
		}
		for _, p := range paths {
			if err := ctx.Err(); err != nil {
				return err
			}
			if _, err := r.Lstat(p); err != nil {
				return err
			}
			id := newTrashID(time.Now())
			dir := trashTop + "/" + id
			if err := makeDir(r, dir, 0o700); err != nil {
				return err
			}
			meta, _ := json.Marshal(trashMeta{Path: p})
			if err := writeNew(r, dir+".json", meta, 0o600); err != nil {
				_ = r.Remove(dir)
				return err
			}
			if err := r.Rename(p, dir+"/"+path.Base(p)); err != nil {
				_ = r.Remove(dir)
				_ = r.Remove(dir + ".json")
				return err
			}
			out.Ids = append(out.Ids, id)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func writeNew(r *os.Root, rel string, b []byte, mode fs.FileMode) error {
	f, err := createFile(r, rel, mode)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = r.Remove(rel)
	}
	return err
}

// trashItem returns the original path and the entry inside trash/<id>/.
func trashItem(r *os.Root, id string) (orig, item string, err error) {
	f, err := openRead(r, trashTop+"/"+id+".json")
	if errors.Is(err, fs.ErrNotExist) {
		return "", "", errTrashMissing
	}
	if err != nil {
		return "", "", err
	}
	b, err := io.ReadAll(io.LimitReader(f, maxTrashMeta))
	_ = f.Close()
	if err != nil {
		return "", "", err
	}
	var m trashMeta
	if json.Unmarshal(b, &m) != nil {
		return "", "", errTrashMissing
	}
	// The account can edit its own trash: check the path like any other.
	if orig, err = relPath(m.Path); err != nil || changeable(orig) != nil {
		return "", "", errTrashMissing
	}
	d, err := openRead(r, trashTop+"/"+id)
	if err != nil {
		return "", "", errTrashMissing
	}
	names, err := d.Readdirnames(2)
	_ = d.Close()
	if err != nil || len(names) != 1 {
		return "", "", errTrashMissing
	}
	return orig, trashTop + "/" + id + "/" + names[0], nil
}

// ListTrash lists the trash, newest first.
func (s *Service) ListTrash(ctx context.Context, req *agentv1.ListTrashRequest) (*agentv1.ListTrashResponse, error) {
	out := &agentv1.ListTrashResponse{}
	err := s.inHome(ctx, req.GetAccount(), func(r *os.Root) error {
		ids, err := trashIDs(r)
		if err != nil {
			return err
		}
		if len(ids) > maxTrashList {
			ids, out.Truncated = ids[:maxTrashList], true
		}
		for _, id := range ids {
			orig, item, err := trashItem(r, id)
			if err != nil {
				continue // incomplete or edited entry: not listed, purged later
			}
			e, err := entryOf(r, item, orig)
			if err != nil {
				continue
			}
			t, _ := trashTime(id)
			out.Entries = append(out.Entries, &agentv1.TrashEntry{
				Id: id, OriginalPath: orig, DeletedUnixNano: t.UnixNano(), Kind: e.GetKind(), Size: e.GetSize(),
			})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// trashIDs returns the ids in trash/, newest first.
func trashIDs(r *os.Root) ([]string, error) {
	fi, err := r.Lstat(trashTop)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !fi.IsDir() {
		return nil, errFolderBlocked
	}
	d, err := openRead(r, trashTop)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	names, err := d.Readdirnames(-1)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, n := range names {
		if trashIDRe.MatchString(n) {
			ids = append(ids, n)
		}
	}
	slices.Sort(ids)
	slices.Reverse(ids)
	return ids, nil
}

// RestoreTrash moves a trash entry back.
func (s *Service) RestoreTrash(ctx context.Context, req *agentv1.RestoreTrashRequest) (*agentv1.RestoreTrashResponse, error) {
	id := req.GetId()
	if !trashIDRe.MatchString(id) {
		return nil, errTrashMissing
	}
	var to string
	if req.GetTo() != "" {
		var err error
		if to, err = relPath(req.GetTo()); err != nil {
			return nil, err
		}
		if err := changeable(to); err != nil {
			return nil, err
		}
	}
	out := &agentv1.RestoreTrashResponse{}
	err := s.inHome(ctx, req.GetAccount(), func(r *os.Root) error {
		orig, item, err := trashItem(r, id)
		if err != nil {
			return err
		}
		if to == "" {
			to = orig
		}
		if _, err := r.Lstat(to); err == nil {
			return errPathExists
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err := mkdirAll(r, path.Dir(to)); err != nil {
			return err
		}
		if err := r.Rename(item, to); err != nil {
			return err
		}
		_ = r.RemoveAll(trashTop + "/" + id)
		_ = r.Remove(trashTop + "/" + id + ".json")
		out.Path = to
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func removeTrash(r *os.Root, id string) error {
	if err := r.RemoveAll(trashTop + "/" + id); err != nil {
		return err
	}
	if err := r.Remove(trashTop + "/" + id + ".json"); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// DeleteTrash deletes trash entries for good.
func (s *Service) DeleteTrash(ctx context.Context, req *agentv1.DeleteTrashRequest) (*agentv1.DeleteTrashResponse, error) {
	if len(req.GetIds()) > maxTrashDelete || (len(req.GetIds()) == 0) != req.GetAll() {
		return nil, errTooMany
	}
	for _, id := range req.GetIds() {
		if !trashIDRe.MatchString(id) {
			return nil, errTrashMissing
		}
	}
	out := &agentv1.DeleteTrashResponse{}
	err := s.inHome(ctx, req.GetAccount(), func(r *os.Root) error {
		ids := req.GetIds()
		if req.GetAll() {
			var err error
			if ids, err = trashIDs(r); err != nil {
				return err
			}
		}
		for _, id := range ids {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := removeTrash(r, id); err != nil {
				return err
			}
			out.Deleted++
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// PurgeFiles deletes old trash entries and abandoned uploads.
func (s *Service) PurgeFiles(ctx context.Context, req *agentv1.PurgeFilesRequest) (*agentv1.PurgeFilesResponse, error) {
	trashAge := max(time.Duration(req.GetTrashOlderThanSeconds())*time.Second, minTrashAge) //nolint:gosec // bounded below
	if req.GetTrashOlderThanSeconds() == 0 {
		trashAge = defaultTrashAge
	}
	uploadAge := max(time.Duration(req.GetUploadsOlderThanSeconds())*time.Second, minUploadAge) //nolint:gosec // bounded below
	if req.GetUploadsOlderThanSeconds() == 0 {
		uploadAge = defaultUploadAge
	}
	now := time.Now()
	out := &agentv1.PurgeFilesResponse{}
	err := s.inHome(ctx, req.GetAccount(), func(r *os.Root) error {
		ids, err := trashIDs(r)
		if err != nil && !errors.Is(err, errFolderBlocked) {
			return err
		}
		for _, id := range ids {
			if t, ok := trashTime(id); ok && now.Sub(t) > trashAge {
				if err := removeTrash(r, id); err != nil {
					return err
				}
				out.TrashDeleted++
			}
		}
		fi, err := r.Lstat(uploadsDir)
		if errors.Is(err, fs.ErrNotExist) || (err == nil && !fi.IsDir()) {
			return nil
		}
		if err != nil {
			return err
		}
		d, err := openRead(r, uploadsDir)
		if err != nil {
			return err
		}
		names, err := d.Readdirnames(-1)
		_ = d.Close()
		if err != nil {
			return err
		}
		for _, n := range names {
			rel := uploadsDir + "/" + n
			if fi, err := r.Lstat(rel); err == nil && now.Sub(fi.ModTime()) > uploadAge {
				if err := r.RemoveAll(rel); err != nil {
					return err
				}
				out.UploadsDeleted++
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
