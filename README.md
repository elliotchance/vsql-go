# vsql-go

A [database/sql](https://pkg.go.dev/database/sql) driver for
[vsql](https://github.com/elliotchance/vsql), a single file or in-memory SQL
database. libvsql (the vsql library) is compiled into the package with cgo, so
there's nothing else to install.

```go
import (
	"database/sql"

	_ "github.com/elliotchance/vsql-go/vsql"
)

func main() {
	db, err := sql.Open("vsql", "test.vsql")
	if err != nil {
		panic(err)
	}
	defer db.Close()

	_, err = db.Exec("CREATE TABLE foo (x INTEGER)")
	// ...
}
```

The data source name is the path of the database file (it's created if it
doesn't exist), or `:memory:` for a database that only exists for the life of
the connection. Since each connection to `:memory:` is a different database,
use `db.SetMaxOpenConns(1)` to keep a single one.

See the [package documentation](https://pkg.go.dev/github.com/elliotchance/vsql-go/vsql)
for transactions, parameters and the Go type of each column type, and
[example/main.go](example/main.go) for a complete program:

```sh
go run ./example
```

What the driver supports beyond the basics:

- Binary strings (`BINARY`, `BINARY VARYING` and `BINARY LARGE OBJECT`) are
  `[]byte`. `CHARACTER LARGE OBJECT`, `DECFLOAT` and `INTERVAL` values are
  strings (an interval such as `'1-02'`).
- A `JSON` value is a string of its JSON text, without white space (such as
  `{"a":[1,2]}`), and the JSON null is `"null"`. A string parameter is parsed
  as JSON with `JSON(?)`.
- Transactions are `SERIALIZABLE` by default (the same as vsql), and can be
  `READ ONLY`. Savepoints are SQL statements, including
  `ROLLBACK TO SAVEPOINT`.
- A prepared statement knows how many parameters it has, and the type of each
  one, so a `[]byte` works for a binary or character parameter.
- An error is a `*vsql.Error`, with the SQLSTATE and the constraint, table or
  column of the condition:

  ```go
  var e *vsql.Error
  if errors.As(err, &e) && e.SQLState == vsql.UniqueViolationError {
  	fmt.Println(e.ConstraintName, e.TableName)
  }
  ```

- Connection options (the lock timeout, the `CREATE INDEX` timeout, the default
  isolation level, the cache size, the page size and `F_FULLFSYNC` on macOS)
  are set with a connector:

  ```go
  c := vsql.NewConnector("test.vsql",
  	vsql.WithLockTimeout(time.Second),
  	vsql.WithCacheSize(10000))
  db := sql.OpenDB(c)
  ```

- `vsql.Build()` is the version of libvsql (and how it was built).

## Custom functions

A Go function can be an SQL function, which is created with a
`CREATE FUNCTION` statement whose body is `EXTERNAL` (with `LANGUAGE C` and
`NO SQL`). It gets a value for each argument (`nil` for a NULL, unless the
function is `RETURNS NULL ON NULL INPUT`), and returns the result (`nil` for a
NULL) or an error. A `*vsql.Error` (made with `vsql.NewError`) fails the
statement with its SQLSTATE, and any other error is SQLSTATE 38000:

```go
c := vsql.NewConnector("test.vsql")

// no_pennies rounds an amount to 0.05. It's NULL for NULL, and a negative
// amount is an error.
c.CreateFunction(`CREATE FUNCTION no_pennies(amount DOUBLE PRECISION)
	RETURNS DOUBLE PRECISION LANGUAGE C NO SQL EXTERNAL`,
	func(args []driver.Value) (driver.Value, error) {
		if args[0] == nil {
			return nil, nil // NULL
		}
		amount := args[0].(float64)
		if amount < 0 {
			return nil, vsql.NewError(vsql.NumericValueOutOfRangeError, "amount is negative")
		}
		return math.Round(amount/0.05) * 0.05, nil
	})

db := sql.OpenDB(c)
rows, err := db.Query("SELECT product_name, no_pennies(price) AS total FROM products")
```

An `INTERVAL` argument is a string (such as `"1-02"` for an
`INTERVAL YEAR TO MONTH`). An `INTERVAL` result can be a string, which is its
value (`"1-2"`) or a literal (`"INTERVAL '1-2' YEAR TO MONTH"`), or a
`time.Duration` for a day-time interval:

```go
// minutes is an INTERVAL HOUR TO MINUTE, such as 1:30 for minutes(90).
c.CreateFunction(`CREATE FUNCTION minutes(n INTEGER)
	RETURNS INTERVAL HOUR TO MINUTE LANGUAGE C NO SQL EXTERNAL`,
	func(args []driver.Value) (driver.Value, error) {
		return time.Duration(args[0].(int64)) * time.Minute, nil
	})
```

## Virtual tables

A Go function can provide the rows of a virtual table each time it's read, which
is created with a `CREATE VIRTUAL TABLE` statement. It's called with batch
0, 1, 2, ... until it returns done, and each row has a value for each column
(`nil` for a NULL):

```go
c := vsql.NewConnector("test.vsql")
c.CreateVirtualTable(
	"CREATE VIRTUAL TABLE produce (name VARCHAR(50), price NUMERIC(5, 2), organic BOOLEAN, picked DATE)",
	func(batch int) ([][]driver.Value, bool, error) {
		return [][]driver.Value{
			{"Apple", "0.42", true, time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)},
			{"Banana", "0.28", false, time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC)},
			{"Avocado", "1.67", true, nil}, // picked is NULL
		}, true, nil
	})

db := sql.OpenDB(c)

// Apple 0.42 2026-11-20
// Avocado 1.67 NULL
rows, err := db.Query("SELECT name, price, picked FROM produce WHERE organic ORDER BY price")
```

## Requirements

cgo must be enabled (`CGO_ENABLED=1`, the default when building for the same
OS) with a C compiler. The first build compiles libvsql, which takes about 20
seconds, after that it's cached by Go.

macOS, Linux and Windows (each on ARM64 and x86-64) are supported.

On Linux, libvsql's garbage collector uses SIGPWR and SIGXCPU to stop threads,
so don't use `signal.Notify` with them.

## Updating vsql

`internal/amalgamation` is the libvsql C from a vsql release
(`vsql-VERSION-amalgamation.zip`). To update it to the latest release:

```sh
scripts/update-amalgamation.sh
go test ./...
```

Or give a version (`scripts/update-amalgamation.sh v1.2.3`), or a zip that has
already been downloaded. `internal/amalgamation/VSQL_VERSION` is the version of
vsql that it's from (and `vsql.Build()` is the version at runtime).

`vsql/cgo_flags.go` also has the version, and the SHA-256 of `libvsql.c` and
`libvsql.h`. Go doesn't track a file that's included from outside the
package, so that's what makes Go compile libvsql again when it changes.
