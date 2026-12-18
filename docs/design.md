# Signal design

[Overview](../README.md) · [Runbook](operations.md)

## What a successful stream means

The probe posts the same eight-output-token request to the logical model `chat`. It uses a monotonic clock from before request construction through the terminal event. A scanner reconstructs SSE lines across transport chunks. A blank line dispatches the accumulated data fields as one event. Comments, role-only deltas and usage records contribute elapsed time without starting the first-content timer.

```mermaid
stateDiagram-v2
    [*] --> Awaiting
    Awaiting --> Streaming: First nonempty text delta
    Streaming --> Streaming: More text
    Streaming --> Finished: Finish reason
    Finished --> Finished: Usage
    Finished --> Complete: DONE
    Streaming --> Partial: EOF or error
    Streaming --> Partial: Premature DONE
    Finished --> Partial: EOF
    Awaiting --> Empty: Finish and DONE without text
```

The parser accepts a single choice and text content. A finish reason may share the final text event. A length-limited response can be protocol-complete. Assessing answer quality, factuality and tool-call semantics requires a separate evaluation pipeline.

| Outcome | Decision |
| --- | --- |
| `complete` | Observed text, finish reason and terminal marker |
| `partial` | Explicit SSE error, early marker or clean EOF before completion |
| `empty` | Finish and terminal marker arrived without text |
| `denied` | HTTP 401, 403 or 429, or the mounted token became unreadable |
| `overloaded` | HTTP 503, which can also signal ledger unavailability |
| `http_error` | Another unexpected HTTP response, including redirects |
| `deadline` | The 15-second attempt budget expired |
| `transport` | Request or connection failure before content |
| `protocol` | Invalid content type, framing, UTF-8, JSON or unexpected choices |

Input is capped at 16 KiB of response headers, 128 KiB per event and 4 MiB per stream. A scanner read error before content is classified as transport failure and after content as partial. This includes a line too large for the scanner. A block of many short lines exceeding the event limit yields a protocol failure.

## Time without text

For each [stream with content](specs/stream-silence.md), keep the previous content timestamp and the longest gap. The parser uses a monotonic clock. It observes a gap at each nonempty text delta and once more on exit, so a missing marker or timeout still contributes its observed tail. A partial tail can underestimate how long the reader would have waited. A first and only delta followed by an immediate marker has a near-zero gap.

The probe exports the maximum as a histogram in seconds and an integer `stream.max_silence_ns` span attribute. A hundred deltas and one delta each contribute one observation. With no text, neither export includes a silence sample. The recording rule subtracts the fraction of observations in the cumulative two-second bucket from one. Rate calculations handle per-replica resets before aggregation. The warning requires ten estimated samples over ten minutes and a ratio above 20% for two consecutive minutes. This warning is independent of the completion SLO.

## Availability accounting

The source of the SLO is the [gateway's terminal counter](https://github.com/lucioerlan/inference-gateway/blob/main/src/http.js). Eligible outcomes are complete, partial, timeout, overloaded and upstream error. Denials during admission, cancellations and ledger unavailability are excluded. The SLO measures provider-bound completion. An admission outage can leave this series empty, so monitor ledger faults and synthetic failures independently.

For each job and namespace, take the per-replica rate before summing. This preserves counter-reset correction when only one pod restarts. Divide the failed rate by the positive eligible rate. A missing failure series becomes zero only for an active denominator. An idle gateway emits no ratio.

```promql
sum by (namespace, job) (
  increase(gateway_requests_total{status=~"partial|timeout|overloaded|upstream_error"}[30d])
)
/
sum by (namespace, job) (
  increase(gateway_requests_total{status=~"complete|partial|timeout|overloaded|upstream_error"}[30d])
)
```

This raw failure-fraction query needs 30 days of retention and at least one sample series from each side. Use the [zero-fill pattern](../chart/files/rules.yaml) when a deployment has never seen failures. The 30-day target permits a failure fraction of 0.005. Divide a measured fraction by 0.005 to obtain the burn multiplier.

| Alert | Windows above threshold | Rate guard | Hold |
| --- | --- | --- | --- |
| Fast burn | 1 hour and 5 minutes above 14.4× | More than 0.2 eligible requests per second over 5 minutes | 2 minutes |
| Slow burn | 6 hours and 30 minutes above 6× | More than 0.05 eligible requests per second over 30 minutes | 15 minutes |

For steady traffic, spending 14.4 times the allowance for one hour consumes about 2% of a 30-day budget. A six-hour interval at 6 times consumes 5%. With uneven traffic, evaluate the actual request counts. A new deployment may trigger before a full long window exists because Prometheus can estimate rates from fewer samples.

Gateway counters include synthetic calls. Their labels do not identify the tenant. Never subtract probe counts from gateway totals. Isolate a gateway deployment if the customer-only denominator must be exact. When combining clusters, ensure the rules execute per cluster or extend all aggregation keys consistently.

## Data boundaries

- Only the probe reads the gateway secret. A fresh file read before each sample supports projected Secret rotation. The token stays out of both trace and metric types.
- The parser discards answer fragments. Result objects retain timing, a content flag and one of nine outcomes. A probe exposes nine run counters, two export counters, one freshness gauge and three 13-series classic histograms, or 51 application series per replica before scrape metadata.
- The [OTLP encoder](../trace.go) generates random trace and span IDs. It emits a single client span with a fixed operation name, an outcome, an optional first-content event and the maximum silence attribute when text arrives. The span describes the synthetic client only. It cannot establish a parent relationship with an uninstrumented gateway.
- A queue of eight results decouples export from sampling. A full queue, rejected span or failed local POST increments the export failure counter. The Collector batches spans in memory and retries the backend for up to one minute. Local acknowledgement cannot prove durable ingestion.
- Plain HTTP to the Collector is confined to pod loopback. The backend requires mutual TLS. Network policies apply to the whole pod, so a sidecar and probe share the same egress rights. Treat both images as one trust boundary.

## Cost and sampling trade-offs

Two steady replicas produce at most about 5,760 samples per day before rollouts, restarts or one-off tests. Each request asks for eight output tokens. Add provider input charges, gateway reservation overhead and any extra provider attempts to a budget estimate. The synthetic tenant may hit an admission limit even when normal application traffic is healthy.

Fixed replica counts bound synthetic load. Scaling the probes with gateway CPU would increase traffic during an incident. The default chart spreads probes across nodes when placement permits and keeps at least one during a voluntary disruption. Each replica independently observes the same service, so two samples may reach the same backend.
