# 1.1.0 · Mid-stream stalls

- The probe now exports one maximum silence sample per generation with visible text. Interrupted responses include their observed tail.
- The Helm chart ships an additional panel, recording rules and a sustained-stall warning. Budget 13 new time series per instance.
- Upgrade probe images and rules together. Missing observations on older pods can reduce the effective denominator during rollout.
- Use the [clock fixtures](silence_test.go) and [Prometheus scenarios](checks/rules.test.yaml) to verify timing and alert behavior before paging.
