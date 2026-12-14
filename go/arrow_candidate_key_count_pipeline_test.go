// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/binary"
	"errors"
	"slices"
	"testing"

	goredis "github.com/redis/go-redis/v9"
)

type candidateRangeTestClient struct {
	goredis.UniversalClient
	replies       map[int]error
	exchanges     []int
	at, pinChecks int
}

type candidateRangeTestPipeline struct {
	goredis.Pipeliner
	client   *candidateRangeTestClient
	commands []goredis.Cmder
}

func (c *candidateRangeTestClient) Pipeline() goredis.Pipeliner {
	return &candidateRangeTestPipeline{client: c}
}

func (c *candidateRangeTestClient) Process(_ context.Context, command goredis.Cmder) error {
	c.pinChecks++
	command.(onceCmd).Cmd.SetVal(int64(1))
	return nil
}

func (p *candidateRangeTestPipeline) Do(ctx context.Context, args ...any) *goredis.Cmd {
	cmd := goredis.NewCmd(ctx, args...)
	p.commands = append(p.commands, cmd)
	return cmd
}

func (p *candidateRangeTestPipeline) Exec(_ context.Context) ([]goredis.Cmder, error) {
	p.client.exchanges = append(p.client.exchanges, len(p.commands))
	var first error
	for _, command := range p.commands {
		cmd := command.(*goredis.Cmd)
		if err := p.client.replies[p.client.at]; err != nil {
			cmd.SetErr(err)
			if first == nil {
				first = err
			}
		} else {
			row := binary.LittleEndian.AppendUint32(nil, 0)
			var key int64 = -3
			row = binary.LittleEndian.AppendUint64(row, uint64(key))
			row = binary.LittleEndian.AppendUint64(row, 1)
			cmd.SetVal([]any{int64(len(command.Args()) - 4), int64(1), string(row)})
		}
		p.client.at++
	}
	return p.commands, first
}

func TestArrowCandidateRangeCountPipeline(t *testing.T) {
	makeTail := func(name string, pages int) *tableMeta {
		projection := &arrowSegmentProjection{Filter: "k", Scales: map[string]int32{"k": 0}}
		for range pages {
			projection.Pages = append(projection.Pages, arrowSegmentBounds{Rows: 1, HasFilter: true, Min: -3, Max: -3})
		}
		n := int64(pages)
		return &tableMeta{Name: name, SnapshotRows: &n, SnapshotArrow: projection}
	}
	bound := arrowCandidateKeyCountJoin{
		tails:  [2]*tableMeta{makeTail("left", 17), makeTail("right", 5)},
		fields: [2]columnMeta{{Name: "k"}, {Name: "k"}},
	}
	for _, tt := range []struct {
		name      string
		replies   map[int]error
		hardError bool
		cancel    bool
	}{
		{name: "seven requests in two exchanges"},
		{name: "earlier native decline wins", replies: map[int]error{
			4: errors.New("ERR Arrow segment range count unavailable"),
			5: errors.New("NOPERM later transport response"),
		}},
		{name: "later hard error discards both counts", hardError: true, replies: map[int]error{
			5: errors.New("ERR hard range failure"),
		}},
		{name: "already canceled", hardError: true, cancel: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			client := &candidateRangeTestClient{replies: tt.replies}
			e := &executor{store: &store{client: client}}
			ctx := context.WithValue(t.Context(), snapshotContextKey{}, &snapshotScope{pin: &snapshotPin{store: e.store}})
			if tt.cancel {
				canceled, cancel := context.WithCancel(ctx)
				cancel()
				ctx = canceled
			}
			keys := []int64{-3}
			probes := []arrowRangeProbe{{key: -3, bucket: -3, threshold: -2}}
			counts, receipt, used, err := e.pipelineArrowCandidateKeyCounts(ctx, bound, keys, probes)
			if tt.replies != nil || tt.cancel {
				if used != tt.hardError || (err != nil) != tt.hardError || counts[0] != nil || counts[1] != nil ||
					receipt != (arrowCandidateRangeReceipt{}) || client.pinChecks != 0 || tt.cancel && client.at != 0 {
					t.Fatalf("rejection leaked results, metrics, or lease checks: %+v %+v %v %v", counts, receipt, used, err)
				}
				return
			}
			if err != nil || !used || counts[0][-3] != 5 || counts[1][-3] != 2 ||
				receipt.work.commands != 7 || receipt.exchanges != 2 || receipt.work.pages != 22 ||
				receipt.work.bytes != 7*arrowRangeReplyRecord || client.pinChecks != 1 ||
				!slices.Equal(client.exchanges, []int{4, 3}) {
				t.Fatalf("incorrect ordered native batch: counts=%+v receipt=%+v client=%+v used=%v err=%v", counts, receipt, client, used, err)
			}
		})
	}
}
