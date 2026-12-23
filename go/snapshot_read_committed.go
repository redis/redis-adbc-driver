// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"maps"
	"slices"
)

// refreshReadCommitted takes a new statement snapshot. If the root advanced,
// it overlays the transaction's earlier private writes on that snapshot.
func (w *sqlBlockWorkspace) refreshReadCommitted(ctx context.Context) (*sqlBlockWorkspace, error) {
	src := w.scope
	s := src.store
	latest, pin, err := s.acquireSnapshotWithLifetime(ctx, context.Background(), true)
	if err != nil {
		return nil, err
	}
	keep := false
	defer func() {
		if !keep {
			pin.release()
		}
	}()
	if pin.root == src.pin.root {
		return w, nil
	}
	src.metadataMu.Lock()
	reads := maps.Clone(src.metadata.reads)
	src.metadataMu.Unlock()
	dst := snapshotOf(latest)
	for _, key := range slices.Sorted(maps.Keys(reads)) {
		if _, err := resolveSnapshotMetadata(latest, key, false); err != nil {
			return nil, err
		}
		if dst.metadata.reads[key] != reads[key] {
			return nil, stateErrorf("40001", "a dependency of an earlier managed write changed; retry the transaction")
		}
	}
	if err := w.freeze(ctx); err != nil {
		return nil, err
	}
	work, id, err := s.beginSnapshotWrite(latest, pin)
	if err != nil {
		return nil, err
	}
	defer func() {
		if !keep {
			s.abortSnapshot(pin, id)
		}
	}()

	dst = snapshotOf(work)
	src.metadataMu.Lock()
	changed := maps.Clone(src.metadata.changed)
	dirty := maps.Clone(src.metadata.dirty)
	src.metadataMu.Unlock()
	for _, key := range slices.Sorted(maps.Keys(changed)) {
		if err := s.mergeSnapshotEntry(work, src, key, src.id); err != nil {
			return nil, wrapRedis(err, "failed to carry an earlier managed write into the statement snapshot")
		}
	}
	dst.metadataMu.Lock()
	dst.metadata.changed = changed
	dst.metadata.dirty = dirty
	dst.metadataMu.Unlock()
	src.mu.Lock()
	dst.bytes, dst.writes, dst.batchedWrites = src.bytes, src.writes, src.batchedWrites
	src.mu.Unlock()
	if err := pin.valid(work); err != nil {
		return nil, err
	}
	keep = true
	return &sqlBlockWorkspace{scope: dst, targets: maps.Clone(w.targets), changed: w.changed, forked: true}, nil
}
