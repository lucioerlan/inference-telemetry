package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"
)

func TestFraming(t *testing.T) {
	content := "data: {\"choices\":[{\"delta\":{\"content\":\"λ\"}}]}\r\n\r\n"
	finish := "data: {\"choices\":[{\"finish_reason\":\"stop\"}]}\n\n"
	done := "data: [DONE]\n\n"
	for _, tc := range []struct {
		name, stream string
		want         outcome
		seen         bool
	}{
		{"with usage", ": heartbeat\n\n" + content + finish + "data: {\"choices\":[]}\n\n" + done, complete, true},
		{"unfinished", content + done, partial, true},
		{"truncated", content + finish, partial, true},
		{"no delta", finish + done, noContent, false},
		{"error", content + "event: error\ndata: {}\n\n", partial, true},
		{"late content", content + finish + content + done, protocol, true},
		{"malformed", "data: {\n\n", protocol, false},
		{"bad utf8", "data: \xff\n\n", protocol, false},
		{"too many lines", strings.Repeat(":\n", 65537), protocol, false},
		{"multiline", "data: {\"choices\":\ndata: [{\"delta\":{\"content\":\"x\"}}]}\n\n" + finish + done, complete, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := result{start: time.Now()}
			got := readEvents(iotest.OneByteReader(strings.NewReader(tc.stream)), &r)
			if got != tc.want || r.seen != tc.seen {
				t.Fatalf("got %v seen=%t", names[got], r.seen)
			}
		})
	}
}

func TestBoundary(t *testing.T) {
	if _, valid := endpoint("http://internal", false); valid {
		t.Fatal("unexpected plaintext")
	}
	if _, valid := endpoint("https://service?key=value", true); valid {
		t.Fatal("unexpected query")
	}
	for code, want := range map[int]outcome{200: partial, 302: httpError, 403: denied, 429: denied, 503: overloaded} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Location", "/redirect")
			w.WriteHeader(code)
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"canary-text\"}}]}\n\n")
		}))
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		r := run(ctx, client(), server.URL, "canary-token", "normal")
		cancel()
		server.Close()
		wire := encodeSpan(r)
		if r.status != want || !json.Valid(wire) || strings.Contains(string(wire), "canary-") {
			t.Errorf("unexpected outcome or span for %d", code)
		}
	}
}

func TestConcurrentScrapes(t *testing.T) {
	m := &registry{}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 100 {
				m.observe(result{status: complete, seen: true, first: time.Second})
				m.ServeHTTP(httptest.NewRecorder(), nil)
			}
		}()
	}
	wg.Wait()
	w := httptest.NewRecorder()
	m.ServeHTTP(w, nil)
	raw, _ := io.ReadAll(w.Result().Body)
	if !strings.Contains(string(raw), "synthetic_stream_first_content_seconds_bucket{le=\"1\"} 800\n") {
		t.Fatal("missing cumulative observations")
	}
}

func TestDeadlineBeforeFirstByte(t *testing.T) {
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	c := &http.Client{Transport: fakeReceiver(func(req *http.Request) (*http.Response, error) {
		return nil, req.Context().Err()
	})}
	r := run(ctx, c, "https://example.invalid", "fixture", "normal")
	if r.status != deadline || r.seen {
		t.Fatal("expired probe should have no first-content sample")
	}
}

func TestSingleSamplePrivacy(t *testing.T) {
	stream := "data: {\"choices\":[{\"delta\":{\"content\":\"private-placeholder\"},\"finish_reason\":\"length\"}]}\n\ndata: [DONE]\n\n"
	r := result{start: time.Now()}
	r.status = readEvents(strings.NewReader(stream), &r)
	r.elapsed = time.Since(r.start)
	m := &registry{}
	m.observe(r)
	w := httptest.NewRecorder()
	m.ServeHTTP(w, nil)
	if r.status != complete || !r.seen || strings.Contains(w.Body.String()+string(encodeSpan(r)), "private-placeholder") {
		t.Fatal("synthetic payload escaped the observation boundary or event classification failed")
	}
}
