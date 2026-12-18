# Detect stalls after the first delta

A stream sends text at 100 ms, emits heartbeats for six seconds, then completes successfully. The first-content metric and the success counter both look healthy. Count this case separately from a stream that emits text throughout those six seconds.

## Timing contract

- Start a silence interval only upon the first nonempty content delta. The first-content histogram owns everything before that point.
- Only nonempty content resets the clock. Ignore comments, role-only deltas, usage and finish metadata. Close the last interval at the observed terminal event, EOF or failure.
- Emit one maximum interval per stream with content, including the observed tail of interrupted streams. An incomplete tail is a lower bound. Do not record artificial zeros for streams without text.
- Bound memory independently of answer length. Carry durations into a cumulative histogram and OTLP without exporting text, event IDs or per-request labels. Preserve completion and error-budget semantics.
- Warn when at least ten observations occur in ten minutes and more than one in five have silence above two seconds, sustained for two minutes.

## Review evidence

Cover the timeline above, regular output, a delayed completion marker, early failure and a truncated stream using deterministic clocks. Include rule fixtures for sustained stalls and sparse traffic. Document the per-stream denominator and a way to distinguish a buffering proxy from slow generation.
