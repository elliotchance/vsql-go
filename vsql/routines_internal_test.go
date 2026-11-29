package vsql

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"testing"
	"unsafe"
)

// TestRoutineHandles calls the VSQL routines that can't fail while a Go
// function runs with an invalid handle.
func TestRoutineHandles(t *testing.T) {
	var v int64
	if _, err := routineHandle(0).getArgument(1, typeBigint, unsafe.Pointer(&v), 0); err != errRoutineFailed {
		t.Errorf("getArgument: %v", err)
	}
	if _, err := routineHandle(0).describeArgument(1); err != errRoutineFailed {
		t.Errorf("describeArgument: %v", err)
	}
	if err := routineHandle(0).addRow(); err != errRoutineFailed {
		t.Errorf("addRow: %v", err)
	}
	if err := routineHandle(0).endTable(); err != errRoutineFailed {
		t.Errorf("endTable: %v", err)
	}
}

// TestRoutineFaults makes the VSQL routines fail while a Go function runs,
// which is the error of the statement.
func TestRoutineFaults(t *testing.T) {
	c := NewConnector(":memory:")
	c.CreateFunction("CREATE FUNCTION echo(n INTEGER) RETURNS INTEGER LANGUAGE C NO SQL EXTERNAL", func(args []driver.Value) (driver.Value, error) {
		return args[0], nil
	})
	c.CreateVirtualTable("CREATE VIRTUAL TABLE numbers (n INTEGER)", func(batch int) ([][]driver.Value, bool, error) {
		return [][]driver.Value{{1}}, true, nil
	})
	db := sql.OpenDB(c)
	db.SetMaxOpenConns(1)
	defer db.Close()

	// A NULL INTEGER argument.
	var n sql.NullInt64
	if err := db.QueryRow("VALUES echo(CAST(NULL AS INTEGER))").Scan(&n); err != nil || n.Valid {
		t.Errorf("got %v, %v", n, err)
	}

	for name, inject := range map[string]func(t *testing.T){
		"getArgument": func(t *testing.T) {
			fail(t, &getArgument, func(routineHandle, int, int, unsafe.Pointer, int) (int, error) {
				// libvsql has no error for the call, so it's 38000.
				return 0, errRoutineFailed
			})
		},
		"describeArgument": func(t *testing.T) {
			fail(t, &describeArgument, func(routineHandle, int) (int, error) { return 0, errRoutineFailed })
		},
		"addRow": func(t *testing.T) {
			fail(t, &addRow, func(routineHandle) error { return errRoutineFailed })
		},
	} {
		t.Run(name, func(t *testing.T) {
			inject(t)
			query := "VALUES echo(1)"
			if name == "addRow" {
				query = "SELECT * FROM numbers"
			}
			_, err := db.Exec(query)
			var e *Error
			if !errors.As(err, &e) || e.SQLState != ExternalRoutineError {
				t.Errorf("got %v", err)
			}
		})
	}
}

// TestColumnTypeFaults registers a virtual table when its column types can't
// be found, so its values are sent as their own types.
func TestColumnTypeFaults(t *testing.T) {
	for name, inject := range map[string]func(t *testing.T){
		"numResultCols": func(t *testing.T) {
			fail(t, &numResultCols, func(stmtHandle) (int, error) { return 0, errFault })
		},
		"describeCol": func(t *testing.T) {
			fail(t, &describeCol, func(stmtHandle, int) (column, error) { return column{}, errFault })
		},
	} {
		t.Run(name, func(t *testing.T) {
			inject(t)
			c := open(t)
			table := &virtualTable{createTable: "CREATE VIRTUAL TABLE numbers (n INTEGER)"}
			if err := c.register(nil, []*virtualTable{table}); err != nil {
				t.Fatal(err)
			}
			if got := c.columnTypes(table.createTable); got != nil {
				t.Errorf("got %v", got)
			}
		})
	}
}

// TestRoutinesFault registers a function when the routines can't be found, so
// its result is sent as its own type.
func TestRoutinesFault(t *testing.T) {
	fail(t, &numResultCols, func(stmtHandle) (int, error) { return 0, errFault })
	c := open(t)
	if got := c.routines(); got != nil {
		t.Errorf("got %v", got)
	}
	f := &function{createFunction: "CREATE FUNCTION f(n INTEGER) RETURNS INTEGER LANGUAGE C NO SQL EXTERNAL"}
	if err := c.register([]*function{f}, nil); err != nil {
		t.Fatal(err)
	}
}
