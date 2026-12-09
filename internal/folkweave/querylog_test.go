// SPDX-License-Identifier: AGPL-3.0-or-later

package folkweave

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"net/url"
	"sync"
	"testing"
)

// queryLog records every statement the store sends to SQLite, so tests can
// count the queries one request makes and look at their plans.
type queryLog struct {
	mu         sync.Mutex
	statements []loggedStatement
}

type loggedStatement struct {
	query string
	args  []driver.NamedValue
}

func (l *queryLog) add(query string, args []driver.NamedValue) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.statements = append(l.statements, loggedStatement{query: query, args: append([]driver.NamedValue(nil), args...)})
}

// take returns the statements logged since the last call and forgets them.
func (l *queryLog) take() []loggedStatement {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := l.statements
	l.statements = nil
	return out
}

type loggingConnector struct {
	dsn string
	log *queryLog
}

func (c loggingConnector) Connect(context.Context) (driver.Conn, error) {
	inner, err := registeredDriver().Open(c.dsn)
	if err != nil {
		return nil, err
	}
	return &loggingConn{Conn: inner, log: c.log}, nil
}

func (c loggingConnector) Driver() driver.Driver { return registeredDriver() }

// registeredDriver is the driver database/sql knows as "sqlite", which carries
// Folkweave's registered functions such as folkweave_lower.
func registeredDriver() driver.Driver {
	db, _ := sql.Open("sqlite", "")
	defer func() { _ = db.Close() }()
	return db.Driver()
}

type loggingConn struct {
	driver.Conn
	log *queryLog
}

func (c *loggingConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.log.add(query, args)
	return c.Conn.(driver.QueryerContext).QueryContext(ctx, query, args)
}

func (c *loggingConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	c.log.add(query, args)
	return c.Conn.(driver.ExecerContext).ExecContext(ctx, query, args)
}

func (c *loggingConn) BeginTx(ctx context.Context, options driver.TxOptions) (driver.Tx, error) {
	return c.Conn.(driver.ConnBeginTx).BeginTx(ctx, options)
}

func (c *loggingConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	c.log.add(query, nil)
	return c.Conn.(driver.ConnPrepareContext).PrepareContext(ctx, query)
}

func (c *loggingConn) ResetSession(ctx context.Context) error {
	if resetter, ok := c.Conn.(driver.SessionResetter); ok {
		return resetter.ResetSession(ctx)
	}
	return nil
}

// logQueries reopens the store's database through a statement log. Call it
// before NewApp, which keeps a handle on the database.
func logQueries(t testing.TB, s *Store) *queryLog {
	t.Helper()
	if err := s.db.Close(); err != nil {
		t.Fatal(err)
	}
	dsn := (&url.URL{Scheme: "file", Path: s.Path}).String() + "?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(FULL)"
	log := &queryLog{}
	s.db = sql.OpenDB(loggingConnector{dsn: dsn, log: log})
	s.db.SetMaxOpenConns(1)
	return log
}
