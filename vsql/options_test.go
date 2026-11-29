package vsql_test

import (
	"context"
	"database/sql"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/elliotchance/vsql-go/vsql"
)

func TestLockTimeout(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.vsql")
	db := sql.OpenDB(vsql.NewConnector(path, vsql.WithLockTimeout(100*time.Millisecond)))
	defer db.Close()
	if _, err := db.Exec("CREATE TABLE foo (x INTEGER)"); err != nil {
		t.Fatal(err)
	}

	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec("INSERT INTO foo (x) VALUES (1)"); err != nil {
		t.Fatal(err)
	}

	// Another connection waits for 100 milliseconds, rather than 5 seconds.
	start := time.Now()
	_, err = db.Exec("INSERT INTO foo (x) VALUES (2)")
	if state := sqlState(err); state != vsql.SerializationFailureError {
		t.Errorf("got %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("waited for %v", elapsed)
	}
}

func TestIsolationLevelOption(t *testing.T) {
	// The file has to exist, since connecting to a new database fails when
	// the default is READ UNCOMMITTED
	// (https://github.com/elliotchance/vsql/issues/1947).
	path := filepath.Join(t.TempDir(), "test.vsql")
	db := sql.OpenDB(vsql.NewConnector(path))
	if _, err := db.Exec("CREATE TABLE foo (x INTEGER)"); err != nil {
		t.Fatal(err)
	}
	db.Close()

	db = sql.OpenDB(vsql.NewConnector(path, vsql.WithIsolationLevel(sql.LevelReadUncommitted)))
	db.SetMaxOpenConns(1)
	defer db.Close()

	// A statement outside of a transaction is READ UNCOMMITTED, which is
	// READ ONLY.
	if _, err := db.Exec("INSERT INTO foo (x) VALUES (1)"); sqlState(err) != vsql.ReadOnlyTransactionError {
		t.Errorf("got %v", err)
	}

	// So is sql.LevelDefault.
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec("INSERT INTO foo (x) VALUES (1)"); sqlState(err) != vsql.ReadOnlyTransactionError {
		t.Errorf("got %v", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}

	// Another level can still be chosen.
	tx, err = db.BeginTx(context.Background(), &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec("INSERT INTO foo (x) VALUES (1)"); err != nil {
		t.Error(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func TestOtherOptions(t *testing.T) {
	db := sql.OpenDB(vsql.NewConnector(filepath.Join(t.TempDir(), "test.vsql"),
		vsql.WithCreateIndexTimeout(time.Second),
		vsql.WithIsolationLevel(sql.LevelReadCommitted),
		vsql.WithCacheSize(0),
		vsql.WithPageSize(8192),
		vsql.WithFullFsync(true),
		vsql.WithFullFsync(false)))
	defer db.Close()
	for _, query := range []string{
		"CREATE TABLE foo (x INTEGER)",
		"INSERT INTO foo (x) VALUES (1)",
		"CREATE INDEX foo_x ON foo (x)",
	} {
		if _, err := db.Exec(query); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
}

func TestInvalidOptions(t *testing.T) {
	for _, test := range []struct {
		option   vsql.Option
		sqlstate vsql.SQLState
		message  string
	}{
		{vsql.WithLockTimeout(-time.Second), vsql.InvalidAttributeValueError, ""},
		{vsql.WithCreateIndexTimeout(-time.Second), vsql.InvalidAttributeValueError, ""},
		{vsql.WithCacheSize(-1), vsql.InvalidAttributeValueError, ""},
		{vsql.WithPageSize(16), vsql.InvalidAttributeValueError, ""},
		{vsql.WithLockTimeout(math.MaxInt64), "", "vsql: lock timeout is out of range: 9223372036854"},
		{vsql.WithIsolationLevel(sql.LevelSnapshot), "", "vsql: isolation level Snapshot is not supported"},
	} {
		err := sql.OpenDB(vsql.NewConnector(":memory:", test.option)).Ping()
		if test.sqlstate != "" {
			if state := sqlState(err); state != test.sqlstate {
				t.Errorf("got %v, want %s", err, test.sqlstate)
			}
		} else if err == nil || !strings.HasPrefix(err.Error(), test.message) {
			t.Errorf("got %v, want %s", err, test.message)
		}
	}
}
