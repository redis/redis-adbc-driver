// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

type snapshotUndoPublication struct {
	Schema string `json:"schema,omitempty"`
	Table  string `json:"table,omitempty"`
	Key    string `json:"key,omitempty"`
	Slot   string `json:"slot,omitempty"`
	TTL    int64  `json:"ttl_ms,omitempty"`
	Handle string `json:"handle,omitempty"`
}

type snapshotUndoPin struct {
	Root    string `json:"root"`
	Version string `json:"version"`
	Undo    bool   `json:"undo"`
	Schema  string `json:"schema"`
	Table   string `json:"table"`
}

func snapshotUndoUnsupported() error {
	return errorf(adbc.StatusNotImplemented, "undo retention requires one SQL DML statement or Arrow append to an existing permanent managed table")
}

func undoUnavailable() error {
	return errorf(adbc.StatusNotFound, "undo handle not found, expired or already used")
}

func snapshotUndoEligible(meta *tableMeta) bool {
	return meta != nil && meta.KeyPrefix != "" && !meta.Live && !meta.Unmanaged &&
		!meta.Foreign && meta.MaterializedSQL == "" && meta.Schema != foreignSchema && !isTempSchema(meta.Schema)
}

func (r *snapshotOperationRequest) retainSnapshotUndo(ctx context.Context, target *tableMeta) error {
	ttl, err := operationRetention(r.Retention)
	if err != nil {
		return err
	}
	scope := snapshotOf(ctx)
	table := strings.TrimPrefix(metaKey(target.Schema, target.Name), metaPrefix)
	sequence := strings.TrimPrefix(seqKey(target.Schema, target.Name), metaPrefix)
	scope.metadataMu.Lock()
	// Restoring this descriptor must account for every logical object written.
	// Keep the physical row-ID high-water mark, including after undoing INSERT.
	singleTable := scope.metadata.changed[table]
	for key := range scope.metadata.changed {
		if key != table && key != sequence {
			singleTable = false
			break
		}
	}
	scope.metadataMu.Unlock()
	if !singleTable {
		return snapshotUndoUnsupported()
	}
	encoded, err := json.Marshal(snapshotUndoPublication{
		Schema: target.Schema, Table: target.Name, Key: table, Slot: snapshotMetadataSlot(table), TTL: ttl.Milliseconds(),
	})
	if err != nil {
		return err
	}
	scope.undoPublication = string(encoded)
	r.Handle = scope.id
	return nil
}

func (s *store) undoSnapshotWrite(ctx context.Context, handle string) error {
	if !snapshotMetadataID(handle) {
		return errorf(adbc.StatusInvalidArgument, "invalid undo handle")
	}
	if s.restrictedReader {
		return errorf(adbc.StatusUnauthorized, "restricted snapshot readers cannot undo writes")
	}
	if !s.snapshots {
		return undoUnavailable()
	}
	// Catalog admission avoids waiting for a full target lineage to compact
	// before we can verify and restore it. Read the fence after taking the
	// writer pin so compaction cannot change it between these steps.
	current, pin, err := s.acquireWritableSnapshot(ctx, nil)
	if err != nil {
		return err
	}
	defer pin.release()
	raw, err := s.client.HGet(ctx, snapshotCatalogKey, "p:"+handle).Bytes()
	if err == goredis.Nil {
		return undoUnavailable()
	}
	if err != nil {
		return wrapRedis(err, "undo handle is unavailable")
	}
	var saved snapshotUndoPin
	if err := json.Unmarshal(raw, &saved); err != nil {
		return errorf(adbc.StatusIO, "invalid undo pin")
	}
	if !saved.Undo || !snapshotMetadataID(saved.Root) || !snapshotMetadataID(saved.Version) || saved.Schema == "" || saved.Table == "" {
		return undoUnavailable()
	}
	source := &snapshotPin{ctx: ctx, store: s, token: handle, root: saved.Root}
	valid, err := source.control(ctx, "valid", "").Int()
	if err != nil {
		return wrapRedis(err, "failed to validate undo pin")
	}
	if valid != 1 {
		return undoUnavailable()
	}

	key := metaKey(saved.Schema, saved.Table)
	suffix := strings.TrimPrefix(key, metaPrefix)
	if _, err := resolveSnapshotMetadata(current, suffix, false); err != nil {
		return err
	}
	scope := snapshotOf(current)
	scope.metadataMu.Lock()
	owner := scope.metadata.reads[suffix]
	scope.metadataMu.Unlock()
	if owner != saved.Version {
		return stateErrorf("40001", "cannot undo: the managed table version changed after the write")
	}

	// The preimage stays pinned across processes. Read through the scoped
	// resolver and prove its directory/index layout before retaining any edges.
	prior := context.WithValue(ctx, snapshotContextKey{}, &snapshotScope{id: saved.Root, pin: source, store: s})
	image, err := s.readSnapshotMetadataString(prior, key)
	if err != nil {
		return wrapRedis(err, "failed to read the previous managed table version")
	}
	return s.publishTableUndo(current, pin, []snapshotUndoImage{{key: key, image: image}}, handle)
}

type snapshotUndoImage struct {
	key, image string
	record     rollingUndoRecord
}

func (s *store) publishTableUndo(current context.Context, pin *snapshotPin, images []snapshotUndoImage, legacyHandle string) error {
	for _, restore := range images {
		var previous tableMeta
		if err := json.Unmarshal([]byte(restore.image), &previous); err != nil || !snapshotUndoEligible(&previous) ||
			metaKey(previous.Schema, previous.Name) != restore.key {
			return errorf(adbc.StatusIO, "invalid previous managed table version")
		}
	}
	work, id, err := s.beginSnapshotWrite(current, pin)
	if err != nil {
		return err
	}
	defer s.abortSnapshot(pin, id)
	for _, restore := range images {
		if err := s.redis(work).Set(work, restore.key, restore.image, 0).Err(); err != nil {
			// Nothing has been published. A concurrent commit can retire a
			// captured descriptor's data before this workspace retains it.
			for _, candidate := range images {
				if candidate.record.Commit != "" {
					key := strings.TrimPrefix(candidate.key, metaPrefix)
					if _, checkErr := s.checkRollingUndo(current, key, candidate.record.Commit, candidate.record.Group); sqlState(checkErr) == "40001" {
						return checkErr
					}
				}
			}
			return wrapRedis(err, "failed to stage managed table undo")
		}
	}
	if legacyHandle != "" {
		encoded, err := json.Marshal(snapshotUndoPublication{Handle: legacyHandle})
		if err != nil {
			return err
		}
		snapshotOf(work).undoPublication = string(encoded)
	}
	// Publication validates the staged descriptor and fences the restore with
	// the root CAS and tracked table dependency. It also retires the undo record.
	return s.publishSnapshot(work, pin, id)
}
