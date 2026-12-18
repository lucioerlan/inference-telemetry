package main

import (
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"
)

var buckets = [...]float64{0.05, 0.1, 0.25, 0.5, 1, 2, 5, 10, 20, 30}

type histogram struct {
	counts [len(buckets)]uint64
	total  uint64
	sum    float64
}

func (h *histogram) add(d time.Duration) {
	s := d.Seconds()
	h.sum += s
	h.total++
	for i, bound := range buckets {
		if s <= bound {
			h.counts[i]++
		}
	}
}

func (h histogram) write(w io.Writer, metric string) {
	fmt.Fprintf(w, "# TYPE %s histogram\n", metric)
	for i, bound := range buckets {
		fmt.Fprintf(w, "%s_bucket{le=\"%g\"} %d\n", metric, bound, h.counts[i])
	}
	fmt.Fprintf(w, "%s_bucket{le=\"+Inf\"} %d\n%s_sum %g\n%s_count %d\n",
		metric, h.total, metric, h.sum, metric, h.total)
}

type snapshot struct {
	runs                     [len(names)]uint64
	first, duration, silence histogram
	last                     int64
	accepted, failed         uint64
}

type registry struct {
	mu sync.Mutex
	s  snapshot
}

func (m *registry) observe(r result) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.s.runs[r.status]++
	m.s.duration.add(r.elapsed)
	if r.seen {
		m.s.first.add(r.first)
		m.s.silence.add(r.silence)
	}
	m.s.last = time.Now().Unix()
}

func (m *registry) exported(ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if ok {
		m.s.accepted++
	} else {
		m.s.failed++
	}
}

func (m *registry) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	m.mu.Lock()
	s := m.s
	m.mu.Unlock()
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	fmt.Fprintln(w, "# TYPE synthetic_stream_runs_total counter")
	for i, n := range names {
		fmt.Fprintf(w, "synthetic_stream_runs_total{outcome=%q} %d\n", n, s.runs[i])
	}
	fmt.Fprintln(w, "# TYPE synthetic_stream_last_run_timestamp_seconds gauge")
	fmt.Fprintf(w, "synthetic_stream_last_run_timestamp_seconds %d\n", s.last)
	fmt.Fprintln(w, "# TYPE synthetic_trace_exports_total counter")
	fmt.Fprintf(w, "synthetic_trace_exports_total{result=\"accepted\"} %d\n", s.accepted)
	fmt.Fprintf(w, "synthetic_trace_exports_total{result=\"failed\"} %d\n", s.failed)
	s.first.write(w, "synthetic_stream_first_content_seconds")
	s.duration.write(w, "synthetic_stream_duration_seconds")
	s.silence.write(w, "synthetic_stream_max_silence_seconds")
}
