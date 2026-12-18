# Rollout and incident response

[Overview](../README.md) · [Signal design](design.md)

## Before enabling synthetic traffic

1. Use a dedicated gateway tenant with its own quotas. Issue a token through your secret manager and mount it as key `token` of Secret `synthetic-gateway`. Authorize the corresponding hash in the gateway. The code expects a printable ASCII token without spaces.
2. Build the [Go image](../Dockerfile) and publish it to a trusted registry. Set `probe.image` and `collector.image` to reviewed immutable image references. The default probe name is local. Validate that the Collector distribution includes the health check extension, OTLP receiver, memory limiter, batch processor and OTLP HTTP exporter.
3. Put both workloads in the same namespace. The default canary connects to `https://gateway.inference.svc:8443` when installed in namespace `inference`. For private PKI, set `gateway.caSecret` to a Secret containing `ca.crt`. The existing Inference Gateway chart serves plain HTTP on 8080. Use the [fixture values](../examples/fixture-values.yaml) only in isolation or with verified mesh encryption. TLS termination requires a corresponding service, port and certificate.
4. Expose an OTLP/HTTP backend on `https://traces.monitoring.svc:4318`. The Collector appends `/v1/traces`. Mount Secret `synthetic-trace-client` with `ca.crt`, `tls.crt` and `tls.key`. The certificate SAN must match the configured service DNS name. Limit the client identity to exporting traces.
5. Check [policy selectors](../chart/templates/network.yaml) against the actual DNS, gateway, Prometheus and backend pods. The service and target port should match for each egress rule. Adjust DNS policy for NodeLocal DNS. Verify that the CNI enforces policies. Restrict who may create pods or attach matching labels in trusted namespaces.
6. Install Prometheus Operator CRDs and ensure its selectors include the chart's ServiceMonitor and PrometheusRule objects. Add discovery labels via `monitor.labels`. With an external scraper, disable `monitor.enabled` and install the [rules](../chart/files/rules.yaml) separately. The chart-only missing-target alerts expect ServiceMonitor labels `namespace` and `service`.

Enable the gateway's own ServiceMonitor with `monitor.enabled=true`, set its `monitor.scraperNamespace` to the Prometheus namespace and label Prometheus pods `gateway-scraper=true` for gateway network policy. Keep a single copy of the shared rule group per Prometheus evaluation domain. Multiple instances recording the same series create conflicts.

## Staged rollout

```sh
# Set PROBE_IMAGE to your reviewed registry image and digest.
helm template canary chart -n inference --set-string "probe.image=${PROBE_IMAGE:?}" > /tmp/canary-manifest.yaml
kubectl apply --dry-run=server -f /tmp/canary-manifest.yaml
helm upgrade --install canary chart -n inference \
  --set-string "probe.image=$PROBE_IMAGE" --atomic --timeout 5m
kubectl -n inference rollout status deploy/canary
kubectl -n inference port-forward service/canary 19091:9091
```

From a second terminal, request `curl -fsS http://localhost:19091/metrics`. Wait for two samples. Confirm that `synthetic_stream_last_run_timestamp_seconds` advances and that the run and handoff counters rise. The metrics service has no client authentication. Keep it private and use a local port forward for diagnostics.

Verify both gateway and canary targets in Prometheus. Import [the dashboard](../chart/files/dashboard.json) or use ConfigMap discovery through a Grafana sidecar in the release namespace. Select the intended data source and namespace. Merge the [Alertmanager fragment](../examples/alertmanager.yaml) with existing receivers and check the route using a non-paging environment.

In the trace backend, filter for service `inference-telemetry` and span `chat.synthetic`. Check timestamps and inspect the attributes. The probe emits neither authorization headers nor message bodies. Check infrastructure logging separately. Inspect the Collector's own operational telemetry for rejected and failed exports. A healthy local receiver can acknowledge data while backend ingestion fails.

## Triage

| Symptom | First investigation | Safe response |
| --- | --- | --- |
| Fast or slow burn | Compare partial, timeout and overload rates by gateway job. Check ledger errors and provider overload. | Pause changes. Isolate the affected provider before changing route weights. Avoid automatic replay of partial answers. |
| Probe fails and gateway SLO stays green | Check `denied`, `http_error`, `transport` and `deadline`. A 503 can mean ledger unavailability. | Inspect the canary tenant limit, credential rotation, DNS and gateway certificate. Keep admission policies intact. |
| First-event latency is low and first text is slow | Compare both histograms with sample counts and the incomplete-stream rate. | Inspect buffering, role-only frames and early metadata. The clocks start at different points. Subtracting p95s would be misleading. |
| Missing fleet or gateway signals | Check discovery selectors, pod restarts, ingress policy and `up`. | Restore scraping before interpreting a blank panel as recovery. |
| Trace loss | Compare local export failures with Collector queue and egress failures. | Check the backend TLS chain and client certificate. Restore connectivity before changing the queue size. Lost in-memory spans cannot be reconstructed. |
| Cost projection jumps | Compare debits grouped by `source` with the timeout rate. | Review missing usage fields and reconcile failed ledger writes using the authoritative accounting system. |

### Investigate a silence warning

Inspect `synthetic:streams_with_content:increase10m` alongside `synthetic:stall_ratio:10m` for the affected job and namespace. A blank ratio may mean no text arrived. Check failures and freshness first. Use the raw two-second bucket to investigate threshold crossings. Grafana's p95 is interpolated.

Compare a dedicated canary through the usual ingress with one pointed directly at the same gateway in a controlled namespace. Use the same model, token limit and route permissions. Charge both to the synthetic budget. A pause isolated to ingress warrants checking buffering and flush settings. Correlated pauses warrant comparing upstream timings, worker saturation and the wait for final usage. A client-side observation alone cannot identify the cause.

## Rotation and rollback

Rotate the gateway key by authorizing the new token hash before changing the Secret. Confirm successful samples from both replicas after projection catches up. Remove the previous hash only after cutover. For trace certificate or gateway CA changes, roll the Deployment to reload trust material.

For an incident caused by a release, inspect `helm history canary -n inference` and use `helm rollback canary <revision> -n inference --wait`. To stop synthetic traffic immediately, scale the canary Deployment to zero and silence only the expected fleet-coverage alert for a bounded maintenance period. Coordinate with GitOps reconciliation. Restore two replicas and verify sample freshness before ending maintenance.
