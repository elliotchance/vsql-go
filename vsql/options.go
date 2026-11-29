package vsql

import (
	"database/sql"
	"fmt"
	"math"
	"time"
)

// Option is a connection option of a Connector, which is set on each
// connection that it opens (see NewConnector):
//
//	c := vsql.NewConnector("test.vsql",
//		vsql.WithLockTimeout(time.Second),
//		vsql.WithCacheSize(10000))
//	db := sql.OpenDB(c)
//
// An option that isn't valid (such as a negative timeout) is the error of
// opening each connection.
type Option func(*Connector)

// connectAttr is a connection attribute, which is set before SQLConnect.
type connectAttr struct {
	attribute int
	value     int32
}

// attr is an option for a connection attribute. The value of each is an
// SQLINTEGER, so a value that doesn't fit is an error.
func attr(name string, attribute int, value int64) Option {
	return func(c *Connector) {
		if value < math.MinInt32 || value > math.MaxInt32 {
			c.err = fmt.Errorf("vsql: %s is out of range: %d", name, value)
			return
		}
		c.attrs = append(c.attrs, connectAttr{attribute, int32(value)})
	}
}

// WithLockTimeout is how long a SERIALIZABLE transaction (including a
// statement outside of a transaction) waits for another connection's
// SERIALIZABLE transaction to finish, before it fails with a
// SerializationFailureError (40001). It's in milliseconds, and 0 doesn't wait.
// The default is 5 seconds.
func WithLockTimeout(timeout time.Duration) Option {
	return attr("lock timeout", attrLockTimeout, timeout.Milliseconds())
}

// WithCreateIndexTimeout is how long CREATE INDEX waits for the transactions
// that changed the table to finish, before it fails with 55P03. It's in
// milliseconds. The default is 60 seconds.
func WithCreateIndexTimeout(timeout time.Duration) Option {
	return attr("create index timeout", attrCreateIndexTimeout, timeout.Milliseconds())
}

// isolationLevels are the isolation levels that vsql supports.
// sql.LevelDefault is SERIALIZABLE, unless the connector has
// WithIsolationLevel.
var isolationLevels = map[sql.IsolationLevel]int{
	sql.LevelDefault:         transactionSerializable,
	sql.LevelReadUncommitted: transactionReadUncommitted,
	sql.LevelReadCommitted:   transactionReadCommitted,
	sql.LevelRepeatableRead:  transactionRepeatableRead,
	sql.LevelSerializable:    transactionSerializable,
}

// WithIsolationLevel is the isolation level of a statement outside of a
// transaction, and of a transaction that's started with sql.LevelDefault
// (which is SERIALIZABLE without this option).
//
// READ UNCOMMITTED is always READ ONLY, so it makes the connection read only
// (unless a transaction is started with another level), and connecting to a
// new database fails (https://github.com/elliotchance/vsql/issues/1947).
func WithIsolationLevel(level sql.IsolationLevel) Option {
	return func(c *Connector) {
		isolationLevel, ok := isolationLevels[level]
		if !ok {
			c.err = fmt.Errorf("vsql: isolation level %s is not supported", level)
			return
		}
		c.isolation = level
		attr("isolation level", attrIsolationLevel, int64(isolationLevel))(c)
	}
}

// WithCacheSize is the number of pages of the file that are kept in memory (0
// for none). The default is 2000.
func WithCacheSize(pages int) Option {
	return attr("cache size", attrCacheSize, int64(pages))
}

// WithPageSize is the size of a page of a new file (or ":memory:"), from 17 to
// 65535 octets. It has no effect on an existing file. The default is 4096.
func WithPageSize(octets int) Option {
	return attr("page size", attrPageSize, int64(octets))
}

// WithFullFsync syncs the file with F_FULLFSYNC on macOS (it does nothing on
// other operating systems), so that commits survive a power failure. It's
// slower, so it's off by default.
func WithFullFsync(on bool) Option {
	value := int64(0)
	if on {
		value = 1
	}

	return attr("full fsync", attrFullFsync, value)
}
