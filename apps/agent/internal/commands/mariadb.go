package commands

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
)

// MariaDB error numbers the agent maps to stable codes.
const (
	erDBCreateExists   = 1007 // CREATE DATABASE: exists
	erDBDropExists     = 1008 // DROP DATABASE: does not exist
	erCannotUser       = 1396 // CREATE/ALTER/DROP USER on a user that is (not) there
	erNonexistingGrant = 1141 // REVOKE: nothing to revoke
)

// fullNameRe is every database or user name the agent ever puts in SQL:
// an account name, "_", and a name checked by dbNameRe. Nothing else is
// spliced into a statement (MariaDB takes no placeholders for names).
// The part after the prefix may start with "_" only for the agent's own
// import user; customer names never do (dbNameRe).
var fullNameRe = regexp.MustCompile(`^[a-z][a-z0-9]{2,15}_[a-z0-9_][a-z0-9_]{0,31}$`)

// prefixRe is an account prefix, "<account>_".
var prefixRe = regexp.MustCompile(`^[a-z][a-z0-9]{2,15}_$`)

// MariaDB is the server's MariaDB, reached as root over its socket.
type MariaDB struct{ db *sql.DB }

// NewMariaDB opens a connection pool to MariaDB's Unix socket as root
// (unix_socket login: the agent runs as root, so no password exists).
func NewMariaDB(socket string) (*MariaDB, error) {
	cfg := mysql.NewConfig()
	cfg.User = "root"
	cfg.Net = "unix"
	cfg.Addr = socket
	cfg.Timeout = 5 * time.Second
	cfg.ReadTimeout = 2 * time.Minute
	cfg.WriteTimeout = 2 * time.Minute
	conn, err := mysql.NewConnector(cfg)
	if err != nil {
		return nil, err
	}
	db := sql.OpenDB(conn)
	db.SetMaxOpenConns(4)
	db.SetConnMaxIdleTime(time.Minute)
	return &MariaDB{db: db}, nil
}

// Close closes the pool.
func (m *MariaDB) Close() error { return m.db.Close() }

func isMariaErr(err error, n uint16) bool {
	var me *mysql.MySQLError
	return errors.As(err, &me) && me.Number == n
}

// ident quotes a checked name as an identifier.
func ident(name string) (string, error) {
	if !fullNameRe.MatchString(name) {
		return "", errDbName
	}
	return "`" + name + "`", nil
}

// grantDB quotes a checked database name for GRANT and REVOKE, where "_"
// and "%" are wildcards: unescaped, a grant on `shop_a_b` would also cover
// `shopxa_b`, another account's database.
func grantDB(name string) (string, error) {
	if !fullNameRe.MatchString(name) {
		return "", errDbName
	}
	return "`" + strings.ReplaceAll(name, "_", `\_`) + "`", nil
}

// account quotes a checked user name as 'user'@'localhost'.
func account(user string) (string, error) {
	if !fullNameRe.MatchString(user) {
		return "", errDbName
	}
	return "'" + user + "'@'localhost'", nil
}

// likePrefix is a LIKE pattern for names starting with prefix.
func likePrefix(prefix string) (string, error) {
	if !prefixRe.MatchString(prefix) {
		return "", errDbName
	}
	return strings.ReplaceAll(prefix, "_", `\_`) + "%", nil
}

func (m *MariaDB) createDatabase(ctx context.Context, name string) error {
	q, err := ident(name)
	if err != nil {
		return err
	}
	_, err = m.db.ExecContext(ctx, "CREATE DATABASE "+q+" CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci")
	if isMariaErr(err, erDBCreateExists) {
		return errDbExists
	}
	return err
}

func (m *MariaDB) dropDatabase(ctx context.Context, name string) (bool, error) {
	q, err := ident(name)
	if err != nil {
		return false, err
	}
	_, err = m.db.ExecContext(ctx, "DROP DATABASE "+q)
	if isMariaErr(err, erDBDropExists) {
		return false, nil
	}
	return err == nil, err
}

func (m *MariaDB) databaseExists(ctx context.Context, name string) (bool, error) {
	var n int
	err := m.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM information_schema.schemata WHERE schema_name = ?", name).Scan(&n)
	return n > 0, err
}

func (m *MariaDB) createUser(ctx context.Context, user, password string) error {
	a, err := account(user)
	if err != nil {
		return err
	}
	if !passwordRe.MatchString(password) {
		return errors.New("unexpected password alphabet")
	}
	_, err = m.db.ExecContext(ctx, fmt.Sprintf("CREATE USER %s IDENTIFIED BY '%s' WITH MAX_USER_CONNECTIONS %d", a, password, maxUserConnections))
	if isMariaErr(err, erCannotUser) {
		return errDbUserExists
	}
	return err
}

func (m *MariaDB) setPassword(ctx context.Context, user, password string) error {
	a, err := account(user)
	if err != nil {
		return err
	}
	if !passwordRe.MatchString(password) {
		return errors.New("unexpected password alphabet")
	}
	_, err = m.db.ExecContext(ctx, fmt.Sprintf("ALTER USER %s IDENTIFIED BY '%s'", a, password))
	if isMariaErr(err, erCannotUser) {
		return errDbUserMissing
	}
	return err
}

func (m *MariaDB) dropUser(ctx context.Context, user string) (bool, error) {
	a, err := account(user)
	if err != nil {
		return false, err
	}
	_, err = m.db.ExecContext(ctx, "DROP USER "+a)
	if isMariaErr(err, erCannotUser) {
		return false, nil
	}
	return err == nil, err
}

func (m *MariaDB) userExists(ctx context.Context, user string) (bool, error) {
	var n int
	err := m.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM mysql.user WHERE user = ? AND host = 'localhost'", user).Scan(&n)
	return n > 0, err
}

func (m *MariaDB) setAccess(ctx context.Context, user, database string, access agentv1.DbAccess) error {
	a, err := account(user)
	if err != nil {
		return err
	}
	d, err := grantDB(database)
	if err != nil {
		return err
	}
	_, err = m.db.ExecContext(ctx, "REVOKE ALL PRIVILEGES ON "+d+".* FROM "+a)
	if err != nil && !isMariaErr(err, erNonexistingGrant) {
		return err
	}
	switch access {
	case agentv1.DbAccess_DB_ACCESS_ALL:
		_, err = m.db.ExecContext(ctx, "GRANT ALL PRIVILEGES ON "+d+".* TO "+a)
	case agentv1.DbAccess_DB_ACCESS_READ_ONLY:
		_, err = m.db.ExecContext(ctx, "GRANT SELECT, SHOW VIEW ON "+d+".* TO "+a)
	default:
		err = nil
	}
	return err
}

func (m *MariaDB) databases(ctx context.Context, prefix string) (map[string]uint64, error) {
	like, err := likePrefix(prefix)
	if err != nil {
		return nil, err
	}
	rows, err := m.db.QueryContext(ctx, `SELECT s.schema_name, COALESCE(SUM(t.data_length + t.index_length), 0)
FROM information_schema.schemata s
LEFT JOIN information_schema.tables t ON t.table_schema = s.schema_name
WHERE s.schema_name LIKE ?
GROUP BY s.schema_name`, like)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]uint64{}
	for rows.Next() {
		var name string
		var size uint64
		if err := rows.Scan(&name, &size); err != nil {
			return nil, err
		}
		out[name] = size
	}
	return out, rows.Err()
}

func (m *MariaDB) users(ctx context.Context, prefix string) ([]string, error) {
	like, err := likePrefix(prefix)
	if err != nil {
		return nil, err
	}
	rows, err := m.db.QueryContext(ctx, "SELECT user FROM mysql.user WHERE host = 'localhost' AND user LIKE ?", like)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// prepareImportUser creates the account's import user if needed, gives it
// password, unlocks it and grants it ALL on database.
func (m *MariaDB) prepareImportUser(ctx context.Context, user, password, database string) error {
	a, err := account(user)
	if err != nil {
		return err
	}
	d, err := grantDB(database)
	if err != nil {
		return err
	}
	if !passwordRe.MatchString(password) {
		return errors.New("unexpected password alphabet")
	}
	for _, q := range []string{
		fmt.Sprintf("CREATE USER IF NOT EXISTS %s IDENTIFIED BY '%s' WITH MAX_USER_CONNECTIONS 2 ACCOUNT LOCK", a, password),
		fmt.Sprintf("ALTER USER %s IDENTIFIED BY '%s' ACCOUNT UNLOCK", a, password),
		"GRANT ALL PRIVILEGES ON " + d + ".* TO " + a,
	} {
		if _, err := m.db.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	return nil
}

// lockUser stops user from signing in. Objects it defined keep working.
func (m *MariaDB) lockUser(ctx context.Context, user string) error {
	a, err := account(user)
	if err != nil {
		return err
	}
	_, err = m.db.ExecContext(ctx, "ALTER USER "+a+" ACCOUNT LOCK")
	return err
}
