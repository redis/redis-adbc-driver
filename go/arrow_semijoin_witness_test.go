// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"bytes"
	"encoding/binary"
	"math"
	"os"
	"testing"
)

func TestMergeProjectedSemiWitnessReply(t *testing.T) {
	encode := func(member byte, vals ...int64) []byte {
		buf := []byte{member}
		for _, v := range vals {
			buf = binary.LittleEndian.AppendUint64(buf, uint64(v))
		}
		return buf
	}
	set := &semiWitnessSet{requested: map[int64]struct{}{-17: {}, 33: {}}, ranges: map[int64]semiWitnessRange{}}
	for _, input := range [][]byte{
		append(encode(0, -17, -3, 4), encode(0, 33, 12, 12)...),
		encode(0, -17, -1, math.MaxInt64),
	} {
		if err := mergeSemiWitnessReply(bytes.NewReader(input), []*semiWitnessSet{set}); err != nil {
			t.Fatal(err)
		}
	}
	if got := set.ranges[-17]; got != (semiWitnessRange{min: -3, max: math.MaxInt64}) {
		t.Fatalf("merged witness = %+v", got)
	}
	for _, invalid := range [][]byte{
		encode(1, -17, 7, 7), encode(0, -18, 7, 7), encode(0, -17, 8, 7),
		encode(0, -17, 8), append(encode(0, 33, 7, 7), encode(0, 33, 7, 8)...),
	} {
		if err := mergeSemiWitnessReply(bytes.NewReader(invalid), []*semiWitnessSet{set}); err == nil {
			t.Fatalf("accepted invalid witness %x", invalid)
		}
	}
}

func TestArrowProjectedSemiWitness(t *testing.T) {
	if os.Getenv("REDIS_ARROW_KEY_WITNESS_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_KEY_WITNESS_EXTERNAL_TEST=1 on Redis Software with ARROW.SEGMENT.KEYWITNESS")
	}
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_arrow_witness_line:k,v,l,r")
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	for _, table := range []string{"it_arrow_witness_outer", "it_arrow_witness_line", "it_arrow_witness_label"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	h.exec(`CREATE TABLE it_arrow_witness_outer AS
		SELECT x-100 AS k, CAST(1 AS BIGINT) AS v, 1 AS id FROM generate_series(0,350) s(x)
		UNION ALL SELECT NULL,1,1 UNION ALL SELECT 17,NULL,1`)
	h.exec(`CREATE TABLE it_arrow_witness_line AS
		SELECT x AS k, CAST(1 AS BIGINT) AS v, CAST('1995-01-03' AS DATE) AS l, CAST('1995-01-02' AS DATE) AS r
			FROM generate_series(-50,199) s(x)
		UNION ALL SELECT x, 2, CASE WHEN x % 2 = 0 THEN CAST('1995-01-03' AS DATE) ELSE CAST('1995-01-01' AS DATE) END,
			CAST('1995-01-02' AS DATE) FROM generate_series(-50,199) s(x)
		UNION ALL SELECT x, NULL, CAST('1995-01-03' AS DATE), CAST('1995-01-02' AS DATE) FROM generate_series(-50,199) s(x)
		UNION ALL SELECT NULL,2,CAST('1995-01-03' AS DATE),CAST('1995-01-02' AS DATE)`)
	h.exec("CREATE TABLE it_arrow_witness_label AS SELECT 1 AS id, 'label' AS label")
	const query = `SELECT l.label, COUNT(*) FROM it_arrow_witness_outer o
	JOIN it_arrow_witness_label l ON o.id=l.id
	WHERE EXISTS (SELECT 1 FROM it_arrow_witness_line a WHERE a.k=o.k AND a.v<>o.v)
		AND NOT EXISTS (SELECT 1 FROM it_arrow_witness_line b WHERE b.k=o.k AND o.v<>b.v AND b.l>b.r)
	GROUP BY l.label`
	t.Setenv("REDIS_ARROW_SEGMENT_KEY_WITNESS", "0")
	h.expectRows(query, "label|125")
	t.Setenv("REDIS_ARROW_SEGMENT_KEY_WITNESS", "1")
	h.expectRows(query, "label|125")
	if m := projectedJoinMetrics(t, h, query); m["segment_semijoin_witness_pages"] != 1 || m["segment_semijoin_witness_bytes"] != 25*500 {
		t.Fatalf("expected both witnesses from one projected page: %v", m)
	}
}
