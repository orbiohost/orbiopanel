package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/agentclient"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/audit"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/authz"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/jobs"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/ratelimit"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/reqctx"
)

// File manager limits. The agent enforces its own copies of these.
const (
	maxEditBytes     = 5 << 20 // files opened in the editor
	maxEditBodyBytes = 8 << 20 // the JSON body that carries one (escaping)
	uploadChunkBytes = 4 << 20 // one upload request
	maxUploadSize    = 1 << 40 // sanity bound; the agent's --max-upload-mb is the real one
	uploadTTL        = 24 * time.Hour
	maxFilePath      = 4096
	maxPathsPerCall  = 100
	downloadDeadline = time.Hour
	chunkDeadline    = 2 * time.Minute
)

// fileError maps the agent's file error codes to HTTP statuses.
var fileErrorStatus = map[string]int{
	"invalid_path": http.StatusUnprocessableEntity, "invalid_mode": http.StatusUnprocessableEntity,
	"invalid_upload": http.StatusUnprocessableEntity, "too_many_entries": http.StatusUnprocessableEntity,
	"archive_mixed_folders": http.StatusUnprocessableEntity, "reserved_path": http.StatusUnprocessableEntity,
	"not_a_directory": http.StatusUnprocessableEntity, "not_a_file": http.StatusUnprocessableEntity,
	"path_is_symlink": http.StatusUnprocessableEntity, "archive_invalid": http.StatusUnprocessableEntity,
	"archive_unsafe": http.StatusUnprocessableEntity,
	"path_not_found": http.StatusNotFound, "trash_not_found": http.StatusNotFound, "upload_not_found": http.StatusNotFound,
	"path_exists": http.StatusConflict, "file_changed": http.StatusConflict, "upload_offset_mismatch": http.StatusConflict,
	"upload_incomplete": http.StatusConflict, "permission_denied": http.StatusConflict,
	"managed_folder_blocked": http.StatusConflict, "account_missing": http.StatusConflict,
	"file_too_large": http.StatusRequestEntityTooLarge, "upload_too_large": http.StatusRequestEntityTooLarge,
	"archive_too_large": http.StatusRequestEntityTooLarge,
	"disk_full":         http.StatusInsufficientStorage,
}

// fileFailure turns an agent error into a status and a stable code.
func (s *Server) fileFailure(err error) (int, string) {
	code := agentclient.ErrorCode(err)
	if st, ok := fileErrorStatus[code]; ok {
		return st, code
	}
	if code != "agent_unavailable" {
		s.Log.Warn("agent.files", "err", err)
		code = "agent_error"
	}
	return http.StatusBadGateway, code
}

func (s *Server) fileErr(err error) error {
	return apiErr(s.fileFailure(err))
}

type fileEntryBody struct {
	Name       string    `json:"name"`
	Kind       string    `json:"kind" enum:"file,dir,symlink,other"`
	Size       int64     `json:"size" doc:"Bytes; 0 for folders"`
	Mode       int32     `json:"mode" doc:"Permission bits, e.g. 420 (0644)"`
	ModifiedAt time.Time `json:"modified_at"`
	// Version identifies this content of the file for a later save
	// (nanoseconds do not fit a JSON number exactly, so it is a string).
	Version    string `json:"version"`
	LinkTarget string `json:"link_target,omitempty" doc:"Where a symbolic link points"`
}

func kindName(k agentv1.FileKind) string {
	switch k {
	case agentv1.FileKind_FILE_KIND_FILE:
		return "file"
	case agentv1.FileKind_FILE_KIND_DIR:
		return "dir"
	case agentv1.FileKind_FILE_KIND_SYMLINK:
		return "symlink"
	}
	return "other"
}

func toFileEntry(e *agentv1.FileEntry) fileEntryBody {
	return fileEntryBody{
		Name: e.GetName(), Kind: kindName(e.GetKind()),
		Size: int64(e.GetSize()), Mode: int32(e.GetMode()), //nolint:gosec // sizes < 2^63, modes <= 07777
		ModifiedAt: time.Unix(0, e.GetMtimeUnixNano()).UTC(), Version: strconv.FormatInt(e.GetMtimeUnixNano(), 10),
		LinkTarget: e.GetLinkTarget(),
	}
}

// filePath checks the shape of a path from the client; the agent does the
// real checks. "" (or "/") is the home itself.
func filePath(p string) (string, error) {
	p = strings.TrimPrefix(p, "/")
	if len(p) > maxFilePath || strings.ContainsRune(p, 0) || !utf8.ValidString(p) {
		return "", apiErr(http.StatusUnprocessableEntity, "invalid_path")
	}
	return p, nil
}

// fileAccount loads the account for a file call: FilesRead or FilesWrite,
// no access while it is being deleted, read-only while suspended, and the
// per-user rate limit.
func (s *Server) fileAccount(ctx context.Context, id uuid.UUID, write bool, rule ratelimit.Rule) (sqlc.HostingAccount, *reqctx.Principal, error) {
	p, err := s.active(ctx)
	if err != nil {
		return sqlc.HostingAccount{}, nil, err
	}
	action := authz.FilesRead
	if write {
		action = authz.FilesWrite
	}
	a, _, err := s.loadAccountFor(ctx, id, action)
	if err != nil {
		return a, nil, err
	}
	if a.Status == jobs.AccountDeleting || a.DesiredStatus == jobs.DesireDeleted {
		return a, nil, apiErr(http.StatusConflict, "account_deleting")
	}
	if write && (a.Status == jobs.AccountSuspended || a.DesiredStatus == jobs.DesireSuspended) {
		return a, nil, apiErr(http.StatusConflict, "account_suspended")
	}
	if err := s.limit(ctx, rule, p.UserID.String()); err != nil {
		return a, nil, err
	}
	return a, p, nil
}

func agentAccount(a sqlc.HostingAccount) agentclient.Account {
	return agentclient.Account{Name: a.Name, UID: uint32(a.LinuxUid)} //nolint:gosec // CHECK constraint keeps it in 20000..59999
}

func (s *Server) auditFiles(ctx context.Context, a sqlc.HostingAccount, action string, err error, meta map[string]any) {
	result := audit.Success
	if err != nil {
		result = audit.Error
		_, meta["error"] = s.fileFailure(err)
	}
	meta["account"] = a.Name
	_ = s.Audit.Write(ctx, audit.Entry{Action: action, TargetType: "hosting_account", TargetID: a.ID.String(), Result: result, Metadata: meta})
}

// auditRead records reads of an account's files by anyone but its owner
// (an admin or reseller looking at a customer's files).
func (s *Server) auditRead(ctx context.Context, p *reqctx.Principal, a sqlc.HostingAccount, action, rel string) {
	if p.UserID != a.OwnerID {
		s.auditFiles(ctx, a, action, nil, map[string]any{"path": rel})
	}
}

// uploadSession is kept in Redis between the calls of one upload.
type uploadSession struct {
	AccountID uuid.UUID `json:"account_id"`
	UserID    uuid.UUID `json:"user_id"`
	Path      string    `json:"path"`
	Size      uint64    `json:"size"`
	Overwrite bool      `json:"overwrite"`
}

func uploadKey(id uuid.UUID) string { return "files:upload:" + id.String() }

func (s *Server) loadUpload(ctx context.Context, id uuid.UUID, a sqlc.HostingAccount, p *reqctx.Principal) (uploadSession, error) {
	var u uploadSession
	b, err := s.Redis.Get(ctx, uploadKey(id)).Bytes()
	if errors.Is(err, redis.Nil) {
		return u, apiErr(http.StatusNotFound, "upload_not_found")
	} else if err != nil {
		return u, apiErr(http.StatusServiceUnavailable, "unavailable")
	}
	if json.Unmarshal(b, &u) != nil || u.AccountID != a.ID || u.UserID != p.UserID {
		return u, apiErr(http.StatusNotFound, "upload_not_found")
	}
	return u, nil
}

type fileIn struct {
	AccountID uuid.UUID `path:"id"`
	Path      string    `query:"path" maxLength:"4096" doc:"Path relative to the account home; empty for the home"`
}

type fileEntryOut struct {
	Body struct {
		Entry fileEntryBody `json:"entry"`
	}
}

func entryOut(e *agentv1.FileEntry) *fileEntryOut {
	o := &fileEntryOut{}
	o.Body.Entry = toFileEntry(e)
	return o
}

type trashEntryBody struct {
	ID           string    `json:"id"`
	OriginalPath string    `json:"original_path"`
	DeletedAt    time.Time `json:"deleted_at"`
	Kind         string    `json:"kind" enum:"file,dir,symlink,other"`
	Size         int64     `json:"size"`
}

//nolint:gocognit,gocyclo,maintidx // one registration block per endpoint
func (s *Server) registerFiles() {
	tags := []string{"files"}
	base := "/api/v1/accounts/{id}/files"
	noContent := func(id, method, p, summary string) huma.Operation {
		o := op(id, method, p, summary, tags, false)
		o.DefaultStatus = http.StatusNoContent
		return o
	}

	type listOut struct {
		Body struct {
			Path      string          `json:"path"`
			Entries   []fileEntryBody `json:"entries"`
			Truncated bool            `json:"truncated" doc:"The folder holds more than 10,000 entries; only the first are listed"`
			Hidden    int32           `json:"hidden" doc:"Entries not shown because their names are not valid UTF-8"`
		}
	}
	huma.Register(s.api, op("listFiles", http.MethodGet, base, "List a folder of the account's home", tags, false),
		func(ctx context.Context, in *fileIn) (*listOut, error) {
			a, p, err := s.fileAccount(ctx, in.AccountID, false, ratelimit.FilesPerUser)
			if err != nil {
				return nil, err
			}
			rel, err := filePath(in.Path)
			if err != nil {
				return nil, err
			}
			res, err := s.Agent.ListDir(ctx, agentAccount(a), rel)
			if err != nil {
				return nil, s.fileErr(err)
			}
			s.auditRead(ctx, p, a, "files.list", rel)
			o := &listOut{}
			o.Body.Path, o.Body.Truncated, o.Body.Hidden = rel, res.GetTruncated(), int32(res.GetHidden()) //nolint:gosec // <= 10,000
			o.Body.Entries = make([]fileEntryBody, 0, len(res.GetEntries()))
			for _, e := range res.GetEntries() {
				o.Body.Entries = append(o.Body.Entries, toFileEntry(e))
			}
			return o, nil
		})

	type contentOut struct {
		Body struct {
			Path    string        `json:"path"`
			Entry   fileEntryBody `json:"entry"`
			Content string        `json:"content"`
		}
	}
	huma.Register(s.api, op("getFileContent", http.MethodGet, base+"/content", "Read a text file for the editor (at most 5 MiB)", tags, false),
		func(ctx context.Context, in *fileIn) (*contentOut, error) {
			a, p, err := s.fileAccount(ctx, in.AccountID, false, ratelimit.FilesPerUser)
			if err != nil {
				return nil, err
			}
			rel, err := filePath(in.Path)
			if err != nil {
				return nil, err
			}
			fr, err := s.Agent.ReadFile(ctx, agentAccount(a), rel, maxEditBytes)
			if err != nil {
				return nil, s.fileErr(err)
			}
			defer fr.Close()
			b, err := io.ReadAll(io.LimitReader(fr, maxEditBytes+1))
			if err != nil {
				return nil, s.fileErr(err)
			}
			if len(b) > maxEditBytes {
				return nil, apiErr(http.StatusRequestEntityTooLarge, "file_too_large")
			}
			if !utf8.Valid(b) || strings.ContainsRune(string(b), 0) {
				return nil, apiErr(http.StatusUnprocessableEntity, "file_not_text")
			}
			s.auditRead(ctx, p, a, "files.read", rel)
			o := &contentOut{}
			o.Body.Path, o.Body.Entry, o.Body.Content = rel, toFileEntry(fr.Info), string(b)
			return o, nil
		})

	type saveIn struct {
		AccountID uuid.UUID `path:"id"`
		Body      struct {
			Path    string `json:"path" minLength:"1" maxLength:"4096"`
			Content string `json:"content" doc:"The whole file, at most 5 MiB of UTF-8"`
			Create  bool   `json:"create,omitempty" doc:"Create a new file; fails with path_exists if it exists"`
			Version string `json:"version,omitempty" maxLength:"24" doc:"The version the edit started from; a changed file fails with file_changed"`
		}
	}
	saveOp := op("saveFileContent", http.MethodPut, base+"/content", "Save a whole file (create or replace)", tags, false)
	saveOp.MaxBodyBytes = maxEditBodyBytes
	huma.Register(s.api, saveOp, func(ctx context.Context, in *saveIn) (*fileEntryOut, error) {
		a, _, err := s.fileAccount(ctx, in.AccountID, true, ratelimit.FilesPerUser)
		if err != nil {
			return nil, err
		}
		rel, err := filePath(in.Body.Path)
		if err != nil {
			return nil, err
		}
		if len(in.Body.Content) > maxEditBytes {
			return nil, apiErr(http.StatusRequestEntityTooLarge, "file_too_large")
		}
		var version int64
		if in.Body.Version != "" {
			if version, err = strconv.ParseInt(in.Body.Version, 10, 64); err != nil {
				return nil, apiErr(http.StatusUnprocessableEntity, "invalid_version")
			}
		}
		e, err := s.Agent.WriteFile(ctx, agentAccount(a), rel, []byte(in.Body.Content), in.Body.Create, version)
		s.auditFiles(ctx, a, "files.write", err, map[string]any{"path": rel, "bytes": len(in.Body.Content), "create": in.Body.Create})
		if err != nil {
			return nil, s.fileErr(err)
		}
		return entryOut(e), nil
	})

	type pathIn struct {
		AccountID uuid.UUID `path:"id"`
		Body      struct {
			Path string `json:"path" minLength:"1" maxLength:"4096"`
		}
	}
	huma.Register(s.api, noContent("createFolder", http.MethodPost, base+"/folders", "Create a folder"),
		func(ctx context.Context, in *pathIn) (*struct{}, error) {
			a, _, err := s.fileAccount(ctx, in.AccountID, true, ratelimit.FilesPerUser)
			if err != nil {
				return nil, err
			}
			rel, err := filePath(in.Body.Path)
			if err != nil {
				return nil, err
			}
			err = s.Agent.MakeDir(ctx, agentAccount(a), rel)
			s.auditFiles(ctx, a, "files.mkdir", err, map[string]any{"path": rel})
			if err != nil {
				return nil, s.fileErr(err)
			}
			return nil, nil //nolint:nilnil // 204
		})

	type moveIn struct {
		AccountID uuid.UUID `path:"id"`
		Body      struct {
			From string `json:"from" minLength:"1" maxLength:"4096"`
			To   string `json:"to" minLength:"1" maxLength:"4096" doc:"New path; nothing is ever replaced"`
		}
	}
	huma.Register(s.api, noContent("moveFile", http.MethodPost, base+"/move", "Rename or move a file or folder"),
		func(ctx context.Context, in *moveIn) (*struct{}, error) {
			a, _, err := s.fileAccount(ctx, in.AccountID, true, ratelimit.FilesPerUser)
			if err != nil {
				return nil, err
			}
			from, err := filePath(in.Body.From)
			if err != nil {
				return nil, err
			}
			to, err := filePath(in.Body.To)
			if err != nil {
				return nil, err
			}
			err = s.Agent.MovePath(ctx, agentAccount(a), from, to)
			s.auditFiles(ctx, a, "files.move", err, map[string]any{"from": from, "to": to})
			if err != nil {
				return nil, s.fileErr(err)
			}
			return nil, nil //nolint:nilnil // 204
		})

	type chmodIn struct {
		AccountID uuid.UUID `path:"id"`
		Body      struct {
			Path string `json:"path" minLength:"1" maxLength:"4096"`
			Mode int32  `json:"mode" minimum:"0" maximum:"511" doc:"Permission bits, 0 to 0777 (511)"`
		}
	}
	huma.Register(s.api, noContent("chmodFile", http.MethodPost, base+"/permissions", "Change permissions"),
		func(ctx context.Context, in *chmodIn) (*struct{}, error) {
			a, _, err := s.fileAccount(ctx, in.AccountID, true, ratelimit.FilesPerUser)
			if err != nil {
				return nil, err
			}
			rel, err := filePath(in.Body.Path)
			if err != nil {
				return nil, err
			}
			err = s.Agent.ChmodPath(ctx, agentAccount(a), rel, uint32(in.Body.Mode)) //nolint:gosec // 0..511
			s.auditFiles(ctx, a, "files.chmod", err, map[string]any{"path": rel, "mode": strconv.FormatInt(int64(in.Body.Mode), 8)})
			if err != nil {
				return nil, s.fileErr(err)
			}
			return nil, nil //nolint:nilnil // 204
		})

	type pathsIn struct {
		AccountID uuid.UUID `path:"id"`
		Body      struct {
			Paths []string `json:"paths" maxItems:"100"`
		}
	}
	cleanPaths := func(in []string) ([]string, error) {
		if len(in) == 0 || len(in) > maxPathsPerCall {
			return nil, apiErr(http.StatusUnprocessableEntity, "too_many_entries")
		}
		out := make([]string, 0, len(in))
		for _, p := range in {
			rel, err := filePath(p)
			if err != nil {
				return nil, err
			}
			out = append(out, rel)
		}
		return out, nil
	}
	type trashOut struct {
		Body struct {
			IDs []string `json:"ids"`
		}
	}
	huma.Register(s.api, op("trashFiles", http.MethodPost, base+"/trash", "Move files and folders to the trash", tags, false),
		func(ctx context.Context, in *pathsIn) (*trashOut, error) {
			a, _, err := s.fileAccount(ctx, in.AccountID, true, ratelimit.FilesPerUser)
			if err != nil {
				return nil, err
			}
			paths, err := cleanPaths(in.Body.Paths)
			if err != nil {
				return nil, err
			}
			ids, err := s.Agent.TrashPaths(ctx, agentAccount(a), paths)
			s.auditFiles(ctx, a, "files.trash", err, map[string]any{"paths": paths})
			if err != nil {
				return nil, s.fileErr(err)
			}
			o := &trashOut{}
			o.Body.IDs = append([]string{}, ids...)
			return o, nil
		})

	type trashListIn struct {
		AccountID uuid.UUID `path:"id"`
	}
	type trashListOut struct {
		Body struct {
			Items     []trashEntryBody `json:"items"`
			Truncated bool             `json:"truncated"`
		}
	}
	huma.Register(s.api, op("listTrash", http.MethodGet, base+"/trash", "List the trash, newest first (kept 7 days)", tags, false),
		func(ctx context.Context, in *trashListIn) (*trashListOut, error) {
			a, p, err := s.fileAccount(ctx, in.AccountID, false, ratelimit.FilesPerUser)
			if err != nil {
				return nil, err
			}
			res, err := s.Agent.ListTrash(ctx, agentAccount(a))
			if err != nil {
				return nil, s.fileErr(err)
			}
			s.auditRead(ctx, p, a, "files.trash.list", "")
			o := &trashListOut{}
			o.Body.Truncated = res.GetTruncated()
			o.Body.Items = make([]trashEntryBody, 0, len(res.GetEntries()))
			for _, e := range res.GetEntries() {
				o.Body.Items = append(o.Body.Items, trashEntryBody{
					ID: e.GetId(), OriginalPath: e.GetOriginalPath(), DeletedAt: time.Unix(0, e.GetDeletedUnixNano()).UTC(),
					Kind: kindName(e.GetKind()), Size: int64(e.GetSize()), //nolint:gosec // sizes < 2^63
				})
			}
			return o, nil
		})

	type restoreIn struct {
		AccountID uuid.UUID `path:"id"`
		TrashID   string    `path:"trash_id" maxLength:"64"`
		Body      struct {
			To string `json:"to,omitempty" maxLength:"4096" doc:"Restore here instead of the original path"`
		}
	}
	type restoreOut struct {
		Body struct {
			Path string `json:"path"`
		}
	}
	huma.Register(s.api, op("restoreTrash", http.MethodPost, base+"/trash/{trash_id}/restore", "Restore a trash entry", tags, false),
		func(ctx context.Context, in *restoreIn) (*restoreOut, error) {
			a, _, err := s.fileAccount(ctx, in.AccountID, true, ratelimit.FilesPerUser)
			if err != nil {
				return nil, err
			}
			to := ""
			if in.Body.To != "" {
				if to, err = filePath(in.Body.To); err != nil {
					return nil, err
				}
			}
			restored, err := s.Agent.RestoreTrash(ctx, agentAccount(a), in.TrashID, to)
			s.auditFiles(ctx, a, "files.restore", err, map[string]any{"trash_id": in.TrashID, "path": restored})
			if err != nil {
				return nil, s.fileErr(err)
			}
			o := &restoreOut{}
			o.Body.Path = restored
			return o, nil
		})

	type emptyIn struct {
		AccountID uuid.UUID `path:"id"`
		Body      struct {
			IDs []string `json:"ids,omitempty" maxItems:"1000"`
			All bool     `json:"all,omitempty" doc:"Empty the whole trash (ids must be empty)"`
		}
	}
	type emptyOut struct {
		Body struct {
			Deleted int32 `json:"deleted"`
		}
	}
	huma.Register(s.api, op("deleteTrash", http.MethodPost, base+"/trash/delete", "Delete trash entries for good", tags, false),
		func(ctx context.Context, in *emptyIn) (*emptyOut, error) {
			a, _, err := s.fileAccount(ctx, in.AccountID, true, ratelimit.FilesPerUser)
			if err != nil {
				return nil, err
			}
			if (len(in.Body.IDs) == 0) != in.Body.All {
				return nil, apiErr(http.StatusUnprocessableEntity, "too_many_entries")
			}
			n, err := s.Agent.DeleteTrash(ctx, agentAccount(a), in.Body.IDs, in.Body.All)
			s.auditFiles(ctx, a, "files.trash.delete", err, map[string]any{"ids": in.Body.IDs, "all": in.Body.All, "deleted": n})
			if err != nil {
				return nil, s.fileErr(err)
			}
			o := &emptyOut{}
			o.Body.Deleted = int32(n) //nolint:gosec // <= 1000 or the trash size
			return o, nil
		})

	type archiveIn struct {
		AccountID uuid.UUID `path:"id"`
		Body      struct {
			Paths []string `json:"paths" maxItems:"100" doc:"Files and folders of one folder"`
			Dest  string   `json:"dest" minLength:"1" maxLength:"4096" doc:"The new zip file"`
		}
	}
	type archiveOut struct {
		Body struct {
			Entry   fileEntryBody `json:"entry"`
			Files   int32         `json:"files"`
			Skipped int32         `json:"skipped" doc:"Symbolic links and special files left out"`
		}
	}
	huma.Register(s.api, op("archiveFiles", http.MethodPost, base+"/archive", "Zip files and folders", tags, false),
		func(ctx context.Context, in *archiveIn) (*archiveOut, error) {
			a, _, err := s.fileAccount(ctx, in.AccountID, true, ratelimit.ArchivesPerUser)
			if err != nil {
				return nil, err
			}
			paths, err := cleanPaths(in.Body.Paths)
			if err != nil {
				return nil, err
			}
			dest, err := filePath(in.Body.Dest)
			if err != nil {
				return nil, err
			}
			res, err := s.Agent.ArchivePaths(ctx, agentAccount(a), paths, dest)
			s.auditFiles(ctx, a, "files.archive", err, map[string]any{"paths": paths, "dest": dest})
			if err != nil {
				return nil, s.fileErr(err)
			}
			o := &archiveOut{}
			o.Body.Entry = toFileEntry(res.GetInfo())
			o.Body.Files, o.Body.Skipped = int32(res.GetFiles()), int32(res.GetSkipped()) //nolint:gosec // <= 50,000
			return o, nil
		})

	type extractIn struct {
		AccountID uuid.UUID `path:"id"`
		Body      struct {
			Path string `json:"path" minLength:"1" maxLength:"4096" doc:"The zip file"`
			Dest string `json:"dest" minLength:"1" maxLength:"4096" doc:"A new folder to unpack into"`
		}
	}
	type extractOut struct {
		Body struct {
			Files   int32 `json:"files"`
			Skipped int32 `json:"skipped" doc:"Symbolic links and special files left out"`
		}
	}
	huma.Register(s.api, op("extractArchive", http.MethodPost, base+"/extract", "Unzip into a new folder", tags, false),
		func(ctx context.Context, in *extractIn) (*extractOut, error) {
			a, _, err := s.fileAccount(ctx, in.AccountID, true, ratelimit.ArchivesPerUser)
			if err != nil {
				return nil, err
			}
			src, err := filePath(in.Body.Path)
			if err != nil {
				return nil, err
			}
			dest, err := filePath(in.Body.Dest)
			if err != nil {
				return nil, err
			}
			res, err := s.Agent.ExtractArchive(ctx, agentAccount(a), src, dest)
			s.auditFiles(ctx, a, "files.extract", err, map[string]any{"path": src, "dest": dest})
			if err != nil {
				return nil, s.fileErr(err)
			}
			o := &extractOut{}
			o.Body.Files, o.Body.Skipped = int32(res.GetFiles()), int32(res.GetSkipped()) //nolint:gosec // <= 50,000
			return o, nil
		})

	// Uploads: create a session, PUT the chunks (raw handler below), then complete.
	type uploadIn struct {
		AccountID uuid.UUID `path:"id"`
		Body      struct {
			Path      string `json:"path" minLength:"1" maxLength:"4096" doc:"Where the file goes"`
			Size      int64  `json:"size" minimum:"0" doc:"Total bytes"`
			Overwrite bool   `json:"overwrite,omitempty" doc:"Replace an existing file"`
		}
	}
	type uploadOut struct {
		Body struct {
			UploadID  uuid.UUID `json:"upload_id"`
			ChunkSize int32     `json:"chunk_size" doc:"Send chunks of at most this many bytes"`
		}
	}
	huma.Register(s.api, op("createUpload", http.MethodPost, base+"/uploads", "Start an upload", tags, false),
		func(ctx context.Context, in *uploadIn) (*uploadOut, error) {
			a, p, err := s.fileAccount(ctx, in.AccountID, true, ratelimit.FilesPerUser)
			if err != nil {
				return nil, err
			}
			rel, err := filePath(in.Body.Path)
			if err != nil {
				return nil, err
			}
			if in.Body.Size < 0 || in.Body.Size > maxUploadSize {
				return nil, apiErr(http.StatusRequestEntityTooLarge, "upload_too_large")
			}
			id := uuid.New()
			// An empty first chunk stages the file, so problems show now.
			if _, err := s.Agent.UploadChunk(ctx, agentAccount(a), id.String(), 0, nil, uint64(in.Body.Size)); err != nil {
				return nil, s.fileErr(err)
			}
			b, _ := json.Marshal(uploadSession{AccountID: a.ID, UserID: p.UserID, Path: rel, Size: uint64(in.Body.Size), Overwrite: in.Body.Overwrite})
			if err := s.Redis.Set(ctx, uploadKey(id), b, uploadTTL).Err(); err != nil {
				return nil, apiErr(http.StatusServiceUnavailable, "unavailable")
			}
			o := &uploadOut{}
			o.Body.UploadID, o.Body.ChunkSize = id, uploadChunkBytes
			return o, nil
		})

	type uploadRef struct {
		AccountID uuid.UUID `path:"id"`
		UploadID  uuid.UUID `path:"upload_id"`
	}
	type uploadStatusOut struct {
		Body struct {
			Received int64 `json:"received" doc:"Bytes received so far: resume from here"`
			Size     int64 `json:"size"`
		}
	}
	huma.Register(s.api, op("getUpload", http.MethodGet, base+"/uploads/{upload_id}", "How much of an upload has arrived", tags, false),
		func(ctx context.Context, in *uploadRef) (*uploadStatusOut, error) {
			a, p, err := s.fileAccount(ctx, in.AccountID, true, ratelimit.UploadsPerUser)
			if err != nil {
				return nil, err
			}
			u, err := s.loadUpload(ctx, in.UploadID, a, p)
			if err != nil {
				return nil, err
			}
			got, err := s.Agent.UploadChunk(ctx, agentAccount(a), in.UploadID.String(), 0, nil, u.Size)
			if err != nil {
				return nil, s.fileErr(err)
			}
			o := &uploadStatusOut{}
			o.Body.Received, o.Body.Size = int64(got), int64(u.Size) //nolint:gosec // <= maxUploadSize
			return o, nil
		})

	huma.Register(s.api, op("completeUpload", http.MethodPost, base+"/uploads/{upload_id}/complete", "Finish an upload", tags, false),
		func(ctx context.Context, in *uploadRef) (*fileEntryOut, error) {
			a, p, err := s.fileAccount(ctx, in.AccountID, true, ratelimit.FilesPerUser)
			if err != nil {
				return nil, err
			}
			u, err := s.loadUpload(ctx, in.UploadID, a, p)
			if err != nil {
				return nil, err
			}
			e, err := s.Agent.FinishUpload(ctx, agentAccount(a), in.UploadID.String(), u.Path, u.Size, u.Overwrite)
			s.auditFiles(ctx, a, "files.upload", err, map[string]any{"path": u.Path, "bytes": u.Size, "overwrite": u.Overwrite})
			if err != nil {
				return nil, s.fileErr(err)
			}
			_ = s.Redis.Del(ctx, uploadKey(in.UploadID)).Err()
			return entryOut(e), nil
		})

	huma.Register(s.api, noContent("abortUpload", http.MethodDelete, base+"/uploads/{upload_id}", "Cancel an upload"),
		func(ctx context.Context, in *uploadRef) (*struct{}, error) {
			a, p, err := s.fileAccount(ctx, in.AccountID, true, ratelimit.FilesPerUser)
			if err != nil {
				return nil, err
			}
			if _, err := s.loadUpload(ctx, in.UploadID, a, p); err != nil {
				return nil, err
			}
			if err := s.Agent.AbortUpload(ctx, agentAccount(a), in.UploadID.String()); err != nil {
				return nil, s.fileErr(err)
			}
			_ = s.Redis.Del(ctx, uploadKey(in.UploadID)).Err()
			return nil, nil //nolint:nilnil // 204
		})
}

// accountErrorCodes are the codes fileAccount can fail with.
var accountErrorCodes = map[string]string{
	"unauthorized": "unauthorized", "forbidden": "forbidden", "not_found": "not_found",
	"account_deleting": "account_deleting", "account_suspended": "account_suspended",
	"rate_limited": "rate_limited", "unavailable": "unavailable",
}

// rawFileAccount does fileAccount's checks for the non-Huma handlers and
// writes the problem response itself.
func (s *Server) rawFileAccount(w http.ResponseWriter, r *http.Request, write bool, rule ratelimit.Rule) (sqlc.HostingAccount, *reqctx.Principal, bool) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeProblem(w, http.StatusNotFound, "not_found")
		return sqlc.HostingAccount{}, nil, false
	}
	a, p, err := s.fileAccount(r.Context(), id, write, rule)
	if err != nil {
		var se huma.StatusError
		code := "internal_error"
		if errors.As(err, &se) {
			if c, ok := accountErrorCodes[se.Error()]; ok {
				code = c
			}
		}
		if st := statusOf(err); st == http.StatusTooManyRequests {
			w.Header().Set("Retry-After", "60")
		}
		writeProblem(w, statusOf(err), code)
		return a, nil, false
	}
	return a, p, true
}

// filesDownload streams a file as an attachment.
func (s *Server) filesDownload(w http.ResponseWriter, r *http.Request) {
	a, p, ok := s.rawFileAccount(w, r, false, ratelimit.FilesPerUser)
	if !ok {
		return
	}
	rel, err := filePath(r.URL.Query().Get("path"))
	if err != nil || rel == "" {
		writeProblem(w, http.StatusUnprocessableEntity, "invalid_path")
		return
	}
	fr, err := s.Agent.ReadFile(r.Context(), agentAccount(a), rel, 0)
	if err != nil {
		st, code := s.fileFailure(err)
		writeProblem(w, st, code)
		return
	}
	defer fr.Close()
	s.auditRead(r.Context(), p, a, "files.download", rel)
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(downloadDeadline))
	size := int64(fr.Info.GetSize()) //nolint:gosec // sizes < 2^63
	h := w.Header()
	h.Set("Content-Type", "application/octet-stream")
	disposition := mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(rel)})
	if disposition == "" {
		disposition = "attachment"
	}
	h.Set("Content-Disposition", disposition)
	h.Set("Content-Length", strconv.FormatInt(size, 10))
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.WriteHeader(http.StatusOK)
	// The file may grow while it is sent: stop at the announced length.
	if _, err := io.CopyN(w, fr, size); err != nil && !errors.Is(err, io.EOF) {
		s.Log.Warn("files.download", "err", err)
	}
}

// filesUploadChunk appends one chunk: PUT .../uploads/{upload_id}?offset=N
// with the raw bytes as the body.
func (s *Server) filesUploadChunk(w http.ResponseWriter, r *http.Request) {
	a, p, ok := s.rawFileAccount(w, r, true, ratelimit.UploadsPerUser)
	if !ok {
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "upload_id"))
	if err != nil {
		writeProblem(w, http.StatusNotFound, "upload_not_found")
		return
	}
	u, err := s.loadUpload(r.Context(), id, a, p)
	if err != nil {
		writeProblem(w, statusOf(err), "upload_not_found")
		return
	}
	offset, err := strconv.ParseUint(r.URL.Query().Get("offset"), 10, 64)
	if err != nil {
		writeProblem(w, http.StatusUnprocessableEntity, "invalid_offset")
		return
	}
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(chunkDeadline))
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, uploadChunkBytes))
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			writeProblem(w, http.StatusRequestEntityTooLarge, "chunk_too_large")
			return
		}
		writeProblem(w, http.StatusBadRequest, "body_unreadable")
		return
	}
	if len(data) == 0 {
		writeProblem(w, http.StatusUnprocessableEntity, "empty_chunk")
		return
	}
	got, err := s.Agent.UploadChunk(r.Context(), agentAccount(a), id.String(), offset, data, u.Size)
	if err != nil {
		st, code := s.fileFailure(err)
		writeProblem(w, st, code)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]uint64{"received": got})
}
