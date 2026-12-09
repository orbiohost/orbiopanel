package agentclient

import (
	"context"
	"time"

	agentv1 "github.com/orbiopanel/orbiopanel/packages/proto/gen/orbiopanel/agent/v1"
)

// Database calls take their names without the "<account>_" prefix; the
// agent adds it. dbPurgeTimeout covers dropping many large databases.
const (
	dbCallTimeout  = 30 * time.Second
	dbPurgeTimeout = 5 * time.Minute
)

// DbAccess is what a user may do in a database.
type DbAccess = agentv1.DbAccess

// Access levels.
const (
	DbAccessNone     = agentv1.DbAccess_DB_ACCESS_NONE
	DbAccessReadOnly = agentv1.DbAccess_DB_ACCESS_READ_ONLY
	DbAccessAll      = agentv1.DbAccess_DB_ACCESS_ALL
)

// CreateDatabase creates <account>_<name> and returns the full name.
func (c *Client) CreateDatabase(ctx context.Context, a Account, name string) (string, error) {
	ctx, cancel := c.call(ctx, dbCallTimeout)
	defer cancel()
	res, err := c.api.CreateDatabase(ctx, &agentv1.CreateDatabaseRequest{Meta: Meta(ctx), Account: a.ref(), Name: name})
	return res.GetDatabase(), err
}

// DropDatabase drops <account>_<name> after revoking the account's users.
func (c *Client) DropDatabase(ctx context.Context, a Account, name string) error {
	ctx, cancel := c.call(ctx, dbPurgeTimeout)
	defer cancel()
	_, err := c.api.DropDatabase(ctx, &agentv1.DropDatabaseRequest{Meta: Meta(ctx), Account: a.ref(), Name: name})
	return err
}

// CreateDbUser creates <account>_<name> and returns its full name and the
// password, which is never available again.
func (c *Client) CreateDbUser(ctx context.Context, a Account, name string) (user, password string, err error) {
	ctx, cancel := c.call(ctx, dbCallTimeout)
	defer cancel()
	res, err := c.api.CreateDbUser(ctx, &agentv1.CreateDbUserRequest{Meta: Meta(ctx), Account: a.ref(), Name: name})
	return res.GetUser(), res.GetPassword(), err
}

// ResetDbUserPassword sets and returns a new random password.
func (c *Client) ResetDbUserPassword(ctx context.Context, a Account, name string) (string, error) {
	ctx, cancel := c.call(ctx, dbCallTimeout)
	defer cancel()
	res, err := c.api.ResetDbUserPassword(ctx, &agentv1.ResetDbUserPasswordRequest{Meta: Meta(ctx), Account: a.ref(), Name: name})
	return res.GetPassword(), err
}

// DropDbUser drops <account>_<name>.
func (c *Client) DropDbUser(ctx context.Context, a Account, name string) error {
	ctx, cancel := c.call(ctx, dbCallTimeout)
	defer cancel()
	_, err := c.api.DropDbUser(ctx, &agentv1.DropDbUserRequest{Meta: Meta(ctx), Account: a.ref(), Name: name})
	return err
}

// SetDbAccess replaces what user may do in database.
func (c *Client) SetDbAccess(ctx context.Context, a Account, user, database string, access DbAccess) error {
	ctx, cancel := c.call(ctx, dbCallTimeout)
	defer cancel()
	_, err := c.api.SetDbAccess(ctx, &agentv1.SetDbAccessRequest{
		Meta: Meta(ctx), Account: a.ref(), User: user, Database: database, Access: access,
	})
	return err
}

// ListDatabases returns the account's databases with sizes and its users
// as they are on the server (short names).
func (c *Client) ListDatabases(ctx context.Context, a Account) (*agentv1.ListDatabasesResponse, error) {
	ctx, cancel := c.call(ctx, dbCallTimeout)
	defer cancel()
	return c.api.ListDatabases(ctx, &agentv1.ListDatabasesRequest{Meta: Meta(ctx), Account: a.ref()})
}

// PurgeDatabases drops every database and user of the account (account
// deletion).
func (c *Client) PurgeDatabases(ctx context.Context, a Account) (*agentv1.PurgeDatabasesResponse, error) {
	ctx, cancel := c.call(ctx, dbPurgeTimeout)
	defer cancel()
	return c.api.PurgeDatabases(ctx, &agentv1.PurgeDatabasesRequest{Meta: Meta(ctx), Account: a.ref()})
}

// dbIOTimeout bounds export and import calls (the agent allows 6 h).
const dbIOTimeout = 6 * time.Hour

// ExportDatabase dumps <account>_<name> to dest in the account home.
func (c *Client) ExportDatabase(ctx context.Context, a Account, name, dest string) (*agentv1.ExportDatabaseResponse, error) {
	ctx, cancel := c.call(ctx, dbIOTimeout)
	defer cancel()
	return c.api.ExportDatabase(ctx, &agentv1.ExportDatabaseRequest{Meta: Meta(ctx), Account: a.ref(), Name: name, Dest: dest})
}

// ImportDatabase runs the dump at path (in the account home) against
// <account>_<name>. SQL errors come back as Ok false with the message.
func (c *Client) ImportDatabase(ctx context.Context, a Account, name, path string) (*agentv1.ImportDatabaseResponse, error) {
	ctx, cancel := c.call(ctx, dbIOTimeout)
	defer cancel()
	return c.api.ImportDatabase(ctx, &agentv1.ImportDatabaseRequest{Meta: Meta(ctx), Account: a.ref(), Name: name, Path: path})
}
