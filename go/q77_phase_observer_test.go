// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func TestQ77PhaseObserverGateAndNativeRefusal(t *testing.T) {
	item := func(name string) *joinItem {
		return &joinItem{base: &tableMeta{Schema: defaultSchema, Name: name}}
	}
	jp := &joinPlan{items: []*joinItem{item("date_dim"), item("catalog_returns")}}
	d := &executionDiagnostics{started: time.Now(), stages: &stageHistory{limit: 4}}
	t.Setenv(q77PhaseObserverOption, "0")
	if !newQ77PhaseObserver(d, jp).start().IsZero() {
		t.Fatal("disabled observer started a clock")
	}
	t.Setenv(q77PhaseObserverOption, "1")
	if !newQ77PhaseObserver(nil, jp).start().IsZero() ||
		!newQ77PhaseObserver(d, &joinPlan{items: []*joinItem{item("web_sales"), item("store")}}).start().IsZero() {
		t.Fatal("untracked plan started a clock")
	}
	o := newQ77PhaseObserver(d, jp)
	if o.start().IsZero() || o.arm != 4 {
		t.Fatal("physical fact ordinal was not preserved")
	}
	const refusal = "ERR Arrow HASH aggregate value exceeds fixed-point budget"
	o.fixedRefusal(errors.New(refusal), 1, 20, time.Time{})
	o.fixedRefusal(directRedisError("NOPERM"), 1, 20, time.Time{})
	if got, _ := d.stageList(); len(got) != 0 {
		t.Fatal("non-native or different failures produced a fixed refusal")
	}
	o.fixedRefusal(arrowSearchServerError(refusal), 3, 20, o.start())
	stages, dropped := d.stageList()
	if len(stages) != 1 || dropped != 0 {
		t.Fatalf("stages=%d dropped=%d", len(stages), dropped)
	}
	var stage struct {
		Plan struct {
			Kind        string `json:"kind"`
			Arm         int    `json:"arm"`
			NativePhase int    `json:"native_phase"`
			BuildNanos  int64  `json:"build_ns"`
		} `json:"plan"`
	}
	if err := json.Unmarshal(stages[0], &stage); err != nil ||
		stage.Plan.Kind != "q77_multiway_fixed_refusal" || stage.Plan.Arm != 4 ||
		stage.Plan.NativePhase != 3 || stage.Plan.BuildNanos != 20 {
		t.Fatalf("unexpected numeric receipt: %v, %v", stage, err)
	}
}
