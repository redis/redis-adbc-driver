// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

const snapshotCompactionTrigger = 4
const snapshotCompactionBatchRows = 64

// Amortize catalog validation without changing the persisted 64-row outcome.
const snapshotCompactionCopyBatchesPerStep = 4
const snapshotCompactionBurstMinRows = 1024
const snapshotCompactionBatchBytes = 1 << 20
const snapshotCompactionStepTimeout = 2 * time.Second
const snapshotClusterCompactionStepTimeout = 5 * time.Second

// snapshotCloseDrain bounds the reclamation a closing connection's worker
// runs before it stops (#862). A short-lived connection otherwise leaves the
// indexes it retired registered until another connection's worker reclaims
// them, one prefix per idle step; on Search on Flex they count against the
// shard's disk-index cap. It ends within stopSnapshotCompactor's join window.
const snapshotCloseDrain = time.Second

type snapshotCompactionJob struct {
	QueueOID     string                         `json:"queue_oid"`
	QueueKey     string                         `json:"queue_key"`
	QueueVersion string                         `json:"queue_version"`
	ID           string                         `json:"id"`
	Token        string                         `json:"token"`
	Data         string                         `json:"data"`
	Prefix       string                         `json:"prefix"`
	Source       *tableMeta                     `json:"source"`
	References   []string                       `json:"references"`
	SourceStart  int                            `json:"source_start,omitempty"`
	After        string                         `json:"after"`
	Phase        string                         `json:"phase"`
	LastError    string                         `json:"last_error,omitempty"`
	Rows         int64                          `json:"rows"`
	CopyBatch    *snapshotCompactionCopyOutcome `json:"copy_batch,omitempty"`
	CopyPending  *snapshotCompactionCopyOutcome `json:"copy_pending,omitempty"`
}
type snapshotCompactor struct {
	store  *store
	cancel context.CancelFunc
	done   chan struct{}
	wake   chan struct{}
	token  string
	// drainUntil, set before cancel by a closing connection, is when the
	// worker's final reclamation drain must end; zero means no drain.
	drainUntil time.Time
}

func (s *store) startSnapshotCompactor(cfg *clientConfig, t timeouts, hooks ...goredis.Hook) {
	ctx, cancel := context.WithCancel(context.Background())
	// Maintenance has its own pool and bounded contexts; statement cancellation
	// or timeout replacement must never close or race this client's sockets.
	_, cluster := s.client.(*goredis.ClusterClient)
	worker := &store{client: newClient(cfg, cluster, t), snapshots: true, flex: s.flex}
	addSnapshotHooks(worker.client)
	for _, hook := range hooks {
		worker.client.AddHook(hook)
	}
	c := &snapshotCompactor{store: worker, cancel: cancel, done: make(chan struct{}), wake: make(chan struct{}, 1), token: snapshotID()}
	s.mu.Lock()
	s.compactor = c
	s.mu.Unlock()
	go c.run(ctx)
	c.wake <- struct{}{}
}
func (s *store) wakeSnapshotCompactor() {
	s.mu.Lock()
	c := s.compactor
	s.mu.Unlock()
	if c != nil {
		select {
		case c.wake <- struct{}{}:
		default:
		}
	}
}
func (s *store) stopSnapshotCompactor() {
	s.stopSnapshotCompactorDrain(context.Background(), false)
}

// closeSnapshotCompactor stops the worker as a connection closes: after it
// releases its compaction lease, it reclaims retired snapshot data for at
// most snapshotCloseDrain (drain).
func (s *store) closeSnapshotCompactor(ctx context.Context) {
	s.stopSnapshotCompactorDrain(ctx, true)
}

func (s *store) stopSnapshotCompactorDrain(ctx context.Context, drain bool) {
	s.mu.Lock()
	c := s.compactor
	s.compactor = nil
	s.mu.Unlock()
	if c == nil {
		return
	}
	if drain {
		// Written before cancel, read after the worker sees ctx.Done().
		c.drainUntil = time.Now().Add(snapshotCloseDrain)
		if deadline, ok := ctx.Deadline(); ok && deadline.Before(c.drainUntil) {
			c.drainUntil = deadline
		}
	}
	c.cancel()
	timer := time.NewTimer(snapshotCompactionStepTimeout + 500*time.Millisecond)
	defer timer.Stop()
	select {
	case <-c.done:
		return
	case <-ctx.Done():
		// The worker owns its pool and closes it after releasing its lease.
		return
	case <-timer.C:
		// Force interruption of an in-flight socket. The durable lease/checkpoint
		// remains recoverable if cooperative release cannot reach Redis.
		_ = c.store.client.Close()
		select {
		case <-c.done:
		case <-ctx.Done():
		}
	}
}
func (c *snapshotCompactor) run(ctx context.Context) {
	defer close(c.done)
	defer c.store.client.Close()
	// Deferred calls run last first: release the lease, then drain.
	defer c.drain()
	defer func() {
		bg, cancel := context.WithTimeout(context.Background(), snapshotCompactionStepTimeout)
		defer cancel()
		_ = c.store.releaseSnapshotCompaction(bg, c.token)
	}()
	stepTimeout := snapshotCompactionStepTimeout
	if _, cluster := c.store.client.(*goredis.ClusterClient); cluster {
		// A cluster step does its routing, catalog proofs and publication over
		// a shared metadata slot. Give it the full publication-gate window.
		stepTimeout = snapshotClusterCompactionStepTimeout
	}
	delay := time.Second
	active := false
	lastOrphanCheck := time.Time{}
	for {
		if !active {
			select {
			case <-ctx.Done():
				return
			case <-c.wake:
			case <-time.After(delay):
			}
		} else {
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Millisecond):
			}
		}
		if ctx.Err() != nil {
			return
		}
		orphan := false
		if time.Since(lastOrphanCheck) > 5*time.Second {
			cleanup, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
			dropped, err := c.store.reapSnapshotOrphanIndexDropped(cleanup)
			cancel()
			// After a drop, look for the next orphan on the next pass.
			orphan = dropped && err == nil
			if !orphan {
				lastOrphanCheck = time.Now()
			}
		}
		step, cancel := context.WithTimeout(ctx, stepTimeout)
		progress, err := c.store.snapshotCompactionStep(step, c.token)
		cancel()
		// Keep the active cadence while compaction or reclamation makes
		// progress, so retired indexes are dropped as fast as they appear.
		active = (progress && err == nil) || orphan
		delay = time.Second
		if err != nil {
			// A failing worker must not monopolize the durable lease while a
			// healthy connection could resume it with the same checkpoint.
			release, cancelRelease := context.WithTimeout(context.Background(), snapshotCompactionStepTimeout)
			_ = c.store.releaseSnapshotCompaction(release, c.token)
			cancelRelease()
			delay = 100 * time.Millisecond
		}
	}
}

// drain runs reclamation steps until one makes no progress or drainUntil
// passes, when a closing connection set it (closeSnapshotCompactor). It uses
// the ordinary ownership protocol and stays best effort.
func (c *snapshotCompactor) drain() {
	if c.drainUntil.IsZero() {
		return
	}
	ctx, cancel := context.WithDeadline(context.Background(), c.drainUntil)
	defer cancel()
	for ctx.Err() == nil {
		result, err := c.store.reapSnapshotStep(ctx)
		if err != nil || !result.progress() {
			return
		}
	}
}

// Maintenance source lookup needs a pinned manifest but does not read query rows.
// Avoid validating all catalog indexes for each bounded maintenance batch.
func (s *store) acquireCompactionCatalog(ctx context.Context) (context.Context, *snapshotPin, error) {
	p := &snapshotPin{ctx: ctx, store: s, token: snapshotID(), stop: make(chan struct{}), done: make(chan struct{})}
	root, err := s.snapshotControl(ctx, "acquire", p.token, "", "").Text()
	if err != nil {
		return ctx, nil, wrapRedis(err, "failed to pin compaction catalog")
	}
	p.root = root
	go p.heartbeat()
	if err := s.validateSnapshotMetadata(ctx, root); err != nil {
		p.release()
		return ctx, nil, err
	}
	return context.WithValue(ctx, snapshotContextKey{}, &snapshotScope{id: root, pin: p, store: s}), p, nil
}

// Acquire the durable job lease and a fresh current-root pin in one metadata-slot
// command. The existing manifest/directory/map and descriptor proofs still run
// for every step. Neither the pin nor a descriptor is reused by a later step.
func (s *store) acquireCompactionStepCatalog(ctx context.Context, token string) (*snapshotCompactionJob, context.Context, *snapshotPin, error) {
	pinToken := snapshotID()
	cleanup := func() {
		// The combined mutation is never replayed after an unknown reply. Its
		// fresh token is known locally, so one idempotent release may retire an
		// unseen pin. If that cleanup cannot reach Redis, the bounded lease expires.
		bg, cancel := context.WithTimeout(context.Background(), snapshotCompactionStepTimeout)
		defer cancel()
		_ = s.snapshotControl(bg, "release", pinToken, "", "").Err()
	}
	result, err := s.snapshotControl(ctx, "compact_acquire_catalog", token, pinToken, "").Slice()
	if err != nil {
		cleanup()
		return nil, ctx, nil, err
	}
	if len(result) != 2 {
		cleanup()
		return nil, ctx, nil, errorf(adbc.StatusIO, "invalid compaction catalog acquisition reply")
	}
	raw, rawOK := result[0].(string)
	root, rootOK := result[1].(string)
	if !rawOK || !rootOK || (raw == "") != (root == "") {
		cleanup()
		return nil, ctx, nil, errorf(adbc.StatusIO, "invalid compaction catalog acquisition reply")
	}
	if raw == "" {
		return nil, ctx, nil, nil
	}
	var job snapshotCompactionJob
	if err := json.Unmarshal([]byte(raw), &job); err != nil {
		cleanup()
		return nil, ctx, nil, err
	}
	if err := validateSnapshotCompactionJob(&job); err != nil {
		cleanup()
		return nil, ctx, nil, err
	}
	p := &snapshotPin{ctx: ctx, store: s, token: pinToken, root: root, stop: make(chan struct{}), done: make(chan struct{})}
	go p.heartbeat()
	cctx := context.WithValue(ctx, snapshotContextKey{}, &snapshotScope{id: root, pin: p, store: s})
	return &job, cctx, p, nil
}
func validateSnapshotCompactionJob(j *snapshotCompactionJob) error {
	valid := func(id string) bool { return len(id) == 32 && snapshotDataID(snapshotRows(id)+"1") == id }
	if j.Source == nil || j.QueueOID != strconv.FormatInt(j.Source.OID, 10) || !valid(j.QueueVersion) || j.QueueKey != strings.TrimPrefix(metaKey(j.Source.Schema, j.Source.Name), metaPrefix) || !valid(j.ID) || !valid(j.Data) || !valid(j.Token) || len(j.Source.Columns) == 0 || j.Source.SnapshotRows == nil {
		return errorf(adbc.StatusIO, "invalid durable compaction record")
	}
	if j.Prefix != snapshotRows(j.Data, j.Source.Schema, j.Source.SnapshotAccessID) {
		return errorf(adbc.StatusIO, "invalid durable compaction output prefix")
	}
	if j.Phase != "copy" && j.Phase != "index" && j.Phase != "install" {
		return errorf(adbc.StatusIO, "invalid durable compaction phase")
	}
	segments := j.Source.snapshotSegments()
	if len(segments) > snapshotMaxSegments || len(segments) != len(j.References) || j.SourceStart < 0 || j.SourceStart > snapshotMaxSegments-len(segments) || (j.SourceStart > 0 && len(segments) < 2) {
		return errorf(adbc.StatusIO, "invalid durable compaction sources")
	}
	for i, seg := range segments {
		id := snapshotDataID(seg.Prefix)
		if id == "" || seg.Prefix != snapshotRows(id, j.Source.Schema, j.Source.SnapshotAccessID) || id != j.References[i] || snapshotDataID(seg.Index) != id || seg.Rows < 0 {
			return errorf(adbc.StatusIO, "invalid durable compaction segment")
		}
	}
	if j.After != "" {
		n, err := strconv.ParseInt(j.After, 10, 64)
		if err != nil || n < 1 || fmt.Sprintf("%020d", n) != j.After {
			return errorf(adbc.StatusIO, "invalid durable compaction checkpoint")
		}
	}
	for _, outcome := range []*snapshotCompactionCopyOutcome{j.CopyBatch, j.CopyPending} {
		if outcome == nil {
			continue
		}
		canonical := func(value string) bool {
			n, err := strconv.ParseInt(value, 10, 64)
			return err == nil && n > 0 && fmt.Sprintf("%020d", n) == value
		}
		if !valid(outcome.ID) || !canonical(outcome.After) || (outcome.Before != "" && !canonical(outcome.Before)) || outcome.After <= outcome.Before || outcome.Rows < 0 || outcome.Rows > snapshotCompactionBatchRows {
			return errorf(adbc.StatusIO, "invalid compaction copy outcome")
		}
	}
	if j.CopyBatch != nil && j.CopyBatch.After > j.After {
		return errorf(adbc.StatusIO, "compaction outcome exceeds checkpoint")
	}
	if j.CopyPending != nil && (j.Phase != "copy" || j.CopyPending.Before != j.After) {
		return errorf(adbc.StatusIO, "invalid incomplete compaction copy")
	}
	return nil
}

func (s *store) readSnapshotCompaction(ctx context.Context) (*snapshotCompactionJob, error) {
	raw, err := s.client.HGet(ctx, snapshotCatalogKey, "compaction").Result()
	if errors.Is(err, goredis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var job snapshotCompactionJob
	if err := json.Unmarshal([]byte(raw), &job); err != nil {
		return nil, err
	}
	if err := validateSnapshotCompactionJob(&job); err != nil {
		return nil, err
	}
	return &job, nil
}

func snapshotCompactionPrefix(current *tableMeta, j *snapshotCompactionJob) (matches, installed bool) {
	if current.OID != j.Source.OID || current.SnapshotLineage != j.Source.SnapshotLineage {
		return false, false
	}
	sources, segs := j.Source.snapshotSegments(), current.snapshotSegments()
	for _, seg := range segs {
		if snapshotDataID(seg.Prefix) == j.Data {
			return false, true
		}
	}
	if j.SourceStart < 0 || j.SourceStart > len(segs) || len(segs)-j.SourceStart < len(sources) {
		return false, false
	}
	for i, seg := range sources {
		if seg != segs[j.SourceStart+i] {
			return false, false
		}
	}
	return true, false
}
func (s *store) snapshotCompactionPinnedCurrent(ctx context.Context, pin *snapshotPin, j *snapshotCompactionJob) (*tableMeta, bool, error) {
	defer pin.release()
	meta, err := s.getTable(ctx, j.Source.Schema, j.Source.Name)
	var ae adbc.Error
	if errors.As(err, &ae) && ae.Code == adbc.StatusNotFound {
		return nil, true, nil
	}
	if err != nil {
		return nil, false, err
	}
	match, installed := snapshotCompactionPrefix(meta, j)
	return meta, installed || !match, nil
}
func (s *store) checkpointSnapshotCompaction(ctx context.Context, j *snapshotCompactionJob) error {
	raw, err := json.Marshal(j)
	if err != nil {
		return err
	}
	n, err := s.snapshotControl(ctx, "compact_checkpoint", j.Token, j.ID, "", string(raw)).Int()
	if err != nil {
		return err
	}
	if n != 1 {
		return errorf(adbc.StatusIO, "background compaction lease lost")
	}
	return nil
}

// snapshotCompactionRetiresIncomplete reports whether an incomplete copy batch
// is retired rather than resumed in place: in Flex mode, or for a table that
// Flex mode created (a plain index), whichever mode the worker's connection uses.
func snapshotCompactionRetiresIncomplete(s *store, j *snapshotCompactionJob) bool {
	return s.flexEnabled() || j.Source.PlainIndex
}

func (s *store) finishSnapshotCompaction(ctx context.Context, j *snapshotCompactionJob) error {
	n, err := s.snapshotControl(ctx, "compact_finish", j.Token, j.ID, "").Int()
	if err != nil {
		return err
	}
	if n != 1 {
		return errorf(adbc.StatusIO, "background compaction lease lost")
	}
	return nil
}
func (s *store) releaseSnapshotCompaction(ctx context.Context, token string) error {
	j, err := s.readSnapshotCompaction(ctx)
	if err != nil || j == nil {
		return err
	}
	if j.Token != token {
		return nil
	}
	return s.snapshotControl(ctx, "compact_release", token, j.ID, "").Err()
}
func (s *store) snapshotCompactionStep(ctx context.Context, token string) (progress bool, err error) {
	if s.reapSnapshotBudget(ctx, 500*time.Millisecond) {
		// Reclamation progressed: step again soon, whatever compaction does.
		defer func() { progress = progress || err == nil }()
	}
	j, cctx, pin, err := s.acquireCompactionStepCatalog(ctx, token)
	if err != nil {
		return false, err
	}
	if j == nil {
		job, err := s.readSnapshotCompaction(ctx)
		if err != nil || job != nil {
			return false, err
		}
		return s.startSnapshotCompaction(ctx, token)
	}
	defer func() {
		if err != nil && ctx.Err() == nil {
			// Preserve a checkpoint that may have committed before its reply was
			// lost. Logging must never write our stale local job over it.
			_ = s.snapshotControl(ctx, "compact_error", j.Token, j.ID, "", err.Error()).Err()
		}
	}()
	if err := s.validateSnapshotMetadata(ctx, pin.root); err != nil {
		pin.release()
		return false, err
	}
	_, obsolete, err := s.snapshotCompactionPinnedCurrent(cctx, pin, j)
	if err != nil {
		return false, err
	}
	if obsolete {
		return true, s.finishSnapshotCompaction(ctx, j)
	}
	switch j.Phase {
	case "copy":
		if j.CopyPending != nil && snapshotCompactionRetiresIncomplete(s, j) {
			// Resuming would copy the interrupted batch again into output HASHes
			// that already exist, under the output's final index. On Search on
			// Flex, a second write to a HASH over 8 MiB leaves a duplicate
			// document, so the index phase's count proof could never pass and
			// this job would block compaction. Retire the private output; the
			// retained candidate is copied again into a fresh prefix and index.
			return true, s.finishSnapshotCompaction(ctx, j)
		}
		return true, s.copySnapshotCompactionBurst(ctx, j, pin.root)
	case "index":
		return s.indexSnapshotCompaction(ctx, j)
	case "install":
		return s.installSnapshotCompaction(ctx, j)
	default:
		return false, errorf(adbc.StatusIO, "invalid background compaction phase")
	}
}

// Source/output references are owned by the durable job, independently of the
// short catalog pin. Each copy still validates token, lease, physical ownership
// and the exact durable checkpoint atomically. Publication and installation are
// unchanged. A changed current root ends the burst so the next step re-pins and
// validates DDL/source identity through the ordinary path.
func (s *store) copySnapshotCompactionBurst(ctx context.Context, j *snapshotCompactionJob, root string) error {
	batches := 1
	var rows int64
	for _, src := range j.Source.snapshotSegments() {
		rows = min(rows+min(src.Rows, int64(snapshotCompactionBurstMinRows)+1), int64(snapshotCompactionBurstMinRows)+1)
	}
	if rows > snapshotCompactionBurstMinRows {
		batches = snapshotCompactionCopyBatchesPerStep
	}
	token := j.Token
	for n := 0; n < batches; n++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		if n > 0 {
			current, err := s.client.HGet(ctx, snapshotCatalogKey, "root").Result()
			if err != nil {
				return err
			}
			if current != root {
				return nil
			}
		}
		before := j.After
		if err := s.copySnapshotCompactionBatch(ctx, j); err != nil {
			return err
		}
		// Reconciliation can adopt a successor's durable progress. Its token
		// is evidence of completion, never authority for this worker to write.
		if j.Token != token || j.Phase != "copy" || j.After == before {
			return nil
		}
	}
	return nil
}
func (s *store) compactionWriteContext(ctx context.Context, j *snapshotCompactionJob) context.Context {
	return context.WithValue(ctx, snapshotContextKey{}, &snapshotScope{id: j.ID, pin: &snapshotPin{token: j.Token}, write: true, owned: map[string]bool{j.Data: true}})
}
func (s *store) copySnapshotCompactionBatch(ctx context.Context, j *snapshotCompactionJob) error {
	wctx := s.compactionWriteContext(ctx, j)
	if j.After == "" && j.CopyPending == nil {
		// Install an empty index before any complete images are copied. Their
		// existing atomic HSET/checkpoint batches then populate it directly.
		output := *j.Source
		output.KeyPrefix = j.Prefix
		output.IndexName = snapshotIndexPrefix(j.Data) + "compacted"
		if err := s.searchDo(wctx, output.index(), "FT.INFO", output.index()).Err(); err != nil {
			if !isUnknownIndex(err) {
				return err
			}
			count, err := s.client.ZCard(ctx, snapshotMembers(j.Data)).Result()
			if err != nil {
				return err
			}
			if count != 0 {
				// A current job creates its index before copying. Discard this
				// private output; the retained candidate can be rebuilt safely.
				return s.finishSnapshotCompaction(ctx, j)
			}
			if err := s.searchDo(wctx, output.index(), indexCreateArgs(&output)...).Err(); err != nil {
				if isSearchDiskCreation(err) {
					return s.indexCreateError(wctx, err, "failed to create the compaction output index")
				}
				return err
			}
		}
	}
	scan := newSnapshotDeltaScan(s, j.Source, nil)
	scan.keepDeleted = j.SourceStart > 0
	scan.pageRows = snapshotCompactionBatchRows
	var inputRows int64
	for _, src := range scan.sources {
		// Only the threshold matters; clamping avoids int64 overflow.
		inputRows += min(src.segment.Rows, int64(snapshotCompactionBatchRows)+1)
	}
	if inputRows > snapshotCompactionBatchRows {
		if err := s.prefetchSnapshotCompactionScan(ctx, wctx, scan, j.After); err != nil {
			return err
		}
	} else if j.After != "" {
		// Preserve the original small-job rank queries and lazy page reads.
		for i, src := range scan.sources {
			offset, err := s.redis(ctx).ZLexCount(ctx, snapshotMembers(snapshotDataID(src.segment.Prefix)), "-", "["+j.After).Result()
			if err != nil {
				return err
			}
			scan.sources[i].offset = offset
		}
	}
	keys, rows, err := scan.next(wctx)
	if errors.Is(err, io.EOF) {
		j.Phase = "index"
		j.LastError = ""
		return s.checkpointSnapshotCompaction(ctx, j)
	}
	if err != nil {
		return err
	}
	var images []snapshotInsertRow
	bytes := 0
	after := scan.last
	for i, row := range rows {
		id := strings.TrimPrefix(keys[i], j.Source.prefix())
		key := j.Prefix + id
		fields := []any{rowIDField, row[rowIDField]}
		for field, value := range row {
			if field != rowIDField {
				fields = append(fields, field, value)
			}
		}
		member := snapshotDirectoryMember(key)
		size := len(key) + len(member) + len(strconv.Itoa(len(fields)))
		for _, field := range fields {
			size += len(field.(string))
		}
		if i > 0 && bytes+size > snapshotCompactionBatchBytes {
			after = snapshotDirectoryMember(keys[i-1])
			break
		}
		bytes += size
		images = append(images, snapshotInsertRow{key: key, member: member, fields: fields})
	}
	return s.commitSnapshotCompactionCopy(ctx, j, after, images)
}

// Only larger jobs use prefetch. Small jobs and ordinary readers retain their
// original call paths after native comparisons exposed sparse regressions.
func (s *store) prefetchSnapshotCompactionScan(ctx, wctx context.Context, scan *snapshotDeltaScan, after string) error {
	// The durable job retains immutable, score-zero directories. A page after
	// the checkpoint therefore does not depend on the rank reply. Fetch both in
	// one pipeline, retaining the rank-derived complete-directory proof. Keep
	// the existing eight-command ceiling, even for the largest source sets.
	positions := make([]*goredis.IntCmd, len(scan.sources))
	pages := make([]*goredis.StringSliceCmd, len(scan.sources))
	commandsPerSource := 1
	if after != "" {
		commandsPerSource = 2
	}
	sourcesPerPipeline := snapshotMaxSegments / commandsPerSource
	for start := 0; start < len(scan.sources); start += sourcesPerPipeline {
		pipe := s.redis(wctx).Pipeline()
		for i := start; i < min(start+sourcesPerPipeline, len(scan.sources)); i++ {
			src := &scan.sources[i]
			directory := snapshotMembers(snapshotDataID(src.segment.Prefix))
			if after == "" {
				pages[i] = pipe.ZRange(wctx, directory, src.offset, src.offset+snapshotCompactionBatchRows-1)
			} else {
				positions[i] = pipe.ZLexCount(ctx, directory, "-", "["+after)
				pages[i] = pipe.ZRangeByLex(wctx, directory, &goredis.ZRangeBy{Min: "(" + after, Max: "+", Count: snapshotCompactionBatchRows})
			}
		}
		if _, err := pipe.Exec(wctx); err != nil {
			return wrapRedis(err, "failed to read compaction row directories")
		}
	}
	// Validate every reply before changing even the temporary scanner state.
	// No cursor, cached page or copy checkpoint survives a failed read.
	prefetched := make([]snapshotDeltaSource, len(scan.sources))
	for i, page := range pages {
		src := scan.sources[i]
		if position := positions[i]; position != nil {
			offset, err := position.Result()
			if err != nil {
				return err
			}
			src.offset = offset
		}
		ids, err := page.Result()
		if err != nil {
			return wrapRedis(err, "failed to read compaction row directory")
		}
		// Apply the same complete-page/cardinality proof as the unchanged
		// ordinary scanner. Keep prefetch isolated from its foreground path.
		src.ids, src.at = ids, 0
		src.offset += int64(len(ids))
		src.done = len(ids) < snapshotCompactionBatchRows
		if src.done && !snapshotOwns(wctx, src.segment.Prefix) && src.offset != src.segment.Rows {
			return errorf(adbc.StatusIO, "published snapshot row directory changed")
		}
		prefetched[i] = src
	}
	copy(scan.sources, prefetched)
	return nil
}

func (s *store) indexSnapshotCompaction(ctx context.Context, j *snapshotCompactionJob) (bool, error) {
	output := *j.Source
	output.KeyPrefix = j.Prefix
	output.IndexName = snapshotIndexPrefix(j.Data) + "compacted"
	wctx := s.compactionWriteContext(ctx, j)
	reply, err := s.searchDo(wctx, output.index(), "FT.INFO", output.index()).Result()
	if err != nil {
		if !isUnknownIndex(err) {
			return false, err
		}
		// The required index disappeared after copying. Retire only this
		// private job and let its retained sources produce fresh output.
		return true, s.finishSnapshotCompaction(ctx, j)
	}
	info := indexInfoOf(reply)
	count, err := s.redis(ctx).ZCard(ctx, snapshotMembers(j.Data)).Result()
	if err != nil {
		return false, err
	}
	if info.failures != 0 {
		return false, errorf(adbc.StatusIO, "background compaction index contains failures")
	}
	if info.indexing || info.percent < 1 {
		return false, nil
	}
	if info.numDocs != count {
		return false, errorf(adbc.StatusIO, "background compaction index row count mismatch")
	}
	if len(info.prefixes) != 1 || info.prefixes[0] != output.prefix() {
		return false, errorf(adbc.StatusIO, "background compaction index prefix mismatch")
	}
	j.Rows = count
	j.Phase = "install"
	j.LastError = ""
	return true, s.checkpointSnapshotCompaction(ctx, j)
}
func (s *store) installSnapshotCompaction(ctx context.Context, j *snapshotCompactionJob) (bool, error) {
	cctx, pin, err := s.acquireCompactionCatalog(ctx)
	if err != nil {
		return false, err
	}
	defer pin.release()
	meta, err := s.getTable(cctx, j.Source.Schema, j.Source.Name)
	if err != nil {
		return false, err
	}
	match, installed := snapshotCompactionPrefix(meta, j)
	if installed || !match {
		return true, s.finishSnapshotCompaction(ctx, j)
	}
	wctx, id, err := s.beginSnapshotWrite(cctx, pin)
	if err != nil {
		return false, err
	}
	defer s.abortSnapshot(pin, id)
	snapshotOf(wctx).maintenance = true
	segments := meta.snapshotSegments()
	compacted := snapshotSegment{Prefix: j.Prefix, Index: snapshotIndexPrefix(j.Data) + "compacted", Rows: j.Rows}
	merged := append([]snapshotSegment(nil), segments[:j.SourceStart]...)
	merged = append(merged, compacted)
	merged = append(merged, segments[j.SourceStart+len(j.Source.snapshotSegments()):]...)
	head := merged[len(merged)-1]
	meta.KeyPrefix, meta.IndexName = head.Prefix, head.Index
	meta.SnapshotRows = &head.Rows
	meta.SnapshotSegments = merged[:len(merged)-1]
	meta.SnapshotOverlay = true
	meta.PrefixGen = 0
	raw, err := json.Marshal(meta)
	if err != nil {
		return false, err
	}
	pipe := s.redis(wctx).Pipeline()
	pipe.Set(wctx, metaKey(meta.Schema, meta.Name), raw, 0)
	if _, err := pipe.Exec(wctx); err != nil {
		return false, err
	}
	if err := s.publishSnapshot(wctx, pin, id); err != nil {
		var ae adbc.Error
		if errors.As(err, &ae) && string(ae.SqlState[:]) == "40001" {
			return false, nil
		}
		return false, err
	}
	return true, s.finishSnapshotCompaction(ctx, j)
}
