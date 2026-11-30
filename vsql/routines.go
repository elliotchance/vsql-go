package vsql

import (
	"context"
	"database/sql/driver"
	"fmt"
	"math/big"
	"regexp"
	"runtime/cgo"
	"time"
)

// Function is the Go function of an SQL function (see
// Connector.CreateFunction). args has a value for each parameter, which is
// the Go value of a column of the parameter's type (see "Columns" in the
// package documentation), or nil for a NULL.
//
// The value it returns is cast to the return type, in the same way as a
// parameter (see "Parameters" in the package documentation), and nil is a
// NULL. Any type that database/sql accepts as an argument can be returned,
// such as an int or a driver.Valuer. If it returns an error, the statement
// fails with it (see Connector.CreateFunction).
//
// An INTERVAL argument is a string, such as "1-02" for an INTERVAL YEAR TO
// MONTH. An INTERVAL result can be a string, which is its value (such as
// "1-2") or a literal (such as "INTERVAL '1-2' YEAR TO MONTH"), or a
// time.Duration for a day-time interval, in the fields of the return type
// (such as "1:30" for 90 minutes as an INTERVAL HOUR TO MINUTE).
type Function func(args []driver.Value) (driver.Value, error)

// VirtualTable provides the rows of a virtual table (see
// Connector.CreateVirtualTable). Each time the table is read, it's called
// with batch 0, 1, 2, ... until it returns done, so the rows can be provided
// in batches without keeping any state between the calls (all of the rows can
// be returned in batch 0, along with done).
//
// Each row has a value for each column, in order, which is cast to the type of
// the column in the same way as a parameter (see "Parameters" in the package
// documentation). nil is a NULL, and so is a column that the row has no value
// for. If it returns an error, the statement that reads the table fails with
// it (see Connector.CreateFunction).
type VirtualTable func(batch int) (rows [][]driver.Value, done bool, err error)

// CreateFunction creates an SQL function on each connection that the
// connector opens after this. createFunction is a CREATE FUNCTION statement
// whose body is EXTERNAL, which must have LANGUAGE C (the C function is the
// driver's, which calls fn) and NO SQL, such as:
//
//	c := vsql.NewConnector("test.vsql")
//	c.CreateFunction(`CREATE FUNCTION no_pennies(amount DOUBLE PRECISION)
//		RETURNS DOUBLE PRECISION LANGUAGE C NO SQL EXTERNAL`,
//		func(args []driver.Value) (driver.Value, error) {
//			if args[0] == nil {
//				return nil, nil // NULL
//			}
//			amount := args[0].(float64)
//			if amount < 0 {
//				return nil, vsql.NewError(vsql.NumericValueOutOfRangeError, "amount is negative")
//			}
//			return math.Round(amount/0.05) * 0.05, nil
//		})
//	db := sql.OpenDB(c)
//
// The function can then be used in SQL, such as
// "SELECT product_name, no_pennies(price) AS total FROM products". It's
// called each time the SQL function is called, even when an argument is NULL,
// unless the function is RETURNS NULL ON NULL INPUT (then the result is NULL
// without calling it). If it returns an *Error, the statement fails with its
// SQLSTATE and message (the SQLSTATE must be an exception condition), and any
// other error is an ExternalRoutineError (38000) with the error's message. A
// panic is recovered as an error.
//
// It's called while the statement that called it is running, on the
// connection's goroutine, so it must not use the database. It can be called
// by many connections at the same time.
//
// A statement that isn't valid (42601), one that isn't supported (0A000, such
// as another LANGUAGE), or a function with the same name and parameter types
// as one that already exists (42723), is the error of opening each
// connection. See https://vsql.readthedocs.io/en/latest/libvsql.h.html#custom-functions
// for the characteristics that it can have.
func (c *Connector) CreateFunction(createFunction string, fn Function) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.functions = append(c.functions, &function{createFunction: createFunction, fn: fn})
}

// CreateVirtualTable creates a virtual table on each connection that the
// connector opens after this. createVirtualTable is a CREATE VIRTUAL TABLE
// statement, which only has the name of the table and the name and type of
// each column:
//
//	c := vsql.NewConnector("test.vsql")
//	c.CreateVirtualTable(
//		"CREATE VIRTUAL TABLE produce (name VARCHAR(50), price NUMERIC(5, 2), organic BOOLEAN, picked DATE)",
//		func(batch int) ([][]driver.Value, bool, error) {
//			return [][]driver.Value{
//				{"Apple", "0.42", true, time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)},
//				{"Banana", "0.28", false, time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC)},
//				{"Avocado", "1.67", true, nil}, // picked is NULL
//			}, true, nil
//		})
//	db := sql.OpenDB(c)
//
// Then "SELECT * FROM produce" calls it for the rows. Like a Function, it's
// called while the statement that reads the table is running, so it must not
// use the database, and an error is the error of that statement.
//
// Anything else (42601, including a CREATE TABLE, a constraint or a DEFAULT),
// a table that already exists (42P07), or a table in INFORMATION_SCHEMA
// (42501) is the error of opening each connection.
func (c *Connector) CreateVirtualTable(createVirtualTable string, fn VirtualTable) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.tables = append(c.tables, &virtualTable{createTable: createVirtualTable, fn: fn})
}

// function is a registered Function. name and result are its name and return
// type (0 for a type that's not known), which are found when it's created on
// a connection.
type function struct {
	createFunction string
	fn             Function
	name           string
	result         int
}

// virtualTable is a registered VirtualTable. columns are the types of its
// columns, which are found when it's created on a connection.
type virtualTable struct {
	createTable string
	fn          VirtualTable
	columns     []int
}

// register creates the functions and virtual tables on a new connection. Each
// has a cgo.Handle for as long as the connection is open, which is its
// UserData.
func (c *conn) register(functions []*function, tables []*virtualTable) error {
	var routines map[string]routine
	if len(functions) > 0 {
		routines = c.routines()
	}
	for _, f := range functions {
		f := &function{createFunction: f.createFunction, fn: f.fn}
		h := cgo.NewHandle(f)
		c.handles = append(c.handles, h)
		if err := c.dbc.createFunction(f.createFunction, h); err != nil {
			return err
		}

		// The function is the routine that wasn't there before.
		after := c.routines()
		if len(after) == len(routines)+1 {
			for specificName, r := range after {
				if _, ok := routines[specificName]; !ok {
					f.name, f.result = r.name, r.dataType
				}
			}
		}
		routines = after
	}

	for _, t := range tables {
		t := &virtualTable{createTable: t.createTable, fn: t.fn}
		h := cgo.NewHandle(t)
		c.handles = append(c.handles, h)
		if err := c.dbc.createVirtualTable(t.createTable, h); err != nil {
			return err
		}
		t.columns = c.columnTypes(t.createTable)
	}

	return nil
}

// routine is a function in INFORMATION_SCHEMA.ROUTINES.
type routine struct {
	name     string
	dataType int
}

// routines are the functions on the connection, by their specific names. The
// return type of a function isn't known while it's being called (unlike the
// type of each parameter, see VSQLDescribeArgument), so it's found here when
// the function is created. It's nil if they can't be found.
func (c *conn) routines() map[string]routine {
	r, err := c.QueryContext(context.Background(),
		"SELECT SPECIFIC_NAME, ROUTINE_NAME, DATA_TYPE, INTERVAL_TYPE FROM INFORMATION_SCHEMA.ROUTINES", nil)
	if err != nil {
		return nil
	}
	defer r.Close()

	routines := map[string]routine{}
	row := make([]driver.Value, 4)
	for r.Next(row) == nil {
		// An interval's DATA_TYPE is only "INTERVAL", and its fields (such as
		// "HOUR TO MINUTE") are the INTERVAL_TYPE.
		dataType := row[2].(string)
		if fields, ok := row[3].(string); ok {
			dataType += " " + fields
		}
		routines[row[0].(string)] = routine{name: row[1].(string), dataType: dataTypes[dataType]}
	}

	return routines
}

// dataTypes are the types of the names in INFORMATION_SCHEMA (DATA_TYPE, and
// the INTERVAL_TYPE of an interval, such as "INTERVAL HOUR TO MINUTE").
var dataTypes = func() map[string]int {
	types := map[string]int{}
	for dataType, name := range typeNames {
		if dataType != typeFloat {
			types[name] = dataType
		}
	}
	return types
}()

// createTableName finds the name of the table in a CREATE VIRTUAL TABLE
// statement, which is everything up to the first parenthesis that isn't
// quoted.
var createTableName = regexp.MustCompile(`(?is)^\s*CREATE\s+VIRTUAL\s+TABLE\s+((?:"[^"]*"|[^"(])+)\(`)

// columnTypes are the types of the columns of a table that was just created,
// from preparing a query of it. A value is sent as its own type for a column
// whose type isn't known (see toParam), such as when the name of the table
// can't be found.
func (c *conn) columnTypes(createTable string) []int {
	m := createTableName.FindStringSubmatch(createTable)
	if m == nil {
		return nil
	}

	h, err := c.prepare("SELECT * FROM " + m[1])
	if err != nil {
		return nil
	}
	defer h.free()

	n, err := numResultCols(h)
	if err != nil {
		return nil
	}
	types := make([]int, n)
	for i := range types {
		col, err := describeCol(h, i+1)
		if err != nil {
			return nil
		}
		types[i] = col.dataType
	}

	return types
}

// call runs the Go function for a call of the SQL function.
func (f *function) call(h routineHandle, argumentCount int) (err error) {
	defer recoverPanic(&err)

	args := make([]driver.Value, argumentCount)
	for i := range args {
		dataType, err := describeArgument(h, i+1)
		if err != nil {
			return err
		}
		if args[i], err = h.argument(i+1, dataType); err != nil {
			return err
		}
	}

	v, err := f.fn(args)
	if err != nil {
		return err
	}
	p, err := valueParam(v, f.result)
	if err != nil {
		return fmt.Errorf("result of %s: %w", f.name, err)
	}

	return h.set(0, p)
}

// read runs the Go function for a batch of a read of the virtual table.
func (t *virtualTable) read(h routineHandle, batch int) (err error) {
	defer recoverPanic(&err)

	rows, done, err := t.fn(batch)
	if err != nil {
		return err
	}
	for _, row := range rows {
		for i, v := range row {
			dataType := 0
			if i < len(t.columns) {
				dataType = t.columns[i]
			}
			p, err := valueParam(v, dataType)
			if err != nil {
				return fmt.Errorf("column %d: %w", i+1, err)
			}
			if err := h.set(i+1, p); err != nil {
				return err
			}
		}
		if err := addRow(h); err != nil {
			return err
		}
	}
	if done {
		return endTable(h)
	}

	return nil
}

// recoverPanic makes a panic in a Go function its error, since it can't
// unwind through libvsql.
func recoverPanic(err *error) {
	if r := recover(); r != nil {
		*err = fmt.Errorf("panic: %v", r)
	}
}

// valueParam is a value from a Go function (a result or a column) as a param
// of dataType. The types that toParam doesn't handle are converted in the same
// way as an argument of a query (such as an int, or a driver.Valuer).
func valueParam(v any, dataType int) (param, error) {
	switch v.(type) {
	case *big.Int, *big.Rat, time.Duration:
	default:
		var err error
		if v, err = driver.DefaultParameterConverter.ConvertValue(v); err != nil {
			return param{}, err
		}
	}

	// A string is cast to a datetime type directly, so it has to be in the
	// type's own format (a DATE can't have a time zone, for example).
	if t, ok := v.(time.Time); ok {
		if layout, ok := datetimeLayouts[dataType]; ok {
			return stringParam(paramTime(t, dataType).Format(layout)), nil
		}
	}

	return toParam(v, dataType)
}

// datetimeLayouts are the formats of a time.Time result or column of each
// datetime type.
var datetimeLayouts = map[int]string{
	typeDate:                  "2006-01-02",
	typeTime:                  "15:04:05.999999",
	typeTimeWithTimezone:      "15:04:05.999999-07:00",
	typeTimestamp:             "2006-01-02 15:04:05.999999",
	typeTimestampWithTimezone: "2006-01-02 15:04:05.999999-07:00",
}
