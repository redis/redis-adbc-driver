// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

// Preserve native typed decoders and commands while preventing transparent
// transport replay, including helper calls outside an execution transport.
type snapshotMissingCountCmd struct{ *goredis.IntCmd }

func (snapshotMissingCountCmd) NoRetry() bool { return true }

type snapshotMissingScoreCmd struct{ *goredis.FloatCmd }

func (snapshotMissingScoreCmd) NoRetry() bool { return true }

// A published missing image needs both directory cardinality and membership
// evidence. Pipeline those same reads for a bounded page of missing images.
// Each image gets its own checks. A private directory is still growing and
// requires only membership evidence.
func (s *store) verifySnapshotMissingRows(ctx context.Context, seg snapshotSegment, keys []string) error {
	client := s.redis(ctx)
	directory := snapshotMembers(snapshotDataID(seg.Prefix))
	if snapshotOwns(ctx, seg.Prefix) {
		for _, key := range keys {
			score := goredis.NewFloatCmd(ctx, "zscore", directory, snapshotDirectoryMember(key))
			err := client.Process(ctx, snapshotMissingScoreCmd{score})
			if err := verifySnapshotMissingScore(score, err); err != nil {
				return err
			}
		}
		return nil
	}
	for offset := 0; offset < len(keys); offset += snapshotDeltaPage {
		page := keys[offset:min(offset+snapshotDeltaPage, len(keys))]
		if err := verifySnapshotMissingPage(ctx, client, directory, seg.Rows, page); err != nil {
			return err
		}
	}
	return nil
}

func verifySnapshotMissingPage(ctx context.Context, client goredis.UniversalClient, directory string, rows int64, keys []string) error {
	pipe := client.Pipeline()
	counts := make([]*goredis.IntCmd, len(keys))
	scores := make([]*goredis.FloatCmd, len(keys))
	for i, key := range keys {
		counts[i] = goredis.NewIntCmd(ctx, "zcard", directory)
		scores[i] = goredis.NewFloatCmd(ctx, "zscore", directory, snapshotDirectoryMember(key))
		for _, cmd := range []goredis.Cmder{snapshotMissingCountCmd{counts[i]}, snapshotMissingScoreCmd{scores[i]}} {
			if err := pipe.Process(ctx, cmd); err != nil {
				pipe.Discard()
				return wrapRedis(err, "failed to verify snapshot row directory")
			}
		}
	}
	_, commandErr := pipe.Exec(ctx)
	if commandErr == goredis.Nil {
		for _, score := range scores {
			if score.Err() == goredis.Nil {
				commandErr = nil
				break
			}
		}
	}
	for i, count := range counts {
		n, err := count.Result()
		if err != nil {
			return wrapRedis(err, "failed to verify snapshot row directory")
		}
		if n != rows {
			return errorf(adbc.StatusIO, "published snapshot row directory changed")
		}
		if err := verifySnapshotMissingScore(scores[i], commandErr); err != nil {
			return err
		}
	}
	return nil
}

func verifySnapshotMissingScore(score *goredis.FloatCmd, commandErr error) error {
	// Only the exact native Nil reply proves absence. A populated score or count
	// cannot explain an outer transport/hook error, nor can wrapped/joined Nil.
	if commandErr != nil && !(commandErr == goredis.Nil && score.Err() == goredis.Nil) {
		return wrapRedis(commandErr, "failed to verify snapshot row directory")
	}
	if err := score.Err(); err != goredis.Nil {
		if err != nil {
			return wrapRedis(err, "failed to verify snapshot row directory")
		}
		return errorf(adbc.StatusIO, "snapshot directory references a missing row")
	}
	return nil
}
