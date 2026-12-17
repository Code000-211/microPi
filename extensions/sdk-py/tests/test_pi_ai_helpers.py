"""µPi-side pi-ai helper tests: the regression patterns pinned by hand from Pi's own test suite, and the process-local behaviour of the helpers."""
import pytest

import pig_sdk
from pig_sdk import pi_ai_helpers as helpers
from pig_sdk.provider import APIKeyAuthInput, AuthContext, ProviderSignal


def test_the_default_retry_delay_cap_is_pis():
    assert helpers.DEFAULT_MAX_AGENT_RETRY_DELAY_MS == 60_000


def test_litellm_context_window_exceeded_is_overflow():
    # Pi d3398f82 (#11492): the pattern is pinned by hand.
    litellm = "400: litellm.ContextWindowExceededError: litellm.BadRequestError: litellm._pre_call_checks: Context Window exceeded for given call."
    assert helpers.is_context_overflow({"role": "assistant", "stopReason": "error", "errorMessage": litellm})
    assert not helpers.is_context_overflow({"role": "assistant", "stopReason": "stop", "errorMessage": litellm})
    assert not helpers.is_context_overflow({"role": "assistant", "stopReason": "error", "errorMessage": "Throttling error: Context Window exceeded for given call"})


def test_zhipu_usage_limit_1308_is_not_retryable():
    # Pi c719d5b0 (#11572, #11537): the pattern is pinned by hand.
    for text, want in (
        ('429 {"error":{"code":"1308","message":"Usage limit reached for 5 hour."}}', False),
        ('429 {"error":{"code":1308,"message":"Usage limit reached"}}', False),
        ('429 {"error":{"code":"13081","message":"Too many requests"}}', True),
    ):
        assert helpers.is_retryable_assistant_error({"role": "assistant", "stopReason": "error", "errorMessage": text}) is want, text


def test_connection_closed_is_retryable():
    # Pi 9b88b94e2 packages/ai/test/retry.test.ts:106 (#12064): a gateway ends the stream with an Anthropic-style api_error event reading "Connection closed.".
    for text, want in (
        ('{"type":"error","error":{"type":"api_error","message":"Connection closed."}}', True),
        ("Connection closed by proxy server before the response completed", True),
        ('{"type":"error","error":{"type":"api_error","message":"Connection closed. insufficient_quota"}}', False),
        ("The connection was closed by the user", False),
    ):
        assert helpers.is_retryable_assistant_error({"role": "assistant", "stopReason": "error", "errorMessage": text}) is want, text


def test_node_socket_error_codes_are_retryable():
    # Pi 4699b5b26 packages/ai/test/retry.test.ts:65,77 (#12128): a provider error that reports only a Node socket error code is retried; a code inside a longer identifier is not.
    for text, want in (
        ("read ECONNRESET", True),
        ("connect ETIMEDOUT 140.82.113.3:443", True),
        ("write EPIPE", True),
        ("connect ECONNREFUSED 127.0.0.1:443", True),
        ("ECONNABORTED", True),
        ("Connection reset by peer", True),
        ("Invalid value EXECONNRESET", False),
        ("Unknown field ETIMEDOUTX", False),
        ("Invalid key ERR_EPIPE_ID", False),
    ):
        assert helpers.is_retryable_assistant_error({"role": "assistant", "stopReason": "error", "errorMessage": text}) is want, text


def test_codex_websocket_connection_limit_is_retryable():
    # Pi bb1a2b3542b5 packages/ai/test/retry.test.ts (#12124): the Codex WebSocket lifetime limit, as text or as the error code, is retried; a generic connection limit is not.
    for text, want in (
        ("Codex error: Responses websocket connection limit reached (60 minutes). Create a new websocket connection to continue.", True),
        ("Codex error: websocket_connection_limit_reached", True),
        ("WEBSOCKET CONNECTION LIMIT REACHED", True),
        ("websocket-connection-limit-reached", True),
        ("connection limit reached", False),
        ("websocket connection limit", False),
        ("connection limit reached on the websocket", False),
        ("websocket connection limit reached: insufficient_quota", False),
    ):
        assert helpers.is_retryable_assistant_error({"role": "assistant", "stopReason": "error", "errorMessage": text}) is want, text


def test_exports_are_on_the_package():
    for name in ("string_enum", "get_supported_thinking_levels", "clamp_thinking_level", "calculate_cost", "content_text", "get_current_tools", "get_current_system_message",
                 "get_current_system_prompt", "normalize_context", "is_retryable_assistant_error", "is_context_overflow", "env_api_key_auth"):
        assert getattr(pig_sdk, name) is getattr(helpers, name)


def test_an_aborted_signal_stops_the_auth():
    signal = ProviderSignal()
    signal.set()
    auth = helpers.env_api_key_auth("Name", ["FIRST"])
    with pytest.raises(RuntimeError):
        auth.resolve(APIKeyAuthInput(AuthContext(lambda name: "x", lambda path: False), None, signal))


def test_a_stream_the_sdk_makes_for_a_host_operation_is_not_timed():
    stream = pig_sdk.ModelEventStream()
    message = {"role": "assistant", "content": [], "stopReason": "stop", "timestamp": 2**50}
    stream.push({"type": "done", "reason": "stop", "message": message})
    assert "durationMs" not in message