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
	"testing"
	"time"

	goredis "github.com/redis/go-redis/v9"
)

// Flex mode sends no FT.PROFILE for a LIKE prefix (#840). Search on Flex
// refuses every TAG prefix query, so no prefix is pushed down and the profile
// could only fail. Default mode still profiles each prefix once per statement.
// The server is unreachable here, so default mode's profile fails too and the
// prefix counts as incomplete in both modes.
func TestFlexTagPrefixNotProfiled(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		flex     bool
		commands int64
	}{{false, 1}, {true, 0}} {
		client := goredis.NewClient(&goredis.Options{Addr: "localhost:1", MaxRetries: -1, DialTimeout: 100 * time.Millisecond})
		hook := &commandCountHook{}
		client.AddHook(hook)
		e := &executor{store: &store{client: client, flex: c.flex}}
		meta := &tableMeta{Schema: defaultSchema, Name: "t"}
		for range 2 { // the second call is answered from the statement's cache
			if e.prefixComplete(ctx, meta, "@s:{ab*}") {
				t.Errorf("flex=%v: a prefix without a profile counted as complete", c.flex)
			}
		}
		// A snapshot overlay doesn't read its segments' members either.
		overlay := &tableMeta{Schema: defaultSchema, Name: "t", SnapshotOverlay: true}
		if c.flex && e.prefixComplete(ctx, overlay, "@s:{ab*}") {
			t.Error("Flex mode counted an overlay's prefix as complete")
		}
		if err := client.Close(); err != nil {
			t.Fatal(err)
		}
		if got := hook.n.Load(); got != c.commands {
			t.Errorf("flex=%v: %d commands, want %d", c.flex, got, c.commands)
		}
	}
}
