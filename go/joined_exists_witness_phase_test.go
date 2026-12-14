// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import "testing"

func TestJoinedExistsWitnessPhasesPublishOnlyCompleteNativeLeaves(t *testing.T) {
	metrics := &arrowHashScanMetrics{}
	t.Setenv(joinedExistsNativeFirstOption, "1")
	t.Setenv(joinedExistsWitnessPhaseOption, "0")
	if observeJoinedExistsWitnesses(metrics) != nil {
		t.Fatal("observer admitted when disabled")
	}
	t.Setenv(joinedExistsWitnessPhaseOption, "1")
	t.Setenv(joinedExistsNativeFirstOption, "0")
	if observeJoinedExistsWitnesses(metrics) != nil {
		t.Fatal("observer admitted without native-first")
	}
	t.Setenv(joinedExistsNativeFirstOption, "1")
	phases := observeJoinedExistsWitnesses(metrics)
	if phases == nil {
		t.Fatal("observer declined when enabled")
	}
	phases[0] = joinedExistsWitnessPhase{complete: true, prepareCalls: 1, probePages: 3, keys: 11}
	phases[1] = joinedExistsWitnessPhase{complete: true, prepareCalls: 1, probePages: 5, keys: 0}
	phases.publish(metrics)
	if metrics.joinedExistsWitnessPhases.Load() != nil {
		t.Fatal("observer published incomplete leaf results")
	}
	phases[2] = joinedExistsWitnessPhase{complete: true, prepareCalls: 1, probePages: 7, keys: 41}
	phases.publish(metrics)
	got := metrics.joinedExistsWitnessPhases.Load()
	if got != phases {
		t.Fatal("observer did not publish completed leaves")
	}
	counters := make(map[string]int64)
	got.export(counters)
	for key, want := range map[string]int64{
		"joined_exists_witness_1_prepare_calls": 1,
		"joined_exists_witness_2_probe_pages":   5,
		"joined_exists_witness_2_keys":          0,
		"joined_exists_witness_3_keys":          41,
	} {
		if value, ok := counters[key]; !ok || value != want {
			t.Errorf("counter %s = %d, present %t, want %d", key, value, ok, want)
		}
	}
}
