// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

const (
	arrowWideHashCommand      = "ARROW.HMGET.WIDE"
	arrowTypedInsertCommand   = "ARROW.HINSERT.TYPED"
	arrowTypedInsertIfCommand = "ARROW.HINSERT.TYPED.IF"
	arrowSegmentTopKCommand   = "ARROW.SEGMENT.TOPK"
)

// Include the required row witness in the density estimate. The module checks
// actual HASH density and bounds again; nullable or extra stored fields remain
// safe. Avoid issuing the additional command for sparse projections.
func wideArrowProjection(fields, stored int) bool {
	return fields > 12 && fields+2 <= arrowHashScanFields && 2*(fields+1) >= stored+1
}
