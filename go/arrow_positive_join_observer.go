// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"
	"time"
)

const nativePositiveJoinPhaseOption = "REDIS_ARROW_POSITIVE_JOIN_PHASE_OBSERVER"

// Report the first successful native positive join in each statement. A
// failed or declined read has no receipt. Request durations exclude reply
// body work, using the raw reader's existing callback clock.
type nativePositiveJoinPhase struct {
	prepare, pin, probeRequest, probeBody, groupRequest, groupBody time.Duration
	pinCalls, probeWaves, probeCommands, probePages                int64
}

func observeNativePositiveJoin(metrics *arrowHashScanMetrics) *nativePositiveJoinPhase {
	if metrics == nil || os.Getenv(nativePositiveJoinPhaseOption) != "1" {
		return nil
	}
	return &nativePositiveJoinPhase{}
}

func (p *nativePositiveJoinPhase) start() time.Time {
	if p == nil {
		return time.Time{}
	}
	return time.Now()
}

func (p *nativePositiveJoinPhase) valid(ctx context.Context, pin *snapshotPin) error {
	if p == nil {
		return pin.valid(ctx)
	}
	start := time.Now()
	err := pin.valid(ctx)
	p.pin += time.Since(start)
	p.pinCalls++
	return err
}

func (p *nativePositiveJoinPhase) recordProbe(elapsed time.Duration, pages int, replies []arrowHashReply) {
	var body time.Duration
	for _, reply := range replies {
		body += reply.decode
	}
	p.probeRequest += elapsed - body
	p.probeBody += body
	p.probeWaves++
	p.probeCommands += int64(len(replies))
	p.probePages += int64(pages)
}

func (p *nativePositiveJoinPhase) appendCounters(out map[string]int64) {
	out["segment_native_positive_prepare_ns"] = p.prepare.Nanoseconds()
	out["segment_native_positive_pin_valid_ns"] = p.pin.Nanoseconds()
	out["segment_native_positive_pin_valid_calls"] = p.pinCalls
	out["segment_native_positive_probe_request_ns"] = p.probeRequest.Nanoseconds()
	out["segment_native_positive_probe_body_ns"] = p.probeBody.Nanoseconds()
	out["segment_native_positive_probe_waves"] = p.probeWaves
	out["segment_native_positive_probe_commands"] = p.probeCommands
	out["segment_native_positive_probe_pages"] = p.probePages
	out["segment_native_positive_group_request_ns"] = p.groupRequest.Nanoseconds()
	out["segment_native_positive_group_body_ns"] = p.groupBody.Nanoseconds()
}
