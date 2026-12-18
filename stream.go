package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

// The fixed request has no caller-provided text. Only the local fixture uses
// the other modes. No raw error strings reach the metric or trace exporters.
const requestTemplate = `{"model":"chat","stream":true,"max_tokens":8,"messages":[{"role":"user","content":"MODE"}]}`

type outcome uint8

const (
	complete outcome = iota
	partial
	noContent
	overloaded
	denied
	httpError
	transport
	protocol
	deadline
)

var names = [...]string{"complete", "partial", "empty", "overloaded", "denied", "http_error", "transport", "protocol", "deadline"}

type result struct {
	status  outcome
	start   time.Time
	elapsed time.Duration
	first   time.Duration
	seen    bool
	silence time.Duration
}

func run(ctx context.Context, client *http.Client, url, token, mode string) (r result) {
	r.start = time.Now()
	r.status = transport
	defer func() {
		r.elapsed = time.Since(r.start)
		if ctx.Err() == context.DeadlineExceeded && r.status != complete {
			r.status = deadline
		}
	}()
	body := strings.NewReader(strings.Replace(requestTemplate, "MODE", mode, 1))
	req, err := http.NewRequestWithContext(ctx, "POST", url, body)
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := client.Do(req)
	if err != nil {
		return
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case 200:
		mt, _, err := mime.ParseMediaType(res.Header.Get("Content-Type"))
		if err != nil || mt != "text/event-stream" {
			r.status = protocol
			return
		}
		r.status = readEvents(res.Body, &r)
	case 401, 403, 429:
		r.status = denied
	case 503:
		r.status = overloaded
	default:
		r.status = httpError
	}
	return
}

// Scan one bounded, LF or CRLF delimited SSE event at a time. The receiver
// never accumulates the generated answer and never reports provider strings.
func readEvents(body io.Reader, r *result) outcome {
	return timedEvents(body, r, func() time.Duration { return time.Since(r.start) })
}

// Measure reader-visible silence. Only content advances the cursor, so
// heartbeat comments and a slow provider usage trailer cannot mask a stall.
func timedEvents(body io.Reader, r *result, elapsed func() time.Duration) outcome {
	var last time.Duration
	closeGap := func(at time.Duration) {
		if r.seen {
			r.silence = max(r.silence, at-last)
		}
	}
	defer func() { closeGap(elapsed()) }()
	const eventLimit = 128 << 10
	lr := &io.LimitedReader{R: body, N: 4 << 20}
	lines := bufio.NewScanner(lr)
	lines.Buffer(make([]byte, 4096), eventLimit+1)
	var data strings.Builder
	finished, isError, size := false, false, 0
	for lines.Scan() {
		line := lines.Text()
		size += len(line) + 1
		if size > eventLimit || !utf8.ValidString(line) {
			return protocol
		}
		if line != "" {
			field, value, _ := strings.Cut(line, ":")
			value = strings.TrimPrefix(value, " ")
			switch field {
			case "event":
				isError = value == "error"
			case "data":
				data.WriteString(value)
				data.WriteByte('\n')
			}
			continue
		}
		size = 0
		if isError {
			return partial
		}
		if data.Len() == 0 {
			continue
		}
		payload := strings.TrimSuffix(data.String(), "\n")
		data.Reset()
		if payload == "[DONE]" {
			if !finished {
				return partial
			}
			if !r.seen {
				return noContent
			}
			return complete
		}
		var frame struct {
			Choices []struct {
				Delta  struct{ Content string } `json:"delta"`
				Finish *string                  `json:"finish_reason"`
			} `json:"choices"`
			Error json.RawMessage `json:"error"`
		}
		if json.Unmarshal([]byte(payload), &frame) != nil {
			return protocol
		}
		if len(frame.Error) > 0 && string(frame.Error) != "null" {
			return partial
		}
		if frame.Choices == nil || len(frame.Choices) > 1 || (finished && len(frame.Choices) > 0) {
			return protocol
		}
		if len(frame.Choices) == 1 {
			choice := frame.Choices[0]
			if choice.Delta.Content != "" {
				at := elapsed()
				closeGap(at)
				if !r.seen {
					r.first, r.seen = at, true
				}
				last = at
			}
			finished = choice.Finish != nil && *choice.Finish != ""
		}
	}
	if lr.N == 0 {
		return protocol
	}
	if lines.Err() != nil && !r.seen {
		return transport
	}
	return partial
}
