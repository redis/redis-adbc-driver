// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"os"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
)

func TestLivePointReadRechecksReRegisteredIndex(t *testing.T) {
	h, raw, _ := newSnapshotHarnessOptions(t, true, false, map[string]string{
		OptionStringFlex: "false", OptionStringLiveTables: "true",
	})
	const prefix = "point-re-registration:"
	if err := raw.HSet(h.ctx, prefix+"1", "n", "1").Err(); err != nil {
		t.Fatal(err)
	}
	opts := map[string]string{adbc.OptionKeyURI: os.Getenv("REDIS_SNAPSHOT_URI"), OptionStringFlex: "false"}
	register := func() *LiveHashRegistration {
		return registerLive(t, h, h.ctx, opts, HashAdoptOptions{Prefix: prefix, Table: "point_live", Apply: true})
	}
	first := register()
	const query = "SELECT n FROM redis_live.point_live WHERE __key='point-re-registration:1'"
	h.expectRows(query, "1")
	h.exec("DROP TABLE redis_live.point_live")
	h.expectError(query, "does not exist")
	if err := raw.HSet(h.ctx, prefix+"1", "n", "2").Err(); err != nil {
		t.Fatal(err)
	}
	next := register()
	if first.Index == next.Index {
		t.Fatal("re-registration reused the prior index")
	}
	h.expectRows(query, "2")
	h.expectRows(query, "2")
	if err := raw.Do(h.ctx, "FT.DROPINDEX", next.Index).Err(); err != nil {
		t.Fatal(err)
	}
	h.expectError(query, "live table index is unavailable")
}
