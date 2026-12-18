package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"time"
)

type object map[string]any

func attr(key, value string) object {
	return object{"key": key, "value": object{"stringValue": value}}
}

func identifier(bytes int) string {
	b := make([]byte, bytes)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// OTLP/HTTP JSON encodes IDs as hex, timestamps as decimal strings and
// enum values as numbers. Construct the span from a closed set of fields.
func encodeSpan(r result) []byte {
	timestamp := func(d time.Duration) string {
		return strconv.FormatInt(r.start.Add(d).UnixNano(), 10)
	}
	code := 1 // STATUS_CODE_OK
	if r.status != complete {
		code = 2
	}
	span := object{
		"traceId": identifier(16), "spanId": identifier(8), "kind": 3,
		"name": "chat.synthetic", "status": object{"code": code},
		"startTimeUnixNano": timestamp(0), "endTimeUnixNano": timestamp(r.elapsed),
		"attributes": []object{attr("stream.outcome", names[r.status])},
	}
	if r.seen {
		span["attributes"] = append(span["attributes"].([]object), object{
			"key":   "stream.max_silence_ns",
			"value": object{"intValue": strconv.FormatInt(r.silence.Nanoseconds(), 10)},
		})
		span["events"] = []object{{"name": "first_content", "timeUnixNano": timestamp(r.first)}}
	}
	payload, _ := json.Marshal(object{"resourceSpans": []object{{
		"resource": object{"attributes": []object{attr("service.name", "inference-telemetry")}},
		"scopeSpans": []object{{
			"scope": object{"name": "stream-probe"}, "spans": []object{span},
		}},
	}}})
	return payload
}

func export(ctx context.Context, c *http.Client, r result) bool {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", "http://127.0.0.1:4318/v1/traces", bytes.NewReader(encodeSpan(r)))
	if err != nil {
		return false
	}
	req.Header.Set("Content-Type", "application/json")
	response, err := c.Do(req)
	if err != nil {
		return false
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return false
	}
	// A JSON null body unmarshals into a zero-value struct without an error.
	// Keep the pointer so only a response object can acknowledge this span.
	var ack *struct {
		Partial struct {
			Rejected json.Number `json:"rejectedSpans"`
		} `json:"partialSuccess"`
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, 4097))
	return err == nil && len(raw) <= 4096 && json.Unmarshal(raw, &ack) == nil && ack != nil &&
		(ack.Partial.Rejected == "" || ack.Partial.Rejected == "0")
}
