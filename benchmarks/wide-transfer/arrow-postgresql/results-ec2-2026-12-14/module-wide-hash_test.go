package ingest

import (
	"bytes"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/apache/arrow-go/v18/arrow/array"
)

// Run on a disposable, independently QPF-verified Software fixture. Unlike the
// generic adapter fixture, this test can use a verified TLS endpoint directly.
func TestRedisWideHashRead(t *testing.T) {
	address := os.Getenv("REDIS_ARROW_ADDRESS")
	if address == "" {
		t.Skip("set REDIS_ARROW_ADDRESS for an owned module-enabled fixture")
	}
	opts := Options{Address: address, Username: os.Getenv("REDIS_ARROW_USERNAME"), Password: os.Getenv("REDIS_ARROW_PASSWORD")}
	if ca := os.Getenv("REDIS_ARROW_CA"); ca != "" {
		data, err := os.ReadFile(ca)
		if err != nil {
			t.Fatal(err)
		}
		roots := x509.NewCertPool()
		if !roots.AppendCertsFromPEM(data) {
			t.Fatal("invalid fixture CA")
		}
		opts.TLS = &tls.Config{RootCAs: roots, ServerName: "localhost", MinVersion: tls.VersionTLS12}
	}
	c, err := Dial(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		t.Fatal(err)
	}
	prefix := fmt.Sprintf("%x~wide-test:{meta}:snapshot:17:rows:%x:", id, id)
	keys := []string{prefix + "1", prefix + "2", prefix + "3", prefix + "4"}
	command := func(args ...[]byte) {
		t.Helper()
		kind, reply, err := c.exchange(t.Context(), args)
		if err != nil || kind == '-' {
			t.Fatalf("native fixture command: %c%s %v", kind, reply, err)
		}
	}
	defer func() {
		for _, key := range keys {
			command([]byte("DEL"), []byte(key))
		}
	}()
	for _, width := range []int{12, 13, 24, 25, 105, 512} {
		t.Run(strconv.Itoa(width), func(t *testing.T) {
			var packed []byte
			fields := make([][]byte, width)
			for col := range width {
				name := "__rowid"
				if col > 0 {
					name = fmt.Sprintf("f%d", col)
				}
				fields[col] = []byte(name)
				packed = binary.BigEndian.AppendUint16(packed, uint16(len(name)))
				packed = append(packed, name...)
			}
			expected := make([][][]byte, 2)
			for row := range 2 {
				command([]byte("DEL"), []byte(keys[row]))
				args := [][]byte{[]byte("HSET"), []byte(keys[row])}
				expected[row] = make([][]byte, width)
				for col := range width {
					var value []byte
					switch {
					case col == 0:
						value = []byte(strconv.Itoa(row + 1))
					case col%4 == 0:
						continue
					case col%4 == 1:
						value = []byte{0, 255, 13, 10}
					case col%4 == 2:
						value = []byte{}
					default:
						value = []byte(strconv.FormatInt(9007199254740993+int64(col+row), 10))
					}
					expected[row][col] = value
					args = append(args, fields[col], value)
				}
				command(args...)
			}
			check := func() {
				t.Helper()
				r, err := c.readArrow(t.Context(), [][]byte{[]byte("ARROW.HMGET"), packed, []byte(keys[0]), []byte(keys[1]), []byte(keys[2])})
				if err != nil {
					t.Fatal(err)
				}
				defer r.Release()
				if !r.Next() {
					t.Fatal("missing Arrow batch", r.Err())
				}
				rec := r.RecordBatch()
				if rec.NumRows() != 3 || rec.NumCols() != int64(width+1) {
					t.Fatalf("unexpected shape %dx%d", rec.NumRows(), rec.NumCols())
				}
				for col := range width {
					a := rec.Column(col + 1).(*array.Binary)
					for row := range 3 {
						var want []byte
						if row < 2 {
							want = expected[row][col]
						}
						if a.IsNull(row) != (want == nil) || !a.IsNull(row) && !bytes.Equal(a.Value(row), want) {
							t.Fatalf("wrong bytes/NULL at row %d column %d", row, col)
						}
					}
				}
				if r.Next() || r.Err() != nil {
					t.Fatal("unexpected trailing IPC", r.Err())
				}
			}
			check()
			// The same field selection must work after Redis promotes to a hashtable,
			// and an unrequested value must never appear in the output.
			command([]byte("HSET"), []byte(keys[0]), []byte("unselected"), []byte(strings.Repeat("x", 65)))
			check()
		})
	}
}
