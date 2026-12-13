// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"testing"
)

func TestRunningWindowExtremumMatchesFrame(t *testing.T) {
	input := []Value{intValue(typeInt64, -7), nullValue(typeInt64), intValue(typeInt64, 11),
		intValue(typeInt64, 11), intValue(typeInt64, -8), nullValue(typeInt64)}
	ws := windowSet{perm: []int{1, 2, 0, 5, 3, 4}, parts: []int{0, 3, 6}}
	for _, name := range []string{"MIN", "MAX"} {
		t.Run(name, func(t *testing.T) {
			got := make([]Value, len(input))
			used, err := ws.runningWindowExtremum(context.Background(), name, typeInt64, input, got)
			if err != nil || !used {
				t.Fatalf("running mode selected %v with %v", used, err)
			}
			state := newFrameAgg(&Func{Name: name}, false, typeInt64, input, utcZone)
			for p := 0; p+1 < len(ws.parts); p++ {
				state.reset()
				for i := ws.parts[p]; i < ws.parts[p+1]; i++ {
					row := ws.perm[i]
					state.add(row, i)
					want, err := state.result()
					if err != nil || want.Null != got[row].Null || want.I != got[row].I {
						t.Fatalf("row %d got %v, want %v (%v)", row, got[row], want, err)
					}
				}
			}
		})
	}
}
