package vsql_test

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"math"
	"math/big"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/elliotchance/vsql-go/vsql"
)

// openConnector is a single connection from a connector.
func openConnector(t *testing.T, c *vsql.Connector) *sql.DB {
	t.Helper()
	db := sql.OpenDB(c)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })

	return db
}

// queryValue is the only value of a query.
func queryValue(t *testing.T, db *sql.DB, query string, args ...any) any {
	t.Helper()
	var v any
	if err := db.QueryRow(query, args...).Scan(&v); err != nil {
		t.Fatalf("%s: %v", query, err)
	}

	return v
}

// wantSQLState checks that err is an *Error with the SQLSTATE.
func wantSQLState(t *testing.T, err error, sqlstate vsql.SQLState) *vsql.Error {
	t.Helper()
	var e *vsql.Error
	if !errors.As(err, &e) || e.SQLState != sqlstate {
		t.Fatalf("got %v, want SQLSTATE %s", err, sqlstate)
	}

	return e
}

func echo(args []driver.Value) (driver.Value, error) {
	return args[0], nil
}

func TestFunction(t *testing.T) {
	c := vsql.NewConnector(":memory:")
	c.CreateFunction("CREATE FUNCTION no_pennies(amount DOUBLE PRECISION) RETURNS DOUBLE PRECISION LANGUAGE C NO SQL EXTERNAL",
		func(args []driver.Value) (driver.Value, error) {
			if args[0] == nil {
				return nil, nil
			}
			amount := args[0].(float64)
			return float64(int(amount/0.05+0.5)) * 0.05, nil
		})
	c.CreateFunction("CREATE FUNCTION add(a INTEGER, b SMALLINT) RETURNS BIGINT LANGUAGE C NO SQL EXTERNAL", func(args []driver.Value) (driver.Value, error) {
		// An int is converted like an argument of a query.
		return int(args[0].(int64) + args[1].(int64)), nil
	})
	c.CreateFunction("CREATE FUNCTION no_args() RETURNS VARCHAR(10) LANGUAGE C NO SQL EXTERNAL", func(args []driver.Value) (driver.Value, error) {
		return fmt.Sprint(len(args)), nil
	})
	c.CreateFunction(`CREATE FUNCTION types("x y" REAL, CHARACTER(3), NUMERIC(5, 2), BOOLEAN, DECFLOAT) RETURNS VARCHAR(100) LANGUAGE C NO SQL EXTERNAL`,
		func(args []driver.Value) (driver.Value, error) {
			return fmt.Sprintf("%#v", args), nil
		})
	c.CreateFunction("CREATE FUNCTION ratio(n NUMERIC(10,2)) RETURNS NUMERIC(10, 2) LANGUAGE C NO SQL EXTERNAL", func(args []driver.Value) (driver.Value, error) {
		return big.NewRat(5, 4), nil
	})
	c.CreateFunction("CREATE FUNCTION big() RETURNS BIGINT LANGUAGE C NO SQL EXTERNAL", func(args []driver.Value) (driver.Value, error) {
		return big.NewInt(123), nil
	})
	c.CreateFunction("CREATE FUNCTION echo_text(s CLOB) RETURNS CHARACTER LARGE OBJECT LANGUAGE C NO SQL EXTERNAL", echo)
	c.CreateFunction("CREATE FUNCTION echo_binary(b BLOB) RETURNS BINARY LARGE OBJECT LANGUAGE C NO SQL EXTERNAL", echo)
	c.CreateFunction("CREATE FUNCTION echo_date(d DATE) RETURNS DATE LANGUAGE C NO SQL EXTERNAL", echo)
	c.CreateFunction("CREATE FUNCTION echo_time(t TIME(6) WITHOUT TIME ZONE) RETURNS TIME(6) LANGUAGE C NO SQL EXTERNAL", echo)
	c.CreateFunction("CREATE FUNCTION echo_time_tz(t TIME WITH TIME ZONE) RETURNS TIME WITH TIME ZONE LANGUAGE C NO SQL EXTERNAL", echo)
	c.CreateFunction("CREATE FUNCTION echo_timestamp(t TIMESTAMP) RETURNS TIMESTAMP LANGUAGE C NO SQL EXTERNAL", echo)
	c.CreateFunction("CREATE FUNCTION echo_timestamp_tz(t TIMESTAMP WITH TIME ZONE) RETURNS TIMESTAMP WITH TIME ZONE LANGUAGE C NO SQL EXTERNAL", echo)
	c.CreateFunction("CREATE FUNCTION in_paris(t TIMESTAMP WITH TIME ZONE) RETURNS TIMESTAMP WITH TIME ZONE LANGUAGE C NO SQL EXTERNAL",
		func(args []driver.Value) (driver.Value, error) {
			return args[0].(time.Time).In(time.FixedZone("", 3600)), nil
		})
	c.CreateFunction("CREATE FUNCTION as_date(t TIMESTAMP WITH TIME ZONE) RETURNS DATE LANGUAGE C NO SQL EXTERNAL", func(args []driver.Value) (driver.Value, error) {
		// The date in the value's own location.
		return args[0].(time.Time).In(time.FixedZone("", 3600)), nil
	})
	c.CreateFunction("CREATE FUNCTION as_timestamp(t TIMESTAMP WITH TIME ZONE) RETURNS TIMESTAMP LANGUAGE C NO SQL EXTERNAL", func(args []driver.Value) (driver.Value, error) {
		// The instant is kept, in UTC.
		return args[0].(time.Time).In(time.FixedZone("", 3600)), nil
	})
	c.CreateFunction("CREATE FUNCTION as_varchar(t TIMESTAMP WITH TIME ZONE) RETURNS VARCHAR(50) LANGUAGE C NO SQL EXTERNAL", echo)
	c.CreateFunction("CREATE FUNCTION echo_interval(i INTERVAL DAY TO SECOND) RETURNS INTERVAL DAY TO SECOND LANGUAGE C NO SQL EXTERNAL", echo)
	c.CreateFunction(`CREATE FUNCTION "strict"(n INTEGER) RETURNS INTEGER LANGUAGE C NO SQL RETURNS NULL ON NULL INPUT EXTERNAL`,
		func(args []driver.Value) (driver.Value, error) {
			if args[0] == nil {
				return nil, errors.New("called with NULL")
			}
			return args[0], nil
		})
	c.CreateFunction("CREATE FUNCTION to_text(b VARBINARY(10)) RETURNS VARCHAR(10) LANGUAGE C NO SQL EXTERNAL", func(args []driver.Value) (driver.Value, error) {
		// A []byte is a string for a type that isn't a binary string.
		return args[0], nil
	})
	db := openConnector(t, c)

	long := strings.Repeat("é", 300)
	longBinary := []byte(strings.Repeat("ab", 300))
	timestamp := time.Date(2026, 11, 28, 22, 30, 15, 0, time.FixedZone("", -5*3600))
	for _, test := range []struct {
		query string
		args  []any
		want  any
	}{
		{"VALUES no_pennies(1.23)", nil, 1.25},
		{"VALUES no_pennies(CAST(NULL AS DOUBLE PRECISION))", nil, nil},
		{"VALUES add(1, CAST(2 AS SMALLINT))", nil, int64(3)},
		{"VALUES no_args()", nil, "0"},
		{"VALUES types(1.5, 'abc', 1.25, TRUE, CAST('1.5' AS DECFLOAT))", nil,
			`[]driver.Value{1.5, "abc", "1.25", true, "1.5"}`},
		{"VALUES ratio(1)", nil, "1.25"},
		{"VALUES big()", nil, int64(123)},
		{"VALUES echo_text(CAST(? AS CLOB))", []any{long}, long},
		{"VALUES echo_text(CAST(? AS CLOB))", []any{""}, ""},
		{"VALUES echo_binary(CAST(? AS BLOB))", []any{longBinary}, longBinary},
		{"VALUES echo_binary(CAST(X'' AS BLOB))", nil, []byte{}},
		{"VALUES echo_binary(CAST(NULL AS BLOB))", nil, nil},
		// A large object parameter accepts any string of its kind.
		{"VALUES echo_text('abc')", nil, "abc"},
		{"VALUES echo_text(CAST(? AS VARCHAR(10)))", []any{"abc"}, "abc"},
		{"VALUES echo_binary(X'0102')", nil, []byte{1, 2}},
		{"VALUES echo_binary(CAST(? AS VARBINARY(10)))", []any{[]byte{3}}, []byte{3}},
		{"VALUES echo_date(DATE '2026-11-28')", nil, time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)},
		{"VALUES echo_time(TIME '10:20:30.5')", nil, time.Date(0, 1, 1, 10, 20, 30, 500000000, time.UTC)},
		{"VALUES echo_time_tz(TIME '10:20:30+05:30')", nil,
			time.Date(0, 1, 1, 10, 20, 30, 0, time.FixedZone("", 5*3600+30*60))},
		{"VALUES echo_timestamp(TIMESTAMP '2026-11-28 10:20:30')", nil, time.Date(2026, 11, 28, 10, 20, 30, 0, time.UTC)},
		{"VALUES echo_timestamp_tz(?)", []any{timestamp}, timestamp},
		{"VALUES in_paris(?)", []any{timestamp}, timestamp.In(time.FixedZone("", 3600))},
		{"VALUES as_date(?)", []any{timestamp}, time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)},
		{"VALUES as_timestamp(?)", []any{timestamp}, timestamp.UTC()},
		{"VALUES as_varchar(?)", []any{timestamp}, "2026-11-28 22:30:15.000000-05:00"},
		{"VALUES to_text(X'6869')", nil, "hi"},
		{"VALUES echo_interval(INTERVAL '1 02:03:04.5' DAY TO SECOND)", nil, "1 02:03:04.500000"},
		{`VALUES "strict"(1)`, nil, int64(1)},
		{`VALUES "strict"(CAST(NULL AS INTEGER))`, nil, nil},
	} {
		got := queryValue(t, db, test.query, test.args...)
		if tm, ok := got.(time.Time); ok {
			if want, ok := test.want.(time.Time); !ok || !tm.Equal(want) || tm.Format(time.RFC3339Nano) != want.Format(time.RFC3339Nano) {
				t.Errorf("%s: got %v, want %v", test.query, got, test.want)
			}
			continue
		}
		if !reflect.DeepEqual(got, test.want) {
			t.Errorf("%s: got %#v, want %#v", test.query, got, test.want)
		}
	}
}

func TestIntervalFunction(t *testing.T) {
	c := vsql.NewConnector(":memory:")
	c.CreateFunction(`CREATE FUNCTION intervals(ym INTERVAL YEAR TO MONTH, ds INTERVAL DAY(2) TO SECOND(3), h INTERVAL HOUR)
		RETURNS VARCHAR(100) LANGUAGE C NO SQL EXTERNAL`,
		func(args []driver.Value) (driver.Value, error) {
			return fmt.Sprintf("%#v", args), nil
		})
	c.CreateFunction("CREATE FUNCTION ym(which INTEGER) RETURNS INTERVAL YEAR TO MONTH LANGUAGE C NO SQL EXTERNAL",
		func(args []driver.Value) (driver.Value, error) {
			if args[0].(int64) == 1 {
				return "1-2", nil
			}
			return "INTERVAL '-3-4' YEAR TO MONTH", nil
		})
	c.CreateFunction("CREATE FUNCTION hm(minutes INTEGER) RETURNS INTERVAL HOUR TO MINUTE LANGUAGE C NO SQL EXTERNAL",
		func(args []driver.Value) (driver.Value, error) {
			return time.Duration(args[0].(int64)) * time.Minute, nil
		})
	c.CreateFunction("CREATE FUNCTION ds(seconds DOUBLE PRECISION) RETURNS INTERVAL DAY TO SECOND(1) LANGUAGE C NO SQL EXTERNAL",
		func(args []driver.Value) (driver.Value, error) {
			return time.Duration(args[0].(float64) * float64(time.Second)), nil
		})
	c.CreateFunction("CREATE FUNCTION hm_seconds() RETURNS INTERVAL HOUR TO MINUTE LANGUAGE C NO SQL EXTERNAL",
		func(args []driver.Value) (driver.Value, error) {
			return 90 * time.Second, nil
		})
	db := openConnector(t, c)

	for _, test := range []struct {
		query string
		want  any
	}{
		{"VALUES intervals(INTERVAL '1-2' YEAR TO MONTH, INTERVAL '-3 04:05:06.5' DAY TO SECOND(3), CAST(NULL AS INTERVAL HOUR))",
			`[]driver.Value{"1-02", "-3 04:05:06.500", driver.Value(nil)}`},
		{"VALUES ym(1)", "1-02"},
		{"VALUES ym(2)", "-3-04"},
		{"VALUES hm(90)", "1:30"},
		{"VALUES hm(-1500)", "-25:00"},
		{"VALUES ds(93784.5)", "1 02:03:04.5"},
	} {
		if got := queryValue(t, db, test.query); !reflect.DeepEqual(got, test.want) {
			t.Errorf("%s: got %#v, want %#v", test.query, got, test.want)
		}
	}

	// A time.Duration is in the fields of the return type, so it can't have
	// a part that's smaller than the last one.
	_, err := db.Exec("VALUES hm_seconds()")
	want := "result of HM_SECONDS: 1m30s isn't a whole number of minutes for INTERVAL HOUR TO MINUTE"
	if e := wantSQLState(t, err, vsql.ExternalRoutineError); e.Message != want {
		t.Errorf("got message %q, want %q", e.Message, want)
	}
}

func TestFunctionErrors(t *testing.T) {
	c := vsql.NewConnector(":memory:")
	c.CreateFunction("CREATE FUNCTION fails() RETURNS INTEGER LANGUAGE C NO SQL EXTERNAL", func(args []driver.Value) (driver.Value, error) {
		return nil, errors.New("it failed")
	})
	c.CreateFunction("CREATE FUNCTION out_of_range() RETURNS INTEGER LANGUAGE C NO SQL EXTERNAL", func(args []driver.Value) (driver.Value, error) {
		return nil, fmt.Errorf("wrapped: %w", vsql.NewError(vsql.NumericValueOutOfRangeError, "too big"))
	})
	c.CreateFunction("CREATE FUNCTION warning() RETURNS INTEGER LANGUAGE C NO SQL EXTERNAL", func(args []driver.Value) (driver.Value, error) {
		return nil, vsql.NewError("01000", "a warning isn't an error")
	})
	c.CreateFunction("CREATE FUNCTION panics() RETURNS INTEGER LANGUAGE C NO SQL EXTERNAL", func(args []driver.Value) (driver.Value, error) {
		panic("oops")
	})
	c.CreateFunction("CREATE FUNCTION not_an_integer() RETURNS INTEGER LANGUAGE C NO SQL EXTERNAL", func(args []driver.Value) (driver.Value, error) {
		return "abc", nil
	})
	c.CreateFunction("CREATE FUNCTION unsupported() RETURNS INTEGER LANGUAGE C NO SQL EXTERNAL", func(args []driver.Value) (driver.Value, error) {
		return struct{}{}, nil
	})
	// It has a parameter because of https://github.com/elliotchance/vsql/issues/1938.
	c.CreateFunction("CREATE FUNCTION not_decimal(x INTEGER) RETURNS NUMERIC(5, 2) LANGUAGE C NO SQL EXTERNAL", func(args []driver.Value) (driver.Value, error) {
		return big.NewRat(1, 3), nil
	})
	c.CreateFunction("CREATE FUNCTION not_a_number() RETURNS DOUBLE PRECISION LANGUAGE C NO SQL EXTERNAL", func(args []driver.Value) (driver.Value, error) {
		return math.NaN(), nil
	})
	c.CreateFunction("CREATE FUNCTION infinity() RETURNS DOUBLE PRECISION LANGUAGE C NO SQL EXTERNAL", func(args []driver.Value) (driver.Value, error) {
		return math.Inf(-1), nil
	})
	db := openConnector(t, c)

	for _, test := range []struct {
		query    string
		sqlstate vsql.SQLState
		message  string
	}{
		{"VALUES fails()", vsql.ExternalRoutineError, "it failed"},
		{"VALUES out_of_range()", vsql.NumericValueOutOfRangeError, "too big"},
		{"VALUES warning()", vsql.InvalidAttributeValueError, "invalid attribute value"},
		{"VALUES panics()", vsql.ExternalRoutineError, "panic: oops"},
		{"VALUES not_an_integer()", vsql.InvalidCharacterValueForCastError, "invalid character value for cast"},
		{"VALUES unsupported()", vsql.ExternalRoutineError,
			"result of UNSUPPORTED: unsupported type struct {}, a struct"},
		{"VALUES not_decimal(1)", vsql.ExternalRoutineError,
			"result of NOT_DECIMAL: *big.Rat isn't a finite decimal"},
		// NaN and infinity can't be SQL values.
		{"VALUES not_a_number()", vsql.NumericValueOutOfRangeError, "numeric value out of range"},
		{"VALUES infinity()", vsql.NumericValueOutOfRangeError, "numeric value out of range"},
	} {
		_, err := db.Exec(test.query)
		if e := wantSQLState(t, err, test.sqlstate); e.Message != test.message {
			t.Errorf("%s: got message %q, want %q", test.query, e.Message, test.message)
		}
	}

	// The connection still works.
	if got := queryValue(t, db, "VALUES 1"); got != int64(1) {
		t.Errorf("got %v", got)
	}
}

func TestCreateErrors(t *testing.T) {
	for _, test := range []struct {
		register func(c *vsql.Connector)
		sqlstate vsql.SQLState
	}{
		{func(c *vsql.Connector) {
			c.CreateFunction("CREATE FUNCTION no_parameters RETURNS INTEGER LANGUAGE C NO SQL EXTERNAL", echo)
		}, vsql.SyntaxError},
		{func(c *vsql.Connector) {
			c.CreateFunction("CREATE FUNCTION no_language(x INTEGER) RETURNS INTEGER NO SQL EXTERNAL", echo)
		}, vsql.SyntaxError},
		{func(c *vsql.Connector) {
			c.CreateFunction("CREATE FUNCTION no_sql(x INTEGER) RETURNS INTEGER LANGUAGE C EXTERNAL", echo)
		}, vsql.SyntaxError},
		{func(c *vsql.Connector) {
			c.CreateFunction("CREATE FUNCTION reader(x INTEGER) RETURNS INTEGER LANGUAGE C READS SQL DATA EXTERNAL", echo)
		}, vsql.FeatureNotSupportedError},
		{func(c *vsql.Connector) {
			c.CreateFunction("no_pennies(amount DOUBLE PRECISION) DOUBLE PRECISION", echo)
		}, vsql.SyntaxError},
		{func(c *vsql.Connector) {
			c.CreateFunction("CREATE FUNCTION twice(INTEGER) RETURNS INTEGER LANGUAGE C NO SQL EXTERNAL", echo)
			c.CreateFunction("CREATE FUNCTION twice(x INTEGER) RETURNS BIGINT LANGUAGE C NO SQL EXTERNAL", echo)
		}, vsql.DuplicateFunctionError},
		{func(c *vsql.Connector) { c.CreateVirtualTable("CREATE VIRTUAL TABLE", nil) }, vsql.SyntaxError},
		{func(c *vsql.Connector) { c.CreateVirtualTable("CREATE TABLE t (n INTEGER)", nil) }, vsql.SyntaxError},
	} {
		c := vsql.NewConnector(":memory:")
		test.register(c)
		err := sql.OpenDB(c).Ping()
		wantSQLState(t, err, test.sqlstate)
	}
}

// numbers is a virtual table of the numbers from 1 to n, in batches of 2.
func numbers(n int) vsql.VirtualTable {
	return func(batch int) ([][]driver.Value, bool, error) {
		var rows [][]driver.Value
		for i := batch*2 + 1; i <= min(batch*2+2, n); i++ {
			rows = append(rows, []driver.Value{i, fmt.Sprintf("n%d", i)})
		}
		return rows, batch*2+2 >= n, nil
	}
}

func TestVirtualTable(t *testing.T) {
	c := vsql.NewConnector(":memory:")
	c.CreateVirtualTable("CREATE VIRTUAL TABLE numbers (n INTEGER, word VARCHAR(10))", numbers(5))
	c.CreateVirtualTable("create virtual table nothing(n integer)", func(batch int) ([][]driver.Value, bool, error) {
		return nil, true, nil
	})
	timestamp := time.Date(2026, 11, 28, 22, 30, 15, 0, time.FixedZone("", -5*3600))
	c.CreateVirtualTable(`CREATE VIRTUAL TABLE "Types" (d DATE, ts TIMESTAMP, b VARBINARY(5), s VARCHAR(5), missing INTEGER)`,
		func(batch int) ([][]driver.Value, bool, error) {
			return [][]driver.Value{{timestamp, timestamp, []byte("ab"), []byte("cd")}, {nil}}, true, nil
		})
	// The name of the table isn't found (since the statement doesn't start
	// with CREATE VIRTUAL TABLE), so the values are sent as their own types.
	c.CreateVirtualTable("/* comment */ CREATE VIRTUAL TABLE no_name (ts TIMESTAMP WITH TIME ZONE)",
		func(batch int) ([][]driver.Value, bool, error) {
			return [][]driver.Value{{timestamp}}, true, nil
		})
	// The name that's found isn't valid in a query.
	c.CreateVirtualTable("CREATE VIRTUAL TABLE bad_name /* ( */ (ts TIMESTAMP WITH TIME ZONE)",
		func(batch int) ([][]driver.Value, bool, error) {
			return [][]driver.Value{{timestamp}}, true, nil
		})
	db := openConnector(t, c)

	rows, err := db.Query("SELECT n, word FROM numbers")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for rows.Next() {
		var n int
		var word string
		if err := rows.Scan(&n, &word); err != nil {
			t.Fatal(err)
		}
		got = append(got, fmt.Sprintf("%d %s", n, word))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if want := []string{"1 n1", "2 n2", "3 n3", "4 n4", "5 n5"}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}

	// The table is read again for each statement.
	if got := queryValue(t, db, "SELECT SUM(n) FROM numbers WHERE n > 2"); got != int64(12) {
		t.Errorf("got %v", got)
	}
	if got := queryValue(t, db, "SELECT COUNT(*) FROM nothing"); got != int64(0) {
		t.Errorf("got %v", got)
	}

	var d, ts time.Time
	var b []byte
	var s, missing any
	err = db.QueryRow(`SELECT * FROM "Types" FETCH FIRST 1 ROW ONLY`).Scan(&d, &ts, &b, &s, &missing)
	if err != nil {
		t.Fatal(err)
	}
	if !d.Equal(time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)) || !ts.Equal(timestamp) ||
		string(b) != "ab" || s != "cd" || missing != nil {
		t.Errorf("got %v, %v, %q, %v, %v", d, ts, b, s, missing)
	}
	if got := queryValue(t, db, `SELECT COUNT(*) FROM "Types" WHERE d IS NULL`); got != int64(1) {
		t.Errorf("got %v", got)
	}
	for _, table := range []string{"no_name", "bad_name"} {
		if got := queryValue(t, db, "SELECT * FROM "+table).(time.Time); !got.Equal(timestamp) {
			t.Errorf("%s: got %v", table, got)
		}
	}
}

func TestVirtualTableErrors(t *testing.T) {
	c := vsql.NewConnector(":memory:")
	c.CreateVirtualTable("CREATE VIRTUAL TABLE fails (n INTEGER)", func(batch int) ([][]driver.Value, bool, error) {
		if batch == 1 {
			return nil, false, vsql.NewError(vsql.NumericValueOutOfRangeError, "batch 1")
		}
		return [][]driver.Value{{1}}, false, nil
	})
	c.CreateVirtualTable("CREATE VIRTUAL TABLE panics (n INTEGER)", func(batch int) ([][]driver.Value, bool, error) {
		panic("oops")
	})
	c.CreateVirtualTable("CREATE VIRTUAL TABLE too_many (n INTEGER)", func(batch int) ([][]driver.Value, bool, error) {
		return [][]driver.Value{{1, 2}}, true, nil
	})
	c.CreateVirtualTable("CREATE VIRTUAL TABLE not_an_integer (n INTEGER)", func(batch int) ([][]driver.Value, bool, error) {
		return [][]driver.Value{{"abc"}}, true, nil
	})
	c.CreateVirtualTable("CREATE VIRTUAL TABLE unsupported (n INTEGER)", func(batch int) ([][]driver.Value, bool, error) {
		return [][]driver.Value{{struct{}{}}}, true, nil
	})
	db := openConnector(t, c)

	for _, test := range []struct {
		table    string
		sqlstate vsql.SQLState
		message  string
	}{
		{"fails", vsql.NumericValueOutOfRangeError, "batch 1"},
		{"panics", vsql.ExternalRoutineError, "panic: oops"},
		{"too_many", vsql.InvalidDescriptorIndexError, ""},
		{"not_an_integer", vsql.InvalidCharacterValueForCastError, ""},
		{"unsupported", vsql.ExternalRoutineError, "column 1: unsupported type struct {}, a struct"},
	} {
		_, err := db.Exec("SELECT * FROM " + test.table)
		if e := wantSQLState(t, err, test.sqlstate); test.message != "" && e.Message != test.message {
			t.Errorf("%s: got message %q, want %q", test.table, e.Message, test.message)
		}
	}
}

// TestRoutinesConcurrently calls a function and reads a virtual table from
// many connections at the same time.
func TestRoutinesConcurrently(t *testing.T) {
	c := vsql.NewConnector(filepath.Join(t.TempDir(), "test.vsql"))
	c.CreateFunction("CREATE FUNCTION twice(n BIGINT) RETURNS BIGINT LANGUAGE C NO SQL EXTERNAL", func(args []driver.Value) (driver.Value, error) {
		return args[0].(int64) * 2, nil
	})
	c.CreateVirtualTable("CREATE VIRTUAL TABLE numbers (n INTEGER, word VARCHAR(10))", numbers(100))
	db := sql.OpenDB(c)
	defer db.Close()

	// The first connection creates the file, since connections that create it
	// at the same time fail (https://github.com/elliotchance/vsql/issues/1939).
	if err := db.Ping(); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 20 {
				var sum int64
				if err := db.QueryRow("SELECT SUM(twice(n)) FROM numbers").Scan(&sum); err != nil {
					errs <- err
					return
				}
				if sum != 10100 {
					errs <- fmt.Errorf("got %d", sum)
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}
