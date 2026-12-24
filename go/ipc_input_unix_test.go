// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0 (the "License");
// you may obtain a copy of the License at http://www.apache.org/licenses/LICENSE-2.0

//go:build darwin || linux

package redis

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
)

func TestIPCInputUnixFileHandling(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	fifo := filepath.Join(dir, "input.fifo")
	if err := syscall.Mkfifo(fifo, 0600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{dir, fifo} {
		r, err := openIPCInput(ctx, path, "stream", memory.DefaultAllocator)
		if r != nil {
			r.Release()
			t.Fatalf("accepted nonregular input %q", path)
		}
		if !isStatus(err, adbc.StatusInvalidArgument) {
			t.Fatalf("expected invalid argument for %q, got %v", path, err)
		}
	}

	mem := memory.NewCheckedAllocator(memory.DefaultAllocator)
	defer mem.AssertSize(t, 0)
	batch := ipcTestBatch(mem)
	defer batch.Release()
	path := filepath.Join(dir, "input.arrow")
	_, err := writeIPCOutput(ctx, path, "stream", mem, func() (array.RecordReader, error) {
		return array.NewRecordReader(batch.Schema(), []arrow.RecordBatch{batch})
	})
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "input-link.arrow")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	r, err := openIPCInput(ctx, link, "stream", mem)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Release()
	raw, err := r.(*ipcInputReader).file.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var flags uintptr
	var errno syscall.Errno
	if err := raw.Control(func(fd uintptr) {
		flags, _, errno = syscall.Syscall(syscall.SYS_FCNTL, fd, syscall.F_GETFL, 0)
	}); err != nil {
		t.Fatal(err)
	}
	if errno != 0 {
		t.Fatal(errno)
	}
	if flags&syscall.O_NONBLOCK == 0 {
		t.Fatal("IPC input descriptor was not opened in nonblocking mode")
	}
	if !r.Next() || !array.RecordEqual(r.RecordBatch(), batch) {
		t.Fatalf("failed to read the linked regular input: %v", r.Err())
	}
}
