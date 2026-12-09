package commands

import (
	"context"
	"crypto/rand"
	"regexp"
	"sort"
	"strings"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Customer databases on the server's MariaDB (PLAN P1-D7). Every name is
// "<account>_<name>": account names have no underscore, so one account's
// prefix never matches another account's names.

var (
	errDatabasesOff  = status.Error(codes.FailedPrecondition, "databases_unavailable")
	errDbName        = status.Error(codes.InvalidArgument, "invalid_db_name")
	errDbAccess      = status.Error(codes.InvalidArgument, "invalid_db_access")
	errDbExists      = status.Error(codes.AlreadyExists, "db_exists")
	errDbMissing     = status.Error(codes.NotFound, "db_not_found")
	errDbUserExists  = status.Error(codes.AlreadyExists, "db_user_exists")
	errDbUserMissing = status.Error(codes.NotFound, "db_user_not_found")
)

// dbNameRe is a database or user name without the account prefix. The
// longest full name (16 + 1 + 32) fits MariaDB's limits (64 for databases,
// 80 for users).
var dbNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_]{0,31}$`)

// passwordRe is what rand.Text returns; passwords are put in SQL only after
// matching it.
var passwordRe = regexp.MustCompile(`^[A-Z2-7]{26}$`)

// maxUserConnections keeps one account from using up the server's
// connections.
const maxUserConnections = 30

// DatabasesConfig configures customer databases.
type DatabasesConfig struct {
	// Socket is MariaDB's Unix socket; empty turns databases off. Account
	// containers get its directory, read-only, at /run/mysqld.
	Socket string
}

// dbOps is MariaDB, as the agent uses it. Names are full names; the
// implementation quotes them, escapes grant wildcards and maps errors to
// the codes above.
type dbOps interface {
	createDatabase(ctx context.Context, name string) error
	dropDatabase(ctx context.Context, name string) (bool, error)
	databaseExists(ctx context.Context, name string) (bool, error)
	createUser(ctx context.Context, user, password string) error
	setPassword(ctx context.Context, user, password string) error
	dropUser(ctx context.Context, user string) (bool, error)
	userExists(ctx context.Context, user string) (bool, error)
	// setAccess replaces user's privileges on database.
	setAccess(ctx context.Context, user, database string, access agentv1.DbAccess) error
	// databases maps every database starting with prefix to its size.
	databases(ctx context.Context, prefix string) (map[string]uint64, error)
	// users lists every user starting with prefix.
	users(ctx context.Context, prefix string) ([]string, error)
	// prepareImportUser creates or updates the import user for one import.
	prepareImportUser(ctx context.Context, user, password, database string) error
	lockUser(ctx context.Context, user string) error
}

// dbAccount checks the account (as the other commands do, including its
// Linux user) and returns its name prefix, "<account>_".
func (s *Service) dbAccount(ref *agentv1.AccountRef) (string, error) {
	if s.db == nil {
		return "", errDatabasesOff
	}
	name, uid, err := s.checkRef(ref)
	if err != nil {
		return "", err
	}
	idx, err := s.passwd()
	if err != nil {
		return "", err
	}
	e, ok := idx.byName[LinuxUserPrefix+name]
	if !ok {
		return "", errMissing
	}
	if e.UID != uid {
		return "", errConflict
	}
	return name + "_", nil
}

// dbName returns prefix+name after checking name.
func dbName(prefix, name string) (string, error) {
	if !dbNameRe.MatchString(name) {
		return "", errDbName
	}
	return prefix + name, nil
}

func newPassword() string {
	p := rand.Text()
	if !passwordRe.MatchString(p) {
		panic("rand.Text changed its alphabet") // never put anything else in SQL
	}
	return p
}

// CreateDatabase creates an empty database.
func (s *Service) CreateDatabase(ctx context.Context, req *agentv1.CreateDatabaseRequest) (*agentv1.CreateDatabaseResponse, error) {
	prefix, err := s.dbAccount(req.GetAccount())
	if err != nil {
		return nil, err
	}
	name, err := dbName(prefix, req.GetName())
	if err != nil {
		return nil, err
	}
	if err := s.db.createDatabase(ctx, name); err != nil {
		return nil, dbFailure(err, "create database")
	}
	return &agentv1.CreateDatabaseResponse{Database: name}, nil
}

// DropDatabase drops a database and takes away every grant on it, so a
// database created later under the same name starts with none.
func (s *Service) DropDatabase(ctx context.Context, req *agentv1.DropDatabaseRequest) (*agentv1.DropDatabaseResponse, error) {
	prefix, err := s.dbAccount(req.GetAccount())
	if err != nil {
		return nil, err
	}
	name, err := dbName(prefix, req.GetName())
	if err != nil {
		return nil, err
	}
	users, err := s.db.users(ctx, prefix)
	if err != nil {
		return nil, dbFailure(err, "list users")
	}
	for _, u := range users {
		if err := s.db.setAccess(ctx, u, name, agentv1.DbAccess_DB_ACCESS_NONE); err != nil {
			return nil, dbFailure(err, "revoke access")
		}
	}
	dropped, err := s.db.dropDatabase(ctx, name)
	if err != nil {
		return nil, dbFailure(err, "drop database")
	}
	return &agentv1.DropDatabaseResponse{Dropped: dropped}, nil
}

// CreateDbUser creates a user with a new random password.
func (s *Service) CreateDbUser(ctx context.Context, req *agentv1.CreateDbUserRequest) (*agentv1.CreateDbUserResponse, error) {
	prefix, err := s.dbAccount(req.GetAccount())
	if err != nil {
		return nil, err
	}
	user, err := dbName(prefix, req.GetName())
	if err != nil {
		return nil, err
	}
	pw := newPassword()
	if err := s.db.createUser(ctx, user, pw); err != nil {
		return nil, dbFailure(err, "create user")
	}
	return &agentv1.CreateDbUserResponse{User: user, Password: pw}, nil
}

// ResetDbUserPassword gives a user a new random password.
func (s *Service) ResetDbUserPassword(ctx context.Context, req *agentv1.ResetDbUserPasswordRequest) (*agentv1.ResetDbUserPasswordResponse, error) {
	prefix, err := s.dbAccount(req.GetAccount())
	if err != nil {
		return nil, err
	}
	user, err := dbName(prefix, req.GetName())
	if err != nil {
		return nil, err
	}
	pw := newPassword()
	if err := s.db.setPassword(ctx, user, pw); err != nil {
		return nil, dbFailure(err, "set password")
	}
	return &agentv1.ResetDbUserPasswordResponse{Password: pw}, nil
}

// DropDbUser drops a user (and with it, its grants).
func (s *Service) DropDbUser(ctx context.Context, req *agentv1.DropDbUserRequest) (*agentv1.DropDbUserResponse, error) {
	prefix, err := s.dbAccount(req.GetAccount())
	if err != nil {
		return nil, err
	}
	user, err := dbName(prefix, req.GetName())
	if err != nil {
		return nil, err
	}
	dropped, err := s.db.dropUser(ctx, user)
	if err != nil {
		return nil, dbFailure(err, "drop user")
	}
	return &agentv1.DropDbUserResponse{Dropped: dropped}, nil
}

// SetDbAccess sets one user's access to one database of the same account.
func (s *Service) SetDbAccess(ctx context.Context, req *agentv1.SetDbAccessRequest) (*agentv1.SetDbAccessResponse, error) {
	prefix, err := s.dbAccount(req.GetAccount())
	if err != nil {
		return nil, err
	}
	user, err := dbName(prefix, req.GetUser())
	if err != nil {
		return nil, err
	}
	database, err := dbName(prefix, req.GetDatabase())
	if err != nil {
		return nil, err
	}
	switch req.GetAccess() {
	case agentv1.DbAccess_DB_ACCESS_NONE, agentv1.DbAccess_DB_ACCESS_READ_ONLY, agentv1.DbAccess_DB_ACCESS_ALL:
	default:
		return nil, errDbAccess
	}
	if ok, err := s.db.userExists(ctx, user); err != nil {
		return nil, dbFailure(err, "find user")
	} else if !ok {
		return nil, errDbUserMissing
	}
	if ok, err := s.db.databaseExists(ctx, database); err != nil {
		return nil, dbFailure(err, "find database")
	} else if !ok {
		return nil, errDbMissing
	}
	if err := s.db.setAccess(ctx, user, database, req.GetAccess()); err != nil {
		return nil, dbFailure(err, "set access")
	}
	return &agentv1.SetDbAccessResponse{}, nil
}

// ListDatabases lists the account's databases with sizes, and its users.
func (s *Service) ListDatabases(ctx context.Context, req *agentv1.ListDatabasesRequest) (*agentv1.ListDatabasesResponse, error) {
	prefix, err := s.dbAccount(req.GetAccount())
	if err != nil {
		return nil, err
	}
	dbs, err := s.db.databases(ctx, prefix)
	if err != nil {
		return nil, dbFailure(err, "list databases")
	}
	users, err := s.db.users(ctx, prefix)
	if err != nil {
		return nil, dbFailure(err, "list users")
	}
	res := &agentv1.ListDatabasesResponse{}
	for name, size := range dbs {
		res.Databases = append(res.Databases, &agentv1.DatabaseInfo{Name: strings.TrimPrefix(name, prefix), SizeBytes: size})
	}
	sort.Slice(res.Databases, func(i, j int) bool { return res.Databases[i].GetName() < res.Databases[j].GetName() })
	for _, u := range users {
		if short := strings.TrimPrefix(u, prefix); !strings.HasPrefix(short, "_") { // the import user is the agent's
			res.Users = append(res.Users, short)
		}
	}
	sort.Strings(res.Users)
	return res, nil
}

// PurgeDatabases drops every database and user of the account.
func (s *Service) PurgeDatabases(ctx context.Context, req *agentv1.PurgeDatabasesRequest) (*agentv1.PurgeDatabasesResponse, error) {
	prefix, err := s.dbPurgeAccount(req.GetAccount())
	if err != nil {
		return nil, err
	}
	res := &agentv1.PurgeDatabasesResponse{}
	users, err := s.db.users(ctx, prefix)
	if err != nil {
		return nil, dbFailure(err, "list users")
	}
	for _, u := range users {
		if ok, err := s.db.dropUser(ctx, u); err != nil {
			return nil, dbFailure(err, "drop user")
		} else if ok {
			res.UsersDropped++
		}
	}
	dbs, err := s.db.databases(ctx, prefix)
	if err != nil {
		return nil, dbFailure(err, "list databases")
	}
	for name := range dbs {
		if ok, err := s.db.dropDatabase(ctx, name); err != nil {
			return nil, dbFailure(err, "drop database")
		} else if ok {
			res.DatabasesDropped++
		}
	}
	return res, nil
}

// dbPurgeAccount is dbAccount without the Linux user check: purging runs
// while an account is deleted, possibly after its user is gone.
func (s *Service) dbPurgeAccount(ref *agentv1.AccountRef) (string, error) {
	if s.db == nil {
		return "", errDatabasesOff
	}
	name, _, err := s.checkRef(ref)
	if err != nil {
		return "", err
	}
	return name + "_", nil
}

// dbFailure passes the stable codes through and hides everything else
// (MariaDB's messages can contain names and SQL).
func dbFailure(err error, what string) error {
	if _, ok := status.FromError(err); ok {
		return err
	}
	return status.Error(codes.Internal, what+" failed")
}
