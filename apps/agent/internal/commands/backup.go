package commands

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
)

// Backups (PLAN P3-D8 to P3-D12). restic runs in a one-shot container from
// the backup image, as the account's Linux user, with no network, no
// capabilities and a read-only root. Only the account's home (/data) and
// its own repository (/repo) are mounted: a backup or restore can reach
// nothing else, and the repository password only ever exists in that
// container's restic process. Every restic call is an argv with fixed
// flags; user-derived values (snapshot IDs, paths) are checked first and
// come after "--" or as flag values.

// BackupConfig configures backups.
type BackupConfig struct {
	// Image is the restic image (pinned by digest in production); empty
	// turns backups off.
	Image string
	// Root holds one repository folder per account, owned by the account's
	// user. Absolute.
	Root string
	// AllowHTTP lets an S3 destination use plain HTTP (development only).
	AllowHTTP bool
}

var (
	errBackupsOff      = status.Error(codes.FailedPrecondition, "backups_unavailable")
	errBackupBusy      = status.Error(codes.Aborted, "backup_busy")
	errBackupFailed    = status.Error(codes.Internal, "backup_failed")
	errInvalidBackup   = status.Error(codes.InvalidArgument, "invalid_backup_request")
	errRestoreExists   = status.Error(codes.FailedPrecondition, "restore_target_exists")
	errSnapshotMissing = status.Error(codes.NotFound, "snapshot_missing")
	errBadDestination  = status.Error(codes.InvalidArgument, "invalid_backup_destination")
	// errDestination: the bucket could not be reached or refused the keys.
	errDestination = status.Error(codes.Unavailable, "backup_destination_failed")
)

const (
	backupTimeout     = 6 * time.Hour
	backupMemoryBytes = 1 << 30
	backupNanoCPUs    = 1_000_000_000
	backupPids        = 256
	// maxBackupList bounds one folder listing.
	maxBackupList = 5000
	ctrData       = "/data"
	ctrRepo       = "/repo"
	// resticHost is the host name recorded in every snapshot, so retention
	// groups all of an account's snapshots together.
	resticHost = "orbiopanel"
)

var (
	snapshotRe = regexp.MustCompile(`^[0-9a-f]{8,64}$`)
	// The repository password: made by the API, printable ASCII.
	backupPasswordRe = regexp.MustCompile(`^[\x21-\x7e]{16,128}$`)
	s3EndpointRe     = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]{0,251}[a-z0-9])?(:[0-9]{1,5})?$`)
	s3BucketRe       = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)
	s3PrefixRe       = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}(/[A-Za-z0-9._-]{1,64}){0,7}$`)
	s3RegionRe       = regexp.MustCompile(`^[a-z0-9-]{0,32}$`)
	s3KeyRe          = regexp.MustCompile(`^[\x21-\x7e]{1,256}$`)
)

// maxManifest bounds the panel-settings manifest written before a backup.
const maxManifest = 4 << 20

func isS3(d *agentv1.BackupS3) bool { return d != nil && d.GetEndpoint() != "" }

// s3Repository checks an S3 destination and returns restic's repository
// for the account in it.
func (s *Service) s3Repository(d *agentv1.BackupS3, acct string) (string, error) {
	prefix := d.GetPrefix()
	if !s3EndpointRe.MatchString(d.GetEndpoint()) || !s3BucketRe.MatchString(d.GetBucket()) ||
		(prefix != "" && (!s3PrefixRe.MatchString(prefix) || slices.Contains(strings.Split(prefix, "/"), "..") || slices.Contains(strings.Split(prefix, "/"), "."))) ||
		!s3RegionRe.MatchString(d.GetRegion()) || !s3KeyRe.MatchString(d.GetAccessKeyId()) || !s3KeyRe.MatchString(d.GetSecretAccessKey()) ||
		(d.GetInsecureHttp() && !s.Backups.AllowHTTP) {
		return "", errBadDestination
	}
	scheme := "https"
	if d.GetInsecureHttp() {
		scheme = "http"
	}
	repo := "s3:" + scheme + "://" + d.GetEndpoint() + "/" + d.GetBucket() + "/"
	if prefix != "" {
		repo += prefix + "/"
	}
	return repo + acct, nil
}

// Folders of the home a backup leaves out: caches and the agent's own
// scratch space and trash.
var backupExcludes = []string{".cache", ".npm", tmpTop, trashTop, QuarantineDir}

// backupLocks: one backup, restore or prune per account at a time.
var backupLocks sync.Map

func backupContainer(acct string) string { return "orbio-backup-" + acct }

// chownRepo is os.Lchown; tests replace it (they do not run as root).
var chownRepo = os.Lchown

// repoDir makes the account's repository folder: Root is root's, 0700;
// the folder is the account's, 0700, and must not be a link.
func (s *Service) repoDir(acct string, e PasswdEntry) (string, error) {
	// Docker mounts by path, as root: nothing else needs to enter Root.
	if err := os.MkdirAll(s.Backups.Root, 0o700); err != nil {
		return "", err
	}
	dir := path.Join(s.Backups.Root, acct)
	fi, err := os.Lstat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if err := os.Mkdir(dir, 0o700); err != nil {
			return "", err
		}
	case err != nil:
		return "", err
	case !fi.IsDir():
		return "", errBackupFailed
	}
	if err := chownRepo(dir, int(e.UID), int(e.GID)); err != nil {
		return "", err
	}
	return dir, os.Chmod(dir, 0o700) // #nosec G302 -- a directory: 0700 is owner-only
}

// backupSession is a running backup container for one account.
type backupSession struct {
	s     *Service
	name  string
	user  string
	env   []string
	fresh bool // the repository has no config yet
	mail  bool // the account's mail is mounted at ctrMail
}

// openBackup checks the request, takes the account's lock and starts the
// container. The caller must call close.
func (s *Service) openBackup(ctx context.Context, ref *agentv1.AccountRef, password string, dest *agentv1.BackupS3) (*backupSession, func(), error) {
	return s.openBackupWith(ctx, ref, password, dest, mailNone)
}

// openBackupWith is openBackup with the account's mail in the container too.
func (s *Service) openBackupWith(ctx context.Context, ref *agentv1.AccountRef, password string, dest *agentv1.BackupS3, mail mailAccess) (*backupSession, func(), error) {
	acct, uid, err := s.checkRef(ref)
	if err != nil {
		return nil, nil, err
	}
	if s.docker == nil || s.Backups.Image == "" || s.Backups.Root == "" {
		return nil, nil, errBackupsOff
	}
	if !backupPasswordRe.MatchString(password) {
		return nil, nil, errInvalidBackup
	}
	repoEnv := []string{"RESTIC_REPOSITORY=" + ctrRepo}
	if isS3(dest) {
		r, err := s.s3Repository(dest, acct)
		if err != nil {
			return nil, nil, err
		}
		repoEnv = []string{"RESTIC_REPOSITORY=" + r, "AWS_ACCESS_KEY_ID=" + dest.GetAccessKeyId(), "AWS_SECRET_ACCESS_KEY=" + dest.GetSecretAccessKey()}
		if dest.GetRegion() != "" {
			repoEnv = append(repoEnv, "AWS_DEFAULT_REGION="+dest.GetRegion())
		}
	}
	e, err := s.appUser(acct, uid)
	if err != nil {
		return nil, nil, err
	}
	if _, busy := backupLocks.LoadOrStore(acct, true); busy {
		return nil, nil, errBackupBusy
	}
	unlock := func() { backupLocks.Delete(acct) }
	repo, err := s.repoDir(acct, e)
	if err != nil {
		unlock()
		slog.Warn("backup.repo_dir", "account", acct, "err", err)
		return nil, nil, errBackupFailed
	}
	_, cfgErr := os.Lstat(path.Join(repo, "config"))
	network, binds := "none", []bindMount{{Source: s.home(acct), Target: ctrData}, {Source: repo, Target: ctrRepo}}
	if isS3(dest) {
		// The bucket is reached over the network; the local repository is
		// not mounted.
		network, binds = "bridge", binds[:1]
	}
	mb, err := s.mailBind(acct, uid, mail)
	if err != nil {
		unlock()
		slog.Warn("backup.mail_dir", "account", acct, "err", err)
		return nil, nil, errBackupFailed
	}
	if mb != nil {
		binds = append(binds, *mb)
	}
	imageID, err := s.docker.imageID(ctx, s.Backups.Image)
	if err != nil {
		unlock()
		return nil, nil, dockerFailure(err, "inspect backup image")
	}
	name := backupContainer(acct)
	spec := ctrSpec{
		Name: name, ImageRef: s.Backups.Image, ImageID: imageID, User: userSpec(e),
		Network: network, MemoryBytes: backupMemoryBytes, NanoCPUs: backupNanoCPUs, Pids: backupPids,
		Binds:       binds,
		Tmpfs:       map[string]string{"/tmp": "rw,nosuid,nodev,size=512m,mode=1777"},
		ReadOnly:    true,
		CapDrop:     []string{"ALL"},
		SecurityOpt: []string{"no-new-privileges"},
		Entrypoint:  []string{"/bin/sleep"},
		Cmd:         []string{strconv.Itoa(int(backupTimeout/time.Second) + 60)},
		NoRestart:   true,
		Labels:      map[string]string{labelAccount: acct, labelKind: "backup"},
	}
	if _, err := s.docker.remove(ctx, name); err != nil {
		unlock()
		return nil, nil, dockerFailure(err, "remove old backup container")
	}
	if err := s.docker.create(ctx, spec); err != nil {
		unlock()
		return nil, nil, dockerFailure(err, "create backup container")
	}
	cleanup := context.WithoutCancel(ctx)
	closeFn := func() {
		rctx, cancel := context.WithTimeout(cleanup, time.Minute)
		defer cancel()
		_, _ = s.docker.remove(rctx, name)
		unlock()
	}
	if err := s.docker.start(ctx, name); err != nil {
		closeFn()
		return nil, nil, dockerFailure(err, "start backup container")
	}
	b := &backupSession{
		s: s, name: name, user: userSpec(e), mail: mb != nil, fresh: errors.Is(cfgErr, fs.ErrNotExist),
		env: append(repoEnv, "RESTIC_PASSWORD="+password, "RESTIC_CACHE_DIR=/tmp/restic-cache", "HOME=/tmp", "TMPDIR=/tmp"),
	}
	if isS3(dest) {
		// restic exits 10 when there is no repository at the location.
		_, code, err := b.restic(ctx, 4096, "cat", "config")
		switch {
		case err != nil:
			closeFn()
			return nil, nil, dockerFailure(err, "check backup repository")
		case code == 10:
			b.fresh = true
		case code != 0:
			closeFn()
			return nil, nil, errDestination
		default:
			b.fresh = false
		}
	}
	return b, closeFn, nil
}

// tailBuffer keeps the last max bytes written to it.
type tailBuffer struct {
	buf []byte
	max int
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.buf = append(t.buf, p...)
	if over := len(t.buf) - t.max; over > 0 {
		t.buf = t.buf[over:]
	}
	return len(p), nil
}

// restic runs restic with args; it returns stdout (the last maxOut bytes)
// and the exit code.
func (b *backupSession) restic(ctx context.Context, maxOut int, args ...string) ([]byte, int, error) {
	out := &tailBuffer{max: maxOut}
	errw := &tailBuffer{max: 4096}
	code, err := b.s.docker.execStream(ctx, b.name, execSpec{
		User: b.user, Cmd: append([]string{"/usr/bin/restic", "--json"}, args...), Env: b.env, WorkDir: "/tmp",
	}, out, errw)
	if err != nil {
		return nil, 0, err
	}
	if code != 0 {
		slog.Warn("backup.restic", "cmd", args[0], "exit", code, "stderr", sanitizePrintable(string(errw.buf), 500))
	}
	return out.buf, code, nil
}

func (b *backupSession) init(ctx context.Context) error {
	if !b.fresh {
		return nil
	}
	if _, code, err := b.restic(ctx, 4096, "init"); err != nil || code != 0 {
		return errBackupFailed
	}
	b.fresh = false
	return nil
}

// lastJSON finds the last line of out that parses into v with the given
// message_type (empty: any).
func lastJSON(out []byte, msgType string, v any) bool {
	lines := bytes.Split(out, []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		l := bytes.TrimSpace(lines[i])
		if len(l) == 0 || l[0] != '{' {
			continue
		}
		var probe struct {
			Type string `json:"message_type"`
		}
		if json.Unmarshal(l, &probe) != nil || (msgType != "" && probe.Type != msgType) {
			continue
		}
		return json.Unmarshal(l, v) == nil
	}
	return false
}

// BackupStaging is the folder in the home where the API's backup job puts
// database dumps for the snapshot; BackupAccount removes it afterwards.
const BackupStaging = ".orbio-backup"

func (s *Service) removeStaging(ctx context.Context, ref *agentv1.AccountRef) error {
	return s.inHome(ctx, ref, func(r *os.Root) error {
		if _, err := r.Lstat(BackupStaging); errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return r.RemoveAll(BackupStaging)
	})
}

// BackupAccount snapshots the account's home and mail.
func (s *Service) BackupAccount(ctx context.Context, req *agentv1.BackupAccountRequest) (*agentv1.BackupAccountResponse, error) {
	if req.GetCleanupOnly() {
		if _, _, err := s.checkRef(req.GetAccount()); err != nil {
			return nil, err
		}
		return &agentv1.BackupAccountResponse{}, s.removeStaging(ctx, req.GetAccount())
	}
	if m := req.GetManifest(); len(m) > maxManifest || (len(m) > 0 && !json.Valid(m)) {
		return nil, errInvalidBackup
	}
	ctx, cancel := context.WithTimeout(ctx, backupTimeout)
	defer cancel()
	// The dumps are in the snapshot; they need not stay in the home.
	defer func() { _ = s.removeStaging(context.WithoutCancel(ctx), req.GetAccount()) }()
	if m := req.GetManifest(); len(m) > 0 {
		if err := s.writeManifest(ctx, req.GetAccount(), m); err != nil {
			return nil, err
		}
	}
	b, done, err := s.openBackupWith(ctx, req.GetAccount(), req.GetPassword(), req.GetS3(), mailRead)
	if err != nil {
		return nil, err
	}
	defer done()
	if err := b.init(ctx); err != nil {
		return nil, err
	}
	args := []string{"backup", "--host", resticHost, "--tag", "orbiopanel", "--exclude-caches", "--one-file-system"}
	for _, x := range backupExcludes {
		args = append(args, "--exclude", ctrData+"/"+x)
	}
	if b.mail {
		// Dovecot rebuilds its indexes; the messages are what counts.
		args = append(args, "--exclude", ctrMail+"/**/dovecot.index*", "--", ctrData, ctrMail)
	} else {
		args = append(args, "--", ctrData)
	}
	out, code, err := b.restic(ctx, 64<<10, args...)
	if err != nil {
		return nil, dockerFailure(err, "run backup")
	}
	var sum struct {
		SnapshotID string `json:"snapshot_id"`
		Files      uint64 `json:"total_files_processed"`
		Bytes      uint64 `json:"total_bytes_processed"`
		Added      uint64 `json:"data_added_packed"`
	}
	// Exit 3: some files could not be read, but the snapshot was made.
	if (code != 0 && code != 3) || !lastJSON(out, "summary", &sum) || !snapshotRe.MatchString(sum.SnapshotID) {
		return nil, errBackupFailed
	}
	return &agentv1.BackupAccountResponse{SnapshotId: sum.SnapshotID, Files: sum.Files, TotalBytes: sum.Bytes, AddedBytes: sum.Added}, nil
}

// writeManifest puts the panel settings in the staging folder, as the
// account (a file the customer left there is replaced, never written through).
func (s *Service) writeManifest(ctx context.Context, ref *agentv1.AccountRef, m []byte) error {
	return s.inHome(ctx, ref, func(r *os.Root) error {
		if err := mkdirAll(r, BackupStaging); err != nil {
			return err
		}
		name := BackupStaging + "/manifest.json"
		if err := r.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		f, err := r.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return err
		}
		if _, err := f.Write(m); err != nil {
			_ = f.Close()
			return err
		}
		return f.Close()
	})
}

// snapshotPath checks a snapshot ID and a path in the home and returns the
// path inside the container.
func snapshotPath(id, rel string) (string, string, error) {
	if !snapshotRe.MatchString(id) {
		return "", "", errInvalidBackup
	}
	c, err := relPath(rel)
	if err != nil {
		return "", "", errInvalidBackup
	}
	if c == "." {
		return c, ctrData, nil
	}
	return c, ctrData + "/" + c, nil
}

// ListBackupFiles lists one folder of a snapshot.
func (s *Service) ListBackupFiles(ctx context.Context, req *agentv1.ListBackupFilesRequest) (*agentv1.ListBackupFilesResponse, error) {
	_, dir, err := snapshotPath(req.GetSnapshotId(), req.GetPath())
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	b, done, err := s.openBackup(ctx, req.GetAccount(), req.GetPassword(), req.GetS3())
	if err != nil {
		return nil, err
	}
	defer done()
	out, code, err := b.restic(ctx, 16<<20, "ls", "--", req.GetSnapshotId(), dir)
	if err != nil {
		return nil, dockerFailure(err, "list backup")
	}
	if code != 0 {
		return nil, errSnapshotMissing
	}
	resp := &agentv1.ListBackupFilesResponse{}
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		var n struct {
			Type  string    `json:"struct_type"`
			Name  string    `json:"name"`
			Kind  string    `json:"type"`
			Path  string    `json:"path"`
			Size  uint64    `json:"size"`
			Mode  uint32    `json:"mode"`
			MTime time.Time `json:"mtime"`
		}
		if json.Unmarshal(sc.Bytes(), &n) != nil || n.Type != "node" || path.Dir(n.Path) != dir || !plainName(n.Name) {
			continue
		}
		if len(resp.Entries) >= maxBackupList {
			resp.Truncated = true
			break
		}
		kind := agentv1.FileKind_FILE_KIND_FILE
		switch n.Kind {
		case "dir":
			kind = agentv1.FileKind_FILE_KIND_DIR
		case "symlink":
			kind = agentv1.FileKind_FILE_KIND_SYMLINK
		case "file":
		default:
			kind = agentv1.FileKind_FILE_KIND_OTHER
		}
		resp.Entries = append(resp.Entries, &agentv1.FileEntry{
			Name: n.Name, Kind: kind, Size: n.Size, Mode: n.Mode & 0o7777, MtimeUnixNano: n.MTime.UnixNano(),
		})
	}
	slices.SortFunc(resp.Entries, func(a, b *agentv1.FileEntry) int { return strings.Compare(a.Name, b.Name) })
	return resp, nil
}

// RestoreBackup restores a path of a snapshot.
func (s *Service) RestoreBackup(ctx context.Context, req *agentv1.RestoreBackupRequest) (*agentv1.RestoreBackupResponse, error) {
	rel, _, err := snapshotPath(req.GetSnapshotId(), req.GetPath())
	if err != nil {
		return nil, err
	}
	id := req.GetSnapshotId()
	target, restoredTo := ctrData, "."
	if req.GetOverwrite() && req.GetIntoStaging() {
		return nil, errInvalidBackup
	}
	if !req.GetOverwrite() {
		restoredTo = "restored-" + id[:8]
		if req.GetIntoStaging() {
			restoredTo = BackupStaging + "/restore"
		}
		target = ctrData + "/" + restoredTo
		// A fresh folder each time: never write through something that is
		// already there (it could be a link the customer made).
		err := s.inHome(ctx, req.GetAccount(), func(r *os.Root) error {
			if _, err := r.Lstat(restoredTo); err == nil {
				return errRestoreExists
			} else if !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, backupTimeout)
	defer cancel()
	b, done, err := s.openBackup(ctx, req.GetAccount(), req.GetPassword(), req.GetS3())
	if err != nil {
		return nil, err
	}
	defer done()
	args := []string{"restore", "--target", target}
	if req.GetOverwrite() {
		args = append(args, "--overwrite", "always")
	}
	if rel != "." {
		args = append(args, "--include", "/"+rel)
	}
	args = append(args, "--", id+":"+ctrData)
	out, code, err := b.restic(ctx, 64<<10, args...)
	if err != nil {
		return nil, dockerFailure(err, "run restore")
	}
	var sum struct {
		Files uint64 `json:"files_restored"`
	}
	if code != 0 {
		return nil, errBackupFailed
	}
	lastJSON(out, "summary", &sum)
	return &agentv1.RestoreBackupResponse{RestoredTo: restoredTo, Files: sum.Files}, nil
}

// plainName reports whether a file name from a snapshot can be shown and
// sent back as a path: UTF-8, no control characters, not "." or "..".
func plainName(n string) bool {
	if n == "" || n == "." || n == ".." || len(n) > 255 || !utf8.ValidString(n) || strings.Contains(n, "/") {
		return false
	}
	for _, r := range n {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// ForgetBackups applies the retention policy and prunes.
func (s *Service) ForgetBackups(ctx context.Context, req *agentv1.ForgetBackupsRequest) (*agentv1.ForgetBackupsResponse, error) {
	keep := []uint32{req.GetKeepDaily(), req.GetKeepWeekly(), req.GetKeepMonthly()}
	if keep[0] == 0 || slices.ContainsFunc(keep, func(n uint32) bool { return n > 1000 }) {
		return nil, errInvalidBackup
	}
	ctx, cancel := context.WithTimeout(ctx, backupTimeout)
	defer cancel()
	b, done, err := s.openBackup(ctx, req.GetAccount(), req.GetPassword(), req.GetS3())
	if err != nil {
		return nil, err
	}
	defer done()
	if b.fresh {
		return &agentv1.ForgetBackupsResponse{}, nil
	}
	out, code, err := b.restic(ctx, 16<<20, "forget", "--prune", "--group-by", "host",
		"--keep-daily", strconv.FormatUint(uint64(keep[0]), 10),
		"--keep-weekly", strconv.FormatUint(uint64(keep[1]), 10),
		"--keep-monthly", strconv.FormatUint(uint64(keep[2]), 10))
	if err != nil {
		return nil, dockerFailure(err, "run forget")
	}
	if code != 0 {
		return nil, errBackupFailed
	}
	// The JSON (one line, before prune's own output) is a list of groups.
	var groups []struct {
		Keep []struct {
			ID string `json:"id"`
		} `json:"keep"`
	}
	resp := &agentv1.ForgetBackupsResponse{}
	for _, l := range bytes.Split(out, []byte("\n")) {
		l = bytes.TrimSpace(l)
		if len(l) == 0 || l[0] != '[' || json.Unmarshal(l, &groups) != nil {
			continue
		}
		for _, g := range groups {
			for _, k := range g.Keep {
				if snapshotRe.MatchString(k.ID) {
					resp.KeptSnapshotIds = append(resp.KeptSnapshotIds, k.ID)
				}
			}
		}
		return resp, nil
	}
	return nil, errBackupFailed
}

// RemoveBackups deletes the account's repository: the local folder, and
// with an S3 destination every snapshot there (restic cannot delete a
// repository; forgetting and pruning everything leaves only its small,
// encrypted config and keys).
func (s *Service) RemoveBackups(ctx context.Context, req *agentv1.RemoveBackupsRequest) (*agentv1.RemoveBackupsResponse, error) {
	acct, _, err := s.checkRef(req.GetAccount())
	if err != nil {
		return nil, err
	}
	if s.Backups.Root == "" {
		return &agentv1.RemoveBackupsResponse{}, nil
	}
	if isS3(req.GetS3()) {
		if err := s.forgetAll(ctx, req); err != nil {
			return nil, err
		}
	}
	if _, busy := backupLocks.LoadOrStore(acct, true); busy {
		return nil, errBackupBusy
	}
	defer backupLocks.Delete(acct)
	dir := path.Join(s.Backups.Root, acct)
	if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
		return &agentv1.RemoveBackupsResponse{}, nil
	}
	if err := os.RemoveAll(dir); err != nil {
		slog.Warn("backup.remove", "account", acct, "err", err)
		return nil, errBackupFailed
	}
	return &agentv1.RemoveBackupsResponse{Removed: true}, nil
}

func (s *Service) forgetAll(ctx context.Context, req *agentv1.RemoveBackupsRequest) error {
	ctx, cancel := context.WithTimeout(ctx, backupTimeout)
	defer cancel()
	b, done, err := s.openBackup(ctx, req.GetAccount(), req.GetPassword(), req.GetS3())
	if err != nil {
		return err
	}
	defer done()
	if b.fresh {
		return nil
	}
	out, code, err := b.restic(ctx, 16<<20, "snapshots")
	if err != nil {
		return dockerFailure(err, "list snapshots")
	}
	if code != 0 {
		return errBackupFailed
	}
	var snaps []struct {
		ID string `json:"id"`
	}
	ids := []string{}
	for _, l := range bytes.Split(out, []byte("\n")) {
		if l = bytes.TrimSpace(l); len(l) > 0 && l[0] == '[' && json.Unmarshal(l, &snaps) == nil {
			for _, sn := range snaps {
				if snapshotRe.MatchString(sn.ID) {
					ids = append(ids, sn.ID)
				}
			}
			break
		}
	}
	if len(ids) == 0 {
		return nil
	}
	if _, code, err := b.restic(ctx, 64<<10, append([]string{"forget", "--prune", "--"}, ids...)...); err != nil || code != 0 {
		return errBackupFailed
	}
	return nil
}
