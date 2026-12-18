package main

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestContentClock(t *testing.T) {
	const delta = "data: {\"choices\":[{\"delta\":{\"content\":\"part\"}}]}\n\n"
	const role = "data: {\"choices\":[{\"delta\":{\"role\":\"assistant\"}}]}\n\n"
	const finish = "data: {\"choices\":[{\"finish_reason\":\"stop\"}]}\n\n"
	const done = "data: [DONE]\n\n"
	const usage = "data: {\"choices\":[]}\n\n"
	for _, tc := range []struct {
		name, stream string
		ticks        []int
		want         outcome
		maximum      int
	}{
		{"heartbeat and metadata", delta + ": alive\n\n" + role + delta + finish + done, []int{100, 6100, 6200}, complete, 6000},
		{"steady output", delta + delta + delta + finish + done, []int{100, 200, 300, 400}, complete, 100},
		{"late marker", delta + finish + usage + done, []int{200, 4200}, complete, 4000},
		{"truncated", delta + delta, []int{100, 150, 2150}, partial, 2000},
		{"explicit error", delta + "event: error\ndata: {}\n\n", []int{6000, 6300}, partial, 300},
		{"no text", role + finish + done, []int{6200}, noContent, 0},
		{"early failure", "data: {\n\n", []int{500}, protocol, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			next := 0
			r := result{}
			r.status = timedEvents(strings.NewReader(tc.stream), &r, func() time.Duration {
				if next >= len(tc.ticks) {
					t.Fatal("unexpected clock reset")
				}
				ms := tc.ticks[next]
				next++
				return time.Duration(ms) * time.Millisecond
			})
			if next != len(tc.ticks) || r.status != tc.want || r.silence != time.Duration(tc.maximum)*time.Millisecond {
				t.Fatalf("status %v, maximum %v, observations %v", r.status, r.silence, next)
			}
			if r.seen && r.first != time.Duration(tc.ticks[0])*time.Millisecond {
				t.Fatal("first observation moved")
			}
		})
	}
}

func TestSilenceExports(t *testing.T) {
	r := result{start: time.Now(), seen: true, first: time.Second, silence: 3 * time.Second, elapsed: 4 * time.Second, status: partial}
	m := &registry{}
	m.observe(r)
	m.observe(result{status: deadline})
	w := httptest.NewRecorder()
	m.ServeHTTP(w, nil)
	for _, sample := range []string{
		`synthetic_stream_max_silence_seconds_bucket{le="2"} 0`,
		`synthetic_stream_max_silence_seconds_bucket{le="5"} 1`,
		"synthetic_stream_max_silence_seconds_count 1",
	} {
		if !strings.Contains(w.Body.String(), sample+"\n") {
			t.Errorf("missing %s", sample)
		}
	}
	span := string(encodeSpan(r))
	if !strings.Contains(span, `"intValue":"3000000000"`) || !strings.Contains(span, "stream.max_silence_ns") {
		t.Fatal("missing integer silence attribute")
	}
	if strings.Contains(string(encodeSpan(result{status: denied})), "stream.max_silence_ns") {
		t.Fatal("missing text was counted as zero silence")
	}
}
