// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0 (the "License");
// you may obtain a copy of the License at http://www.apache.org/licenses/LICENSE-2.0

//go:build unix

package redis

import "syscall"

const ipcInputNonblockFlag = syscall.O_NONBLOCK
