// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

// expectReservedSchemaName checks PostgreSQL's refusal of a schema name with
// the reserved pg_ prefix: SQLSTATE 42939 (reserved_name), ADBC
// InvalidArgument, and its message and detail.
func expectReservedSchemaName(t *testing.T, err error, what, name string) {
	t.Helper()
	var ae adbc.Error
	switch {
	case err == nil:
		t.Errorf("%s: succeeded; want SQLSTATE 42939", what)
	case !errors.As(err, &ae) || string(ae.SqlState[:]) != "42939" || ae.Code != adbc.StatusInvalidArgument:
		t.Errorf("%s: %v (SQLSTATE %q, status %v); want SQLSTATE 42939 and InvalidArgument", what, err, sqlState(err), ae.Code)
	case !strings.Contains(err.Error(), fmt.Sprintf("unacceptable schema name %q", name)) ||
		!strings.Contains(err.Error(), `the prefix "pg_" is reserved for system schemas`):
		t.Errorf("%s: %v; want PostgreSQL's reserved schema name message for %q", what, err, name)
	}
}

// CREATE SCHEMA refuses the pg_ prefix before it sends a command, with or
// without IF NOT EXISTS, in every catalog; live schema names share the rule.
// The prefix test is case-sensitive, as in PostgreSQL.
func TestNewSchemaNamesRefusePgPrefix(t *testing.T) {
	counter := &commandCountHook{}
	client := goredis.NewClient(&goredis.Options{Addr: "127.0.0.1:1", MaxRetries: -1, DialTimeout: 100 * time.Millisecond})
	client.AddHook(counter)
	t.Cleanup(func() { _ = client.Close() })
	s := &store{client: client}
	for _, name := range []string{"pg_x", "pg_temp_x", "pg_", "pg_catalog", "pg_temp", "pg_temp_7"} {
		for _, schema := range []string{name, catalogSchema("analytics", name)} {
			for _, ifNotExists := range []bool{false, true} {
				err := s.createSchema(context.Background(), schema, ifNotExists)
				expectReservedSchemaName(t, err, fmt.Sprintf("createSchema(%q, ifNotExists=%v)", schema, ifNotExists), name)
			}
		}
		expectReservedSchemaName(t, validLiveSchemaName(name), fmt.Sprintf("validLiveSchemaName(%q)", name), name)
	}
	if n := counter.n.Load(); n != 0 {
		t.Errorf("reserved schema names sent %d Redis commands; want none", n)
	}
	for _, name := range []string{"PG_x", "Pg_x", "pgx", "xpg_"} {
		if err := validLiveSchemaName(name); err != nil {
			t.Errorf("validLiveSchemaName(%q) = %v; the reserved prefix is lower-case pg_ only", name, err)
		}
	}
}
