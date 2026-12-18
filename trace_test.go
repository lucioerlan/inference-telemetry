package main

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type fakeReceiver func(*http.Request) (*http.Response, error)

func (f fakeReceiver) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestExporterAcknowledgement(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
		accept bool
	}{
		{200, `{}`, true},
		{200, `null`, false},
		{200, `{"partialSuccess":{"rejectedSpans":"0"}}`, true},
		{200, `{"partialSuccess":{"rejectedSpans":"1"}}`, false},
		{200, `{"partialSuccess":{"rejectedSpans":1}}`, false},
		{200, `invalid`, false},
		{200, strings.Repeat(" ", 4096) + "{}", false},
		{503, "{}", false},
	} {
		c := &http.Client{Transport: fakeReceiver(func(req *http.Request) (*http.Response, error) {
			defer req.Body.Close()
			if req.URL.String() != "http://127.0.0.1:4318/v1/traces" || req.Header.Get("Authorization") != "" {
				t.Fatal("trace request left the local receiver boundary")
			}
			return &http.Response{
				StatusCode: tc.status,
				Body:       io.NopCloser(strings.NewReader(tc.body)),
			}, nil
		})}
		if export(context.Background(), c, result{status: complete, start: time.Now()}) != tc.accept {
			t.Fatalf("unexpected acknowledgement for HTTP %d", tc.status)
		}
	}
}
