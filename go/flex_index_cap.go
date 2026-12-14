// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"strconv"
	"strings"
	"time"
)

// searchDiskCreation is the error code of Search on disk's refusal to create
// a disk index. On Redis Software 8.2.6 (Search 8.8.8) each disk index, empty
// ones included, reserves a write buffer (3 MiB) within 60% of the database's
// RAM, and FT.CREATE is refused once the next index would not fit:
// "SEARCH_DISK_CREATION Cannot create disk index: write-buffer budget exceeds
// Search disk maximum memory". 256 MiB of RAM fit 51 indexes on one shard
// (#862). FT.DROPINDEX frees the reservation at once.
const searchDiskCreation = "SEARCH_DISK_CREATION"

// isSearchDiskCreation reports whether err is a direct native
// SEARCH_DISK_CREATION reply. Only disk-index creation returns that code, so
// the reply proves both that the server runs Search on disk and that no
// index was created. A wrapped or joined error, or a transport outcome, can
// hide a lost reply, so it is never taken for one.
func isSearchDiskCreation(err error) bool {
	native, ok := err.(interface {
		error
		RedisError()
	})
	if !ok {
		return false
	}
	msg := native.Error()
	return msg == searchDiskCreation || strings.HasPrefix(msg, searchDiskCreation+" ")
}

// stateInsufficientResources is SQLSTATE 53000 (insufficient_resources).
const stateInsufficientResources = "53000"

// indexCreateError is the error of an FT.CREATE that failed with err. A
// direct SEARCH_DISK_CREATION reply becomes a resource error (53000) that
// names the cause, the number of indexes FT._LIST reports and the remedies,
// instead of an I/O error. Nothing was created, and nothing is resent. Any
// other error is wrapRedis(err, msg).
func (s *store) indexCreateError(ctx context.Context, err error, msg string) error {
	if !isSearchDiskCreation(err) {
		return wrapRedis(err, msg)
	}
	count := ""
	list, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	if indexes, listErr := s.searchDo(list, "", "FT._LIST").Slice(); listErr == nil {
		count = "; FT._LIST shows " + strconv.Itoa(len(indexes)) + " indexes"
	}
	return stateErrorf(stateInsufficientResources,
		"%s: Search on disk refused a new index: every disk index, empty ones included, reserves write buffer within the database's Search memory, and the shard has no room for another%s. Drop unused tables, reclaim retired driver indexes with `redis-adbc sweep -apply`, or give the database more RAM: %v",
		msg, count, err)
}
