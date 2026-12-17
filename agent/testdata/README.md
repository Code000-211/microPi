# Agent testdata

Fixtures for the agent package's tests.

- `poisoned-messages.jsonl` — a session transcript whose tool-result content is malformed in
  ways the session reader must survive; `message_type_mismatch_test.go` reads it to check the
  mismatch handling.
- `go.mod` — keeps this directory out of the agent package's build as a separate module.
