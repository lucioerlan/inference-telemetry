# Inference Telemetry

A model can return HTTP 200 and deliver half an answer. This project observes the rest of the exchange. It measures when text reaches a client, whether the stream finishes and how quickly failed requests consume the service's reliability budget.

[Signal design](docs/design.md) · [Rollout and incident response](docs/operations.md) · [Helm](chart) · [Grafana](chart/files/dashboard.json) · [Prometheus rules](chart/files/rules.yaml)

```mermaid
flowchart LR
  subgraph Pod[Canary pod]
    P[Go stream probe] -->|OTLP JSON over loopback| C[OpenTelemetry Collector]
  end
  P -->|Synthetic chat| G[Inference Gateway]
  G -->|Server-sent events| P
  C -->|OTLP over mTLS| T[(Trace backend)]
  M[Prometheus] -->|Scrape canary| P
  M -->|Scrape gateway| G
  M --> R[Error budget rules]
  R --> A[Alertmanager]
  D[Grafana] --> M
```

The [probe](stream.go) watches one synthetic generation at a time. A successful run requires a nonempty text delta, a finish reason and a final `[DONE]` in order. The [gateway](https://github.com/lucioerlan/inference-gateway) exports its own counters for all traffic. The two perspectives help isolate failures after the provider starts responding.

## A six-second pause hidden inside a successful request

```text
  0.00 s      request sent
  0.10 s      first text
  2.10 s      heartbeat
  4.10 s      heartbeat
  6.10 s      more text, then finish
  6.20 s      [DONE]
```

The outcome is `complete`. First content took 100 ms. A reader still waited six seconds for the next word. The probe measures that pause once per answer. [Timing fixtures](silence_test.go) also cover a stalled usage trailer and a truncated connection.

## Reproduce a dropped stream

Use Go 1.24 or later and the deterministic provider from Inference Gateway. Start that repository's Compose stack and leave it running.

```sh
# In inference-gateway
docker compose up -d --build --wait
```

In this repository, run a single observation per scenario. The token is a disposable value for the local fixture. Single observations skip trace export and the metrics server.

```sh
export GATEWAY_ORIGIN=http://127.0.0.1:18081 ALLOW_HTTP=true
export TOKEN_FILE="$(mktemp)"
trap 'rm -f "$TOKEN_FILE"' EXIT
printf '%s' demo-only > "$TOKEN_FILE"
for mode in normal retry slow drop ; do
  ONCE="$mode" go run . || exit 1
done
```

| Scenario | Expected observation | What it exercises |
| --- | --- | --- |
| `normal` | `complete` | Text, finish reason, usage and completion marker |
| `retry` | `complete` | The gateway switches providers after overload |
| `slow` | `complete` with increased duration | Delayed upstream deltas |
| `drop` | `partial` after first content | A provider disconnects during generation |

The command exits nonzero on an unexpected result. The probe makes exactly one application-level request per observation. Gateway failover stays inside the gateway. Run `docker compose down` from the gateway directory to stop the fixture.

## Continuous operation

A [Helm release](docs/operations.md) deploys two replicas alongside the gateway. Every replica has a private OpenTelemetry Collector, a credential for a dedicated tenant and a network policy. The probe sends one short request every 30–35 seconds after each completed attempt. Generation has a 15-second deadline. Use a dedicated traffic budget before enabling the probe.

| Question | Signal |
| --- | --- |
| Did the provider start sending events? | `gateway_first_event_seconds` |
| How long did the client wait for text? | `synthetic_stream_first_content_seconds` |
| Did the reader wait between chunks? | `synthetic_stream_max_silence_seconds` |
| Did valid streams complete? | `gateway_requests_total` and `synthetic_stream_runs_total` |
| Is instrumentation working? | Sample freshness, scrape coverage and `synthetic_trace_exports_total` |
| How much spending is based on estimates? | `gateway_charge_microusd_total` grouped by source |

The [dashboard](chart/files/dashboard.json) shows eleven panels. [Multi-window rules](chart/files/rules.yaml) target 99.5% completion for eligible requests over 30 days. Probe failures and missing metrics have separate alerts for low-traffic periods. [Privacy boundaries](docs/design.md#data-boundaries) limit diagnostic output to timings and a fixed outcome vocabulary.

## Verification commands

```sh
go test -race ./...
helm lint --strict chart
helm template canary chart -n inference -f examples/fixture-values.yaml
promtool check rules chart/files/rules.yaml
(cd checks && promtool test rules rules.test.yaml)
```

The test sources cover fragmented UTF-8, invalid events, empty answers, concurrent scrapes, OTLP acknowledgements and idle periods. These are verification instructions. No cluster rollout, throughput measurements or test results are claimed.
