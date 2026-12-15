//go:build integration

package repository

import (
	"database/sql"
	"net/url"
	"strings"
	"testing"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// These checks exercise concurrent independent commits and cannot use the
// suite's rollback-only testTx. Keep fixtures, injected constraints and all
// rollup triggers inside a fresh database in the harness's test container.
func TestAssistantPostgres(t *testing.T) {
	dsn, err := url.Parse(integrationDSN)
	require.NoError(t, err)
	name := "assistant_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	_, err = integrationDB.ExecContext(t.Context(), "CREATE DATABASE "+name)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := integrationDB.Exec("DROP DATABASE " + name)
		require.NoError(t, err)
	})
	dsn.Path = "/" + name
	db, err := sql.Open("postgres", dsn.String())
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, ApplyMigrations(t.Context(), db))
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	testAssistantDB(t, db, client, testRedis(t))
}
