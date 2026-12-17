package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sort"
	"sync/atomic"
	"time"

	redis "github.com/redis/go-redis/v9"
)

const neighborKey = "copy-go:{bench}:neighbor-get"
const neighborValue = "benchmark-neighbor-get-value"
const neighborIOTimeout = 5 * time.Second

func neighborRESP(args ...string) []byte {
	frame := []byte(fmt.Sprintf("*%d\r\n", len(args)))
	for _, arg := range args {
		frame = fmt.Appendf(frame, "$%d\r\n%s\r\n", len(arg), arg)
	}
	return frame
}

type neighborConn struct {
	socket net.Conn
	reader *bufio.Reader
}

func newNeighborConn(ctx context.Context, opts *redis.Options) (*neighborConn, error) {
	socket, err := (&net.Dialer{Timeout: neighborIOTimeout}).DialContext(ctx, "tcp", opts.Addr)
	if err != nil {
		return nil, errors.New("neighbor GET dial failed")
	}
	c := &neighborConn{socket: socket, reader: bufio.NewReader(socket)}
	_ = socket.SetDeadline(time.Now().Add(neighborIOTimeout))
	if _, err := socket.Write(neighborRESP("AUTH", opts.Username, opts.Password)); err != nil {
		socket.Close()
		return nil, errors.New("neighbor GET authentication write failed")
	}
	if line, err := c.reader.ReadString('\n'); err != nil || line != "+OK\r\n" {
		socket.Close()
		return nil, errors.New("neighbor GET authentication failed")
	}
	if opts.DB != 0 {
		if _, err := socket.Write(neighborRESP("SELECT", fmt.Sprint(opts.DB))); err != nil {
			socket.Close()
			return nil, errors.New("neighbor GET SELECT write failed")
		}
		if line, err := c.reader.ReadString('\n'); err != nil || line != "+OK\r\n" {
			socket.Close()
			return nil, errors.New("neighbor GET SELECT failed")
		}
	}
	if _, err := socket.Write(neighborRESP("GET", neighborKey)); err != nil || c.read() != nil {
		socket.Close()
		return nil, errors.New("neighbor GET warmup did not return the expected value")
	}
	return c, nil
}

func (c *neighborConn) read() error {
	header, err := c.reader.ReadString('\n')
	if err != nil || header != fmt.Sprintf("$%d\r\n", len(neighborValue)) {
		return errors.New("neighbor GET unexpected bulk header")
	}
	var body [len(neighborValue) + 2]byte
	if _, err := io.ReadFull(c.reader, body[:]); err != nil || string(body[:]) != neighborValue+"\r\n" {
		return errors.New("neighbor GET unexpected bulk value")
	}
	return nil
}

type latencyQuantiles struct {
	P50 float64 `json:"p50_us"`
	P95 float64 `json:"p95_us"`
	P99 float64 `json:"p99_us"`
	Max float64 `json:"max_us"`
}

func nearestRank(n, percent int) int {
	return (n*percent+99)/100 - 1
}

func latencyStats(values []time.Duration) *latencyQuantiles {
	if len(values) == 0 {
		return nil
	}
	sort.Slice(values, func(i, j int) bool { return values[i] < values[j] })
	at := func(k int) float64 { return float64(values[k]) / float64(time.Microsecond) }
	return &latencyQuantiles{at(nearestRank(len(values), 50)), at(nearestRank(len(values), 95)),
		at(nearestRank(len(values), 99)), at(len(values) - 1)}
}

type neighborGETResult struct {
	RateHz            int               `json:"offered_gets_per_second"`
	WindowSeconds     float64           `json:"window_seconds"`
	Scheduled         int               `json:"scheduled"`
	Sent              int               `json:"sent"`
	Succeeded         int               `json:"succeeded"`
	Failed            int               `json:"failed_or_unsent"`
	SentAfterWindow   int               `json:"sent_after_window"`
	CompletedAfterEnd int               `json:"completed_after_window"`
	LatencySamplesNS  []int64           `json:"latency_samples_ns,omitempty"`
	Latency           *latencyQuantiles `json:"scheduled_to_reply,omitempty"`
	SendLag           *latencyQuantiles `json:"scheduled_to_send,omitempty"`
}

type neighborRequest struct {
	scheduled time.Time
	sent      time.Time
}

type neighborReply struct {
	request neighborRequest
	end     time.Time
	ok      bool
}

type neighborWindow struct {
	start time.Time
	rate  int
	stop  chan struct{}
	// cutoff is nanoseconds relative to start, or -1 while open.
	cutoff atomic.Int64
	result chan []neighborReply
}

func neighborOffset(index, rate int) time.Duration {
	// Avoid compounding integer tick rounding and leave the first interval
	// between the window start and the first offered request.
	return time.Duration(index) * time.Second / time.Duration(rate)
}

func startNeighborGET(c *neighborConn, start time.Time, rate int) *neighborWindow {
	w := &neighborWindow{start: start, rate: rate, stop: make(chan struct{}), result: make(chan []neighborReply, 1)}
	w.cutoff.Store(-1)
	requests := make(chan neighborRequest, 1024)
	go func() {
		frame := neighborRESP("GET", neighborKey)
		defer close(requests)
		for i := 1; ; i++ {
			offset := neighborOffset(i, rate)
			scheduled := start.Add(offset)
			if delay := time.Until(scheduled); delay > 0 {
				timer := time.NewTimer(delay)
				select {
				case <-timer.C:
				case <-w.stop:
					timer.Stop()
				}
			}
			if cutoff := w.cutoff.Load(); cutoff >= 0 && offset >= time.Duration(cutoff) {
				return
			}
			sent := time.Now()
			_ = c.socket.SetWriteDeadline(sent.Add(neighborIOTimeout))
			if _, err := c.socket.Write(frame); err != nil {
				return
			}
			requests <- neighborRequest{scheduled: scheduled, sent: sent}
		}
	}()
	go func() {
		var replies []neighborReply
		failed := false
		for req := range requests {
			if !failed {
				_ = c.socket.SetReadDeadline(time.Now().Add(neighborIOTimeout))
				if c.read() != nil {
					failed = true
					c.socket.Close()
				}
			}
			replies = append(replies, neighborReply{request: req, end: time.Now(), ok: !failed})
		}
		w.result <- replies
	}()
	return w
}

func (w *neighborWindow) stopAt(end time.Time) {
	w.cutoff.Store(int64(end.Sub(w.start)))
	close(w.stop)
}

func (w *neighborWindow) finish() neighborGETResult {
	cutoff := time.Duration(w.cutoff.Load())
	end := w.start.Add(cutoff)
	r := neighborGETResult{RateHz: w.rate, WindowSeconds: cutoff.Seconds()}
	for neighborOffset(r.Scheduled+1, w.rate) < cutoff {
		r.Scheduled++
	}
	var latencies, sendLag []time.Duration
	for _, sample := range <-w.result {
		if !sample.request.scheduled.Before(end) {
			continue
		}
		r.Sent++
		sendLag = append(sendLag, sample.request.sent.Sub(sample.request.scheduled))
		if !sample.request.sent.Before(end) {
			r.SentAfterWindow++
		}
		if sample.ok {
			r.Succeeded++
			latencies = append(latencies, sample.end.Sub(sample.request.scheduled))
			if !sample.end.Before(end) {
				r.CompletedAfterEnd++
			}
		}
	}
	r.Failed = r.Scheduled - r.Succeeded
	r.Latency = latencyStats(latencies)
	r.LatencySamplesNS = make([]int64, len(latencies))
	for i, latency := range latencies {
		r.LatencySamplesNS[i] = latency.Nanoseconds()
	}
	r.SendLag = latencyStats(sendLag)
	return r
}

func sampleHashMemory(ctx context.Context, c *redis.Client, rows, samples int) (map[string]any, error) {
	samples = min(rows, samples)
	pipeline := c.Pipeline()
	sizes := make([]*redis.IntCmd, samples)
	encs := make([]*redis.StringCmd, samples)
	for i := range sizes {
		j := 0
		if samples > 1 {
			j = i * (rows - 1) / (samples - 1)
		}
		sizes[i] = pipeline.MemoryUsage(ctx, key(j), 0)
		encs[i] = pipeline.ObjectEncoding(ctx, key(j))
	}
	if _, err := pipeline.Exec(ctx); err != nil {
		return nil, fmt.Errorf("sampling HASH memory: %w", err)
	}
	var total int64
	values := make([]int64, samples)
	encodings := make(map[string]int)
	for i := range sizes {
		values[i] = sizes[i].Val()
		if values[i] <= 0 {
			return nil, errors.New("sampled HASH has no memory usage")
		}
		total += values[i]
		encodings[encs[i].Val()]++
	}
	sort.Slice(values, func(i, j int) bool { return values[i] < values[j] })
	return map[string]any{
		"samples": samples, "encoding_counts": encodings, "min_bytes": values[0],
		"p50_bytes": values[nearestRank(samples, 50)], "p95_bytes": values[nearestRank(samples, 95)],
		"max_bytes": values[samples-1], "mean_bytes": float64(total) / float64(samples),
	}, nil
}
