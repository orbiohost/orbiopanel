package commands

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path"
	"regexp"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"

	"github.com/orbiopanel/orbiopanel/apps/agent/internal/execsafe"
)

// Database export and import (PLAN P1-D12).
//
// Export runs mariadb-dump as root (the only user that can read every
// object, including other users' views and triggers) and writes its output
// into the account's home as the account's Linux user, so the dump counts
// against the account and the file manager can download it.
//
// Import runs SQL the customer supplied, so it never runs as root:
//   - the mariadb client runs as the account's Linux user, with --sandbox,
//     --binary-mode and --local-infile=0, so the file cannot run shell
//     commands, read other files or load local files;
//   - it signs in as the account's import user, "<account>__import" (a
//     name customers cannot choose: theirs never start with "_"), which has
//     a new random password each time, is locked between imports, and holds
//     ALL on the target database only;
//   - DEFINER clauses are removed, so objects in the file get the import
//     user as their definer instead of someone with more rights (MariaDB
//     would refuse a foreign definer anyway: the import user lacks SET USER).

var (
	errDumpPath     = status.Error(codes.InvalidArgument, "invalid_dump_path")
	errExportFailed = status.Error(codes.Internal, "db_export_failed")
	errDbBusy       = status.Error(codes.Aborted, "db_busy")
)

// importUserName is the import user's name after the account prefix.
const importUserName = "_import"

const (
	dbExportTimeout = 6 * time.Hour
	dbImportTimeout = 6 * time.Hour
)

// dbBusy holds one lock per account: one import or export at a time, so the
// import user's password is never changed under a running import.
var dbBusy sync.Map // prefix -> *sync.Mutex

func lockDB(prefix string) (func(), error) {
	m, _ := dbBusy.LoadOrStore(prefix, &sync.Mutex{})
	mu := m.(*sync.Mutex)
	if !mu.TryLock() {
		return nil, errDbBusy
	}
	return mu.Unlock, nil
}

// dumpPath checks a path in the home for a dump: .sql or .sql.gz.
func dumpPath(raw string) (string, bool, error) {
	p, err := relPath(raw)
	if err != nil || p == "." {
		return "", false, errDumpPath
	}
	switch {
	case strings.HasSuffix(p, ".sql.gz") && len(path.Base(p)) > len(".sql.gz"):
		return p, true, nil
	case strings.HasSuffix(p, ".sql") && len(path.Base(p)) > len(".sql"):
		return p, false, nil
	}
	return "", false, errDumpPath
}

// dbTarget checks the request's account and database and returns the
// prefix, the full database name and the account's uid and gid.
func (s *Service) dbTarget(ctx context.Context, ref *agentv1.AccountRef, name string) (prefix, full string, uid, gid uint32, err error) {
	if prefix, err = s.dbAccount(ref); err != nil {
		return
	}
	if full, err = dbName(prefix, name); err != nil {
		return
	}
	idx, err := s.passwd()
	if err != nil {
		return
	}
	e := idx.byName[LinuxUserPrefix+strings.TrimSuffix(prefix, "_")]
	uid, gid = e.UID, e.GID
	ok, err := s.db.databaseExists(ctx, full)
	if err != nil {
		err = dbFailure(err, "check database")
	} else if !ok {
		err = errDbMissing
	}
	return
}

// ExportDatabase writes a dump of the database to a new file in the home.
func (s *Service) ExportDatabase(ctx context.Context, req *agentv1.ExportDatabaseRequest) (*agentv1.ExportDatabaseResponse, error) {
	dest, gz, err := dumpPath(req.GetDest())
	if err != nil {
		return nil, err
	}
	if err := changeable(dest); err != nil {
		return nil, err
	}
	prefix, full, _, _, err := s.dbTarget(ctx, req.GetAccount(), req.GetName())
	if err != nil {
		return nil, err
	}
	unlock, err := lockDB(prefix)
	if err != nil {
		return nil, err
	}
	defer unlock()

	// The dump is started here, by root; only copying it into the home runs
	// as the account user (a child started from that thread would inherit
	// its reduced credentials).
	pr, pw := io.Pipe()
	defer pr.Close()
	dumpErr := make(chan error, 1)
	go func() {
		_, err := execsafe.RunStream(ctx, execsafe.MariaDBDump, []string{
			"--no-defaults", "--socket=" + s.Databases.Socket, "--user=root",
			"--single-transaction", "--quick", "--routines", "--triggers", "--events", "--hex-blob",
			"--default-character-set=utf8mb4", "--no-tablespaces", "--skip-dump-date", "--", full,
		}, execsafe.Options{Timeout: dbExportTimeout}, execsafe.Stream{Stdout: pw})
		_ = pw.CloseWithError(err)
		dumpErr <- err
	}()

	out := &agentv1.ExportDatabaseResponse{}
	err = s.inHome(ctx, req.GetAccount(), func(r *os.Root) error {
		if _, err := r.Lstat(dest); err == nil {
			return errPathExists
		}
		if err := mkdirAll(r, path.Dir(dest)); err != nil {
			return err
		}
		tmp := path.Join(path.Dir(dest), ".orbio-"+randHex(8)+".tmp")
		f, err := createFile(r, tmp, 0o600)
		if err != nil {
			return err
		}
		werr := func() error {
			var w io.Writer = f
			var zw *gzip.Writer
			if gz {
				zw = gzip.NewWriter(f)
				w = zw
			}
			if _, err := io.Copy(w, pr); err != nil {
				return err
			}
			if zw != nil {
				if err := zw.Close(); err != nil {
					return err
				}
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
		out.Info, err = entryOf(r, dest, dest)
		return err
	})
	// Unblock the dump if the copy stopped early, then wait for it.
	_ = pr.CloseWithError(errors.New("export stopped"))
	derr := <-dumpErr
	switch {
	case err != nil && (derr == nil || status.Code(err) != codes.Internal):
		// Refused on the file side (the dump then failed on the closed pipe).
		return nil, err
	case derr != nil || err != nil:
		slog.Warn("db.export", "database", full, "dump_err", derr, "copy_err", err)
		return nil, errExportFailed
	}
	return out, nil
}

// ImportDatabase runs a dump file from the home against the database.
func (s *Service) ImportDatabase(ctx context.Context, req *agentv1.ImportDatabaseRequest) (*agentv1.ImportDatabaseResponse, error) {
	src, gz, err := dumpPath(req.GetPath())
	if err != nil {
		return nil, err
	}
	if err := readable(src); err != nil {
		return nil, err
	}
	prefix, full, uid, gid, err := s.dbTarget(ctx, req.GetAccount(), req.GetName())
	if err != nil {
		return nil, err
	}
	unlock, err := lockDB(prefix)
	if err != nil {
		return nil, err
	}
	defer unlock()

	user := prefix + importUserName
	password := newPassword()
	if err := s.db.prepareImportUser(ctx, user, password, full); err != nil {
		return nil, dbFailure(err, "prepare import user")
	}
	defer func() {
		if err := s.db.lockUser(context.WithoutCancel(ctx), user); err != nil {
			slog.Error("db.import.lock", "user", user, "err", err)
		}
	}()

	pr, pw := io.Pipe()
	defer pr.Close()
	type result struct {
		res execsafe.Result
		err error
	}
	done := make(chan result, 1)
	go func() {
		res, err := execsafe.RunStream(ctx, execsafe.MariaDB, []string{
			"--no-defaults", "--socket=" + s.Databases.Socket, "--user=" + user, "--database=" + full,
			"--sandbox", "--binary-mode", "--local-infile=0", "--batch",
			"--default-character-set=utf8mb4", "--max-allowed-packet=256M",
		}, execsafe.Options{Timeout: dbImportTimeout}, execsafe.Stream{
			Stdin: pr, Env: []string{"MYSQL_PWD=" + password}, UID: uid, GID: gid,
		})
		// The client stopped (finished or failed): unblock the copy.
		_ = pr.CloseWithError(errors.New("import stopped"))
		done <- result{res, err}
	}()

	var read uint64
	cerr := s.inHome(ctx, req.GetAccount(), func(r *os.Root) error {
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
		var in io.Reader = f
		if gz {
			zr, err := gzip.NewReader(f)
			if err != nil {
				return errDumpPath
			}
			defer zr.Close()
			in = zr
		}
		n, err := io.Copy(pw, newDefinerFilter(in))
		read = uint64(n) //nolint:gosec // non-negative
		return err
	})
	_ = pw.Close()
	res := <-done
	out := &agentv1.ImportDatabaseResponse{BytesRead: read}
	var ee *execsafe.ExitError
	switch {
	case errors.As(res.err, &ee):
		// SQL errors in the file: the customer's to read.
		out.Error = firstLine(ee.Stderr)
		return out, nil
	case res.err != nil:
		slog.Warn("db.import", "database", full, "err", res.err)
		return nil, status.Error(codes.Internal, "import failed")
	case cerr != nil && !strings.Contains(cerr.Error(), "import stopped"):
		return nil, cerr
	}
	out.Ok = true
	return out, nil
}

// firstLine keeps the client's error message from "ERROR" on (with its
// "at line N", which helps), without the statement it echoes before it.
func firstLine(s string) string {
	if i := strings.Index(s, "ERROR"); i >= 0 {
		s = s[i:]
	}
	return truncUTF8(strings.TrimSpace(s), 300)
}

// definerRe matches a DEFINER clause as mariadb-dump and mysqldump write
// them: DEFINER=`user`@`host` (backticks, quotes or bare words).
var definerRe = regexp.MustCompile("(?i)DEFINER\\s*=\\s*(?:`[^`]*`|'[^']*'|\"[^\"]*\"|CURRENT_USER(?:\\s*\\(\\s*\\))?|[A-Za-z0-9_$.-]+)(?:\\s*@\\s*(?:`[^`]*`|'[^']*'|\"[^\"]*\"|[A-Za-z0-9_.%$-]+))?")

// definerLineMax is the longest line the filter looks at; longer lines
// (table data) pass through unchanged.
const definerLineMax = 64 << 10

// definerFilter removes DEFINER clauses from lines that begin a CREATE or
// ALTER statement, or a /*!...*/ version comment (how dumps write them).
// Nothing else is changed: dumps escape newlines inside strings, and
// mariadb-dump writes each row on its own line starting with "(", so a
// value that happens to contain "DEFINER=" is never touched.
type definerFilter struct {
	r    *bufio.Reader
	buf  []byte
	long bool // inside a line longer than definerLineMax
}

func newDefinerFilter(r io.Reader) io.Reader {
	return &definerFilter{r: bufio.NewReaderSize(r, definerLineMax)}
}

func (d *definerFilter) Read(p []byte) (int, error) {
	for len(d.buf) == 0 {
		line, err := d.r.ReadSlice('\n')
		switch {
		case errors.Is(err, bufio.ErrBufferFull):
			d.buf = append(d.buf[:0], line...)
			d.long = true
			continue
		case d.long:
			d.buf = append(d.buf[:0], line...)
			d.long = false
		case len(line) > 0:
			d.buf = append(d.buf[:0], filterLine(line)...)
		}
		if len(d.buf) == 0 && err != nil {
			return 0, err
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return 0, err
		}
	}
	n := copy(p, d.buf)
	d.buf = d.buf[n:]
	return n, nil
}

func filterLine(line []byte) []byte {
	trim := bytes.TrimLeft(line, " \t")
	if !hasPrefixFold(trim, "CREATE") && !hasPrefixFold(trim, "ALTER") && !bytes.HasPrefix(trim, []byte("/*!")) {
		return line
	}
	if !bytes.Contains(bytes.ToUpper(line), []byte("DEFINER")) {
		return line
	}
	return definerRe.ReplaceAll(line, nil)
}

func hasPrefixFold(b []byte, prefix string) bool {
	return len(b) >= len(prefix) && strings.EqualFold(string(b[:len(prefix)]), prefix)
}
