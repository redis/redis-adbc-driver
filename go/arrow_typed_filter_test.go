package redis

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"testing"
	"time"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/ipc"
	"github.com/apache/arrow-go/v18/arrow/memory"
)

func TestTypedFilterMaterialization(t *testing.T) {
	r, err := readArrowHashSelectionTypes(bytes.NewReader(typedHashPayload(t, false)), []string{"a", "b", "c", "d"}, []int{0, 1, 2, 3}, 2, nil, []byte{0, 1})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Release()
	out := make([][]any, 4)
	materializeTypedFilterRows(r, []int{0, 1, 2, 3}, []byte{0, 1}, out)
	if n, ok := out[0][1].(typedFilterInteger); !ok || int64(n) != 9007199254740993 {
		t.Fatal("lost exact typed scalar")
	}
	if out[1][1] != "1.0" || out[2][1] != nil || out[3][1] != string([]byte{'a', 0, 'b'}) {
		t.Fatal("lost legacy/NULL/binary fallback")
	}
}

func TestTypedFilterRefusalRequiresDrainedReplies(t *testing.T) {
	for _, lost := range []bool{false, true} {
		t.Run(fmt.Sprint("transport-loss=", lost), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			client, server := net.Pipe()
			defer client.Close()
			wire := &arrowSearchWire{Conn: client, reader: bufio.NewReader(client), writer: bufio.NewWriter(client)}
			wire.watch(ctx)
			conn := &connectionImpl{store: &store{}}
			defer conn.arrowSearchPool.close()
			if _, err := conn.arrowSearchPool.acquire(ctx); err != nil {
				t.Fatal(err)
			}
			conn.arrowSearchPool.release(wire, true)
			done := make(chan error, 1)
			go func() {
				defer server.Close()
				reader := bufio.NewReader(server)
				for range 2 {
					args, err := readRESPArray(reader)
					if err != nil {
						done <- err
						return
					}
					if args[0] != "ARROW.HASHFILTER.TYPED" {
						done <- fmt.Errorf("wrong typed request %v", args)
						return
					}
				}
				reply := "-NOPERM typed denied\r\n-NOPERM typed denied\r\n"
				if lost {
					reply = "-NOPERM typed denied\r\n$100\r\nx"
				}
				if _, err := io.WriteString(server, reply); err != nil {
					done <- err
					return
				}
				if lost {
					done <- nil
					return
				}
				for _, key := range []string{"a", "b"} {
					args, err := readRESPArray(reader)
					if err != nil {
						done <- err
						return
					}
					if args[0] != "ARROW.HASHFILTER" || args[2] != "[]" {
						done <- fmt.Errorf("wrong binary retry %v", args)
						return
					}
					schema := arrow.NewSchema([]arrow.Field{{Name: "__key", Type: arrow.BinaryTypes.Binary}, {Name: "0", Type: arrow.BinaryTypes.Binary, Nullable: true}, {Name: "1", Type: arrow.BinaryTypes.Binary, Nullable: true}}, nil)
					b := array.NewRecordBuilder(memory.DefaultAllocator, schema)
					b.Field(0).(*array.BinaryBuilder).Append([]byte(key))
					b.Field(1).(*array.BinaryBuilder).Append([]byte("1"))
					b.Field(2).(*array.BinaryBuilder).Append([]byte("9007199254740993"))
					rec := b.NewRecordBatch()
					var payload bytes.Buffer
					w := ipc.NewWriter(&payload, ipc.WithSchema(schema))
					err = w.Write(rec)
					if err == nil {
						err = w.Close()
					}
					rec.Release()
					b.Release()
					if err != nil {
						done <- err
						return
					}
					if _, err = fmt.Fprintf(server, "$%d\r\n%s\r\n", payload.Len(), payload.String()); err != nil {
						done <- err
						return
					}
				}
				done <- nil
			}()
			scan := &arrowHashFilterScan{conn: conn, fields: []string{rowIDField, "n"}, packed: "fields", plan: "[]", kinds: []byte{0, 1}}
			keys := []string{"a", "b"}
			requests := []arrowHashRequest{scan.makeRequest(keys, []int{0}), scan.makeRequest(keys, []int{1})}
			out := make([][]any, 2)
			err := scan.fetchBatch(ctx, requests, keys, out)
			if lost {
				if err == nil || out[0] != nil || out[1] != nil {
					t.Fatalf("replayed uncertain filter: err=%v out=%v", err, out)
				}
			} else if err != nil || out[0][1] != "9007199254740993" || out[1][1] != "9007199254740993" {
				t.Fatalf("binary fallback failed: %v %v", err, out)
			}
			client.Close()
			if err := <-done; err != nil && !lost {
				t.Fatal(err)
			}
		})
	}
}
