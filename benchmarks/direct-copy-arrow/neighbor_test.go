package main

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"testing"
	"time"
)

func TestNeighborGETAccountsForRequestsDuringStall(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	res := fmt.Sprintf("$%d\r\n%s\r\n", len(neighborValue), neighborValue)
	request := neighborRESP("GET", neighborKey)
	serverDone := make(chan error, 1)
	go func() {
		for i := 0; i < 4; i++ {
			got := make([]byte, len(request))
			if _, err := io.ReadFull(server, got); err != nil {
				serverDone <- err
				return
			}
			if i == 0 {
				time.Sleep(55 * time.Millisecond)
			}
			if _, err := io.WriteString(server, res); err != nil {
				serverDone <- err
				return
			}
		}
		serverDone <- nil
	}()
	start := time.Now()
	window := startNeighborGET(&neighborConn{client, bufio.NewReader(client)}, start, 100)
	end := start.Add(50 * time.Millisecond)
	time.Sleep(time.Until(end))
	window.stopAt(end)
	result := window.finish()
	if err := <-serverDone; err != nil {
		t.Fatal(err)
	}
	if result.Scheduled != 4 || result.Sent != 4 || result.Succeeded != 4 || result.Failed != 0 {
		t.Fatalf("lost scheduled demand during stalled Redis reply: %+v", result)
	}
	if result.CompletedAfterEnd != 4 || result.SentAfterWindow == 0 || result.Latency.P99 < 50_000 ||
		len(result.LatencySamplesNS) != 4 {
		t.Fatalf("stall not recorded in latency and drain counters: %+v", result)
	}
}
