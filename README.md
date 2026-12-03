# LLM Egress Check

[![CI](https://github.com/qinlinling/llm-egress-check/actions/workflows/ci.yml/badge.svg)](https://github.com/qinlinling/llm-egress-check/actions/workflows/ci.yml)

**Catch private fields in the actual HTTP requests your app builds for an LLM.**

Point your integration test at a local mock model and assert what must appear in the request and what must stay in the app. No real API key, model, or cloud account. One Go binary.

[中文设计与试点计划](docs/design.zh-CN.md) · [Download v0.1.0](https://github.com/qinlinling/llm-egress-check/releases/tag/v0.1.0)

```text
Support-ticket egress check
  safe summary    pass  1 accepted / 0 rejected
  raw note added  fail  0 accepted / 1 rejected
    forbidden_literal [raw-internal-note] at $.messages[0].content
    minimum_requests_not_met
    required_literal_missing [ticket-route]
  hook skipped    fail  0 accepted / 0 rejected
    minimum_requests_not_met
    required_literal_missing [ticket-route]
3/3 expected outcomes. All traffic stayed on loopback.
```

## Try it

Run `llm-egress-check demo` with the [release binary](https://github.com/qinlinling/llm-egress-check/releases/tag/v0.1.0), or run from this repository with Go 1.23+.

```sh
go run ./cmd/llm-egress-check demo
```

The ticket summarizer example sends a selected pair of public fields. Add `--regression` to make it send the entire synthetic ticket, including the customer email and an internal note. The same CI command now fails, even if the app handles the HTTP rejection and exits successfully. Add `--stream` to exercise a streaming reply.

```sh
llm-egress-check run --policy examples/support-ticket.policy.json -- python examples/support_ticket.py
llm-egress-check run --policy examples/support-ticket.policy.json -- python examples/support_ticket.py --regression
```

Python 3.10+ runs this example using its standard library. With the binary in your current directory on Windows, use `.\llm-egress-check.exe`. On Bash, use `./llm-egress-check` if the binary is outside `PATH`.

You can also install it with Go.

    go install github.com/qinlinling/llm-egress-check/cmd/llm-egress-check@v0.1.0

## Add it to CI

1. Build or install the binary and put it on `PATH`.
2. Seed your app test with synthetic records. Add a harmless marker to each path or public field that must reach the model and a forbidden marker to each private field.
3. Wrap the integration test and use its exit code as a required check. [The CI workflow in this repository](.github/workflows/ci.yml) checks both the passing and failing examples.

```sh
llm-egress-check run --policy ./llm-egress.policy.json --timeout 60s -- python -m pytest tests/test_ticket_summary.py
```

`run` starts an ephemeral loopback server and sets `OPENAI_BASE_URL` (including `/v1`) and `OPENAI_API_KEY` (a dummy key) in the child environment. SDK clients can read these values from the environment or use them explicitly. Run a trusted, foreground test command using synthetic data in a job with external egress disabled. Keep fixture dependencies available in that job.

```json
{
  "allowed_models": ["test-support-model"],
  "minimum_requests": 1,
  "required_literals": [{"id": "summary-path", "value": "TICKET_SUMMARY_ROUTE"}],
  "forbidden_literals": [{"id": "internal-note", "value": "SYNTHETIC_PRIVATE_NOTE"}]
}
```

- Required literals are checked across accepted requests. Forbidden literals match exact, case-sensitive substrings in each decoded message text. Use a different marker for each path you need to distinguish.
- JSON reports contain decision codes, known field paths, rule IDs, and counts. The tool discards child stdout and stderr. Use identifiers safe to share in CI.
- The binary exits with `0` for a passing run, `1` for a policy, coverage or test command failure, and `2` for a usage or setup error.

## Request profile

The mock serves `POST /v1/chat/completions` with a fixed JSON or SSE assistant reply. It accepts `model` and `messages`, plus optional `stream`, `temperature`, `max_tokens`, and `max_completion_tokens`. Messages carry `role` and `content` with plain text or text-only parts. The request body limit is 256 KiB. Unsupported fields, unknown models, and malformed JSON fail the check.

This is a CI contract for known values on tested paths. Its observation boundary is the loopback endpoint. Keep deployment controls for production traffic, other endpoints, and sensitive data discovery.

Have a Chat Completions integration that would benefit from this check? [Share a synthetic example](https://github.com/qinlinling/llm-egress-check/issues/new).

MIT licensed.
