// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"testing"

	goredis "github.com/redis/go-redis/v9"
)

func TestSourceInsertTransactionRouting(t *testing.T) {
	for _, tc := range []struct {
		name string
		keys []string
		want bool
	}{
		{"empty", nil, false},
		{"single", []string{"app:{batch}:1"}, false},
		{"same_tag", []string{"app:{batch}:1", "other:{batch}:2"}, true},
		{"binary_tag", []string{"app:{" + string([]byte{0, 255}) + "}:1", "app:{" + string([]byte{0, 255}) + "}:2"}, true},
		{"different_tags", []string{"app:{one}:1", "app:{two}:2"}, false},
		{"untagged", []string{"app:1", "app:2"}, false},
		{"mixed", []string{"app:{batch}:1", "app:2"}, false},
		{"empty_first_pair", []string{"app:{}:{batch}:1", "app:{}:{batch}:2"}, false},
		{"unclosed", []string{"app:{batch:1", "app:{batch:2"}, false},
		{"nested_brace", []string{"app:{{batch}:1", "other:{{batch}:2"}, true},
		{"first_pair_only", []string{"app:{one}:{batch}:1", "app:{two}:{batch}:2"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := sourceInsertTransaction(tc.keys); got != tc.want {
				t.Fatalf("transaction = %v, want %v", got, tc.want)
			}
		})
	}
}

// The profile selects the actual transport factory, independently of routing.
type sourceInsertPipelineSpy struct {
	goredis.UniversalClient
	transactions, pipelines int
}

func (s *sourceInsertPipelineSpy) Pipeline() goredis.Pipeliner   { s.pipelines++; return nil }
func (s *sourceInsertPipelineSpy) TxPipeline() goredis.Pipeliner { s.transactions++; return nil }

func TestSourceInsertTransactionProfiles(t *testing.T) {
	for _, profile := range []string{"fastest", "standard"} {
		client := &sourceInsertPipelineSpy{}
		s := &store{client: client, standardArrowProfile: profile == "standard"}
		s.sourceInsertPipeline([]string{"app:{batch}:1", "app:{batch}:2"})
		want := 0
		if profile == "fastest" {
			want = 1
		}
		if client.transactions != want || client.pipelines != 1-want {
			t.Fatalf("%s: transactions=%d pipelines=%d", profile, client.transactions, client.pipelines)
		}
	}
}
