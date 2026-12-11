package commands

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"regexp"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/orbiopanel/orbiopanel/apps/agent/internal/execsafe"
	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
)

// Mail in backups (PLAN §17, P4-C5). An account's mail belongs to the
// account's own uid, so the backup container, which runs as that uid, can
// read it: one snapshot has the home (/data) and the mail (/mail).

// ctrMail is where the backup container sees the account's mail.
const ctrMail = "/mail"

// maxMailFolders bounds the folders of one mailbox that are restored.
const maxMailFolders = 500

var (
	errMailNotInSnapshot = status.Error(codes.NotFound, "mail_not_in_snapshot")
	// mailSubscribeRe: folders whose name needs no encoding are subscribed,
	// so that mail programs show them at once.
	mailSubscribeRe = regexp.MustCompile(`^(\.[A-Za-z0-9 _-]{1,64})*$`)
)

// mailAccess is how a backup container gets the account's mail.
type mailAccess int

const (
	mailNone mailAccess = iota
	mailRead
	mailWrite
)

// chownMailStore is (*os.Root).Lchown; tests replace it.
var chownMailStore = func(r *os.Root, name string, uid int) error { return r.Lchown(name, uid, uid) }

// mailStore makes the account's mail folder: its own uid's, closed to
// everybody else. The mail server works in it as that uid.
func (s *Service) mailStore(acct string, uid uint32) error {
	r, err := os.OpenRoot(s.Mail.Root)
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	if err := r.Mkdir(acct, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	fi, err := r.Lstat(acct)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return errors.New("the account's mail folder is not a folder")
	}
	if err := chownMailStore(r, acct, int(uid)); err != nil {
		return err
	}
	return r.Chmod(acct, 0o700)
}

// mailBind is the mount of the account's mail, or nil if it has none.
func (s *Service) mailBind(acct string, uid uint32, access mailAccess) (*bindMount, error) {
	if access == mailNone || s.Mail.Run == nil {
		return nil, nil
	}
	dir := path.Join(s.Mail.Root, acct)
	if access == mailWrite {
		if err := s.mailStore(acct, uid); err != nil {
			return nil, err
		}
	} else if fi, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	} else if !fi.IsDir() {
		return nil, errBackupFailed
	}
	return &bindMount{Source: dir, Target: ctrMail, ReadOnly: access == mailRead}, nil
}

// snapshotDirs lists the folders directly in dir of a snapshot.
func (b *backupSession) snapshotDirs(ctx context.Context, id, dir string) ([]string, error) {
	out, code, err := b.restic(ctx, 16<<20, "ls", "--", id, dir)
	if err != nil {
		return nil, dockerFailure(err, "list backup")
	}
	if code != 0 {
		return nil, errSnapshotMissing
	}
	var names []string
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		var n struct {
			Type string `json:"struct_type"`
			Name string `json:"name"`
			Kind string `json:"type"`
			Path string `json:"path"`
		}
		if json.Unmarshal(sc.Bytes(), &n) == nil && n.Type == "node" && n.Kind == "dir" && path.Dir(n.Path) == dir && plainName(n.Name) {
			names = append(names, n.Name)
		}
	}
	return names, sc.Err()
}

// RestoreMailbox brings a mailbox's mail back from a snapshot as a new mail
// folder, "Restored-<snapshot>", with the mailbox's other folders below it.
// The mail that is there now is not touched.
func (s *Service) RestoreMailbox(ctx context.Context, req *agentv1.RestoreMailboxRequest) (*agentv1.RestoreMailboxResponse, error) {
	acct, uid, err := s.checkRef(req.GetAccount())
	if err != nil {
		return nil, err
	}
	id, domain, local := req.GetSnapshotId(), req.GetDomain(), req.GetLocal()
	if !snapshotRe.MatchString(id) || !validMailDomain(domain) || !validMailLocal(local) {
		return nil, errInvalidBackup
	}
	if s.Mail.Run == nil {
		return nil, errMailOff
	}
	ctx, cancel := context.WithTimeout(ctx, backupTimeout)
	defer cancel()
	b, done, err := s.openBackupWith(ctx, req.GetAccount(), req.GetPassword(), req.GetS3(), mailWrite)
	if err != nil {
		return nil, err
	}
	defer done()

	maildir := domain + "/" + local + "/Maildir"
	folder := "Restored-" + id[:8]
	exists, err := s.mailFolderExists(acct, maildir+"/."+folder)
	if err != nil {
		slog.Error("mail.restore", "account", acct, "uid", uid, "err", err)
		return nil, errBackupFailed
	}
	if exists {
		return nil, errRestoreExists
	}
	src := ctrMail + "/" + maildir
	names, err := b.snapshotDirs(ctx, id, src)
	if err != nil {
		return nil, err
	}
	// Maildir++: the inbox is the folder itself, "X" is ".X", "X.Y" is ".X.Y".
	var folders []string
	for _, n := range names {
		switch {
		case n == "cur":
			folders = append(folders, "")
		case strings.HasPrefix(n, ".") && !strings.HasPrefix(n, ".Restored-") && len(n)+len(folder) < 250:
			folders = append(folders, n)
		}
	}
	if len(folders) == 0 {
		return nil, errMailNotInSnapshot
	}
	if len(folders) > maxMailFolders {
		return nil, errInvalidBackup
	}
	res := &agentv1.RestoreMailboxResponse{Folder: folder}
	subscribe := []string{"mailbox", "subscribe", "-u", local + "@" + domain}
	for _, f := range folders {
		from := src
		if f != "" {
			from += "/" + f
		}
		// Messages only: indexes and UIDs are made anew for the new folder.
		_, code, err := b.restic(ctx, 64<<10, "restore", "--target", src+"/."+folder+f, "--include", "/cur", "--include", "/new", "--", id+":"+from)
		if err != nil {
			return nil, dockerFailure(err, "restore mail")
		}
		if code != 0 {
			return nil, errBackupFailed
		}
		n, err := s.countMessages(acct, maildir+"/."+folder+f)
		if err != nil {
			slog.Error("mail.restore_count", "account", acct, "err", err)
			return nil, errBackupFailed
		}
		res.Messages += n
		if mailSubscribeRe.MatchString(f) {
			subscribe = append(subscribe, folder+f)
		}
	}
	if _, err := s.Mail.Run(ctx, execsafe.Doveadm, subscribe...); err != nil {
		// The folders are there; some mail programs show them only when asked.
		slog.Warn("mail.restore_subscribe", "account", acct, "err", err)
	}
	return res, nil
}

// countMessages counts the messages in a mail folder. restic's own count has
// the folders in it too.
func (s *Service) countMessages(acct, rel string) (uint64, error) {
	r, err := os.OpenRoot(s.Mail.Root)
	if err != nil {
		return 0, err
	}
	defer func() { _ = r.Close() }()
	var n uint64
	for _, sub := range []string{"cur", "new"} {
		d, err := r.Open(acct + "/" + rel + "/" + sub)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return 0, err
		}
		for {
			es, err := d.ReadDir(1024)
			for _, e := range es {
				if e.Type().IsRegular() {
					n++
				}
			}
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				_ = d.Close()
				return 0, err
			}
		}
		_ = d.Close()
	}
	return n, nil
}

func (s *Service) mailFolderExists(acct, rel string) (bool, error) {
	r, err := os.OpenRoot(s.Mail.Root)
	if err != nil {
		return false, err
	}
	defer func() { _ = r.Close() }()
	_, err = r.Lstat(acct + "/" + rel)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}
