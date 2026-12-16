// Copyright (c) 2026 ADBC Drivers Contributors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//         http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package redis

import (
	"context"
	"errors"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow/memory"
)

// Flex mode's refusals carry SQLSTATE 0A000 (feature_not_supported) with
// NotImplemented, like the driver's other unsupported features (#839).
func TestFlexRefusalSQLState(t *testing.T) {
	err := flexUnsupported("ALTER TABLE")
	var ae adbc.Error
	if !errors.As(err, &ae) || ae.Code != adbc.StatusNotImplemented ||
		string(ae.SqlState[:]) != "0A000" || ae.Msg != "[redis] Flex mode does not support ALTER TABLE" {
		t.Fatalf("flexUnsupported: %#v", err)
	}
	// The statement and connection exits keep the SQLSTATE.
	for name, wrapped := range map[string]error{
		"invalidArg":       invalidArg(err),
		"wrapErr":          wrapErr(adbc.StatusIO, err, "ALTER"),
		"wrapErr unprefix": wrapErr(adbc.StatusInvalidArgument, err, ""),
		"wrapRedis":        wrapRedis(err, "ALTER"),
		"errors.Join":      errors.Join(errors.New("context"), err),
	} {
		if !isFlexRefusal(wrapped, "ALTER TABLE") {
			t.Errorf("%s: %v, SQLSTATE %q", name, wrapped, sqlState(wrapped))
		}
	}

	// A refusal of a database option before any Redis connection: Open with
	// adbc.redis.flex=true refuses managed foreign indexes at once.
	ctx := context.Background()
	db, err := NewDriver(memory.DefaultAllocator).NewDatabaseWithContext(ctx, managedTestDatabaseOptions(map[string]string{
		adbc.OptionKeyURI:          "redis://default:unused@localhost:1/0",
		OptionStringFlex:           "true",
		OptionStringForeignIndexes: "true",
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(ctx)
	conn, err := db.Open(ctx)
	if err == nil {
		conn.Close(ctx)
		t.Fatal("Flex mode opened a connection with managed foreign indexes")
	}
	if !isFlexRefusal(err, "foreign_indexes") {
		t.Fatalf("Open: %v, SQLSTATE %q", err, sqlState(err))
	}
	// Live tables are no longer refused in Flex mode.
	if err := (&databaseImpl{liveTables: true}).flexRefusals(true); err != nil {
		t.Fatalf("Flex mode refuses live tables: %v", err)
	}
}
