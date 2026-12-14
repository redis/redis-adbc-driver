//go:build driverlib

// Copyright (c) 2026 ADBC Drivers Contributors
// SPDX-License-Identifier: Apache-2.0

package main

/*
#include "adbc.h"
#include "utils.h"
#include <stdlib.h>
*/
import "C"

import (
	"strings"
	"unsafe"

	"github.com/apache/arrow-adbc/go/adbc"
)

// errorReport passes err through errToAdbcErr into a zeroed AdbcError and
// returns what a C caller reads from it: the status, message and SQLSTATE.
// The boundary tests use it because cgo is not available in _test.go files.
func errorReport(err error) (adbc.Status, string, string) {
	cerr := (*C.struct_AdbcError)(C.calloc(1, C.sizeof_struct_AdbcError))
	defer C.free(unsafe.Pointer(cerr))
	defer C.RediserrRelease(cerr)
	code := errToAdbcErr(cerr, err)
	var msg string
	if cerr.message != nil {
		msg = C.GoString(cerr.message)
	}
	state := C.GoStringN(&cerr.sqlstate[0], 5)
	return code, msg, strings.TrimRight(state, "\x00")
}
