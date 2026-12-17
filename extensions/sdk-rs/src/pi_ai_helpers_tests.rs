use crate::pi_ai_helpers::*;
use crate::provider::{APIKeyAuthInput, AuthContext, ProviderSignal};
use serde_json::json;
use std::sync::Arc;

#[test]
fn a_cancelled_signal_stops_the_auth() {
    let auth = env_api_key_auth("Name", &["FIRST"]);
    let signal = ProviderSignal::default();
    signal.cancel();
    let input = APIKeyAuthInput {
        ctx: AuthContext {
            env: Arc::new(|_| Ok(Some("x".into()))),
            file_exists: Arc::new(|_| Ok(false)),
        },
        credential: None,
        signal,
    };
    assert!((auth.resolve)(input).is_err());
}

#[test]
fn a_stream_the_sdk_makes_for_a_host_operation_is_not_timed() {
    let stream = crate::ModelEventStream::new();
    stream.push(json!({ "type": "done", "reason": "stop", "message": { "role": "assistant", "timestamp": 1u64 << 50 } }));
    assert!(
        stream.next().unwrap()["message"]
            .get("durationMs")
            .is_none()
    );
}

/// Pi d3398f82 (#11492): LiteLLM's pre-call check ContextWindowExceededError is a context overflow. The pattern is pinned by hand.
#[test]
fn litellm_context_window_exceeded_is_overflow() {
    let message = |stop: &str, text: &str| json!({"role": "assistant", "stopReason": stop, "errorMessage": text});
    let litellm = "400: litellm.ContextWindowExceededError: litellm.BadRequestError: litellm._pre_call_checks: Context Window exceeded for given call.";
    assert!(is_context_overflow(&message("error", litellm), None));
    assert!(!is_context_overflow(&message("stop", litellm), None));
    assert!(!is_context_overflow(
        &message(
            "error",
            "Throttling error: Context Window exceeded for given call"
        ),
        None
    ));
}

/// Pi c719d5b0 (#11572, #11537): Zhipu/Z.ai usage limit code 1308 arrives as HTTP 429 and resets after hours, so it is not retried.
#[test]
fn zhipu_usage_limit_1308_is_not_retryable() {
    for (text, want) in [
        (
            r#"429 {"error":{"code":"1308","message":"Usage limit reached for 5 hour."}}"#,
            false,
        ),
        (
            r#"429 {"error":{"code":1308,"message":"Usage limit reached"}}"#,
            false,
        ),
        (
            r#"429 {"error":{"code":"13081","message":"Too many requests"}}"#,
            true,
        ),
    ] {
        let message = json!({"role": "assistant", "stopReason": "error", "errorMessage": text});
        assert_eq!(is_retryable_assistant_error(&message), want, "{text}");
    }
}

/// Pi 9b88b94e2 packages/ai/test/retry.test.ts:106 (#12064): a gateway ends the stream with an Anthropic-style api_error event reading "Connection closed.".
#[test]
fn connection_closed_is_retryable() {
    for (text, want) in [
        (
            r#"{"type":"error","error":{"type":"api_error","message":"Connection closed."}}"#,
            true,
        ),
        (
            "Connection closed by proxy server before the response completed",
            true,
        ),
        (
            r#"{"type":"error","error":{"type":"api_error","message":"Connection closed. insufficient_quota"}}"#,
            false,
        ),
        ("The connection was closed by the user", false),
    ] {
        let message = json!({"role": "assistant", "stopReason": "error", "errorMessage": text});
        assert_eq!(is_retryable_assistant_error(&message), want, "{text}");
    }
}

/// Pi 4699b5b26 packages/ai/test/retry.test.ts:65,77 (#12128): a provider error that reports only a Node socket error code is retried; a code inside a longer identifier is not.
#[test]
fn node_socket_error_codes_are_retryable() {
    for (text, want) in [
        ("read ECONNRESET", true),
        ("connect ETIMEDOUT 140.82.113.3:443", true),
        ("write EPIPE", true),
        ("connect ECONNREFUSED 127.0.0.1:443", true),
        ("ECONNABORTED", true),
        ("Connection reset by peer", true),
        ("Invalid value EXECONNRESET", false),
        ("Unknown field ETIMEDOUTX", false),
        ("Invalid key ERR_EPIPE_ID", false),
    ] {
        let message = json!({"role": "assistant", "stopReason": "error", "errorMessage": text});
        assert_eq!(is_retryable_assistant_error(&message), want, "{text}");
    }
}

/// Pi bb1a2b3542b5 packages/ai/test/retry.test.ts (#12124): the Codex WebSocket lifetime limit, as text or as the error code, is retried; a generic connection limit is not.
#[test]
fn codex_websocket_connection_limit_is_retryable() {
    for (text, want) in [
        (
            "Codex error: Responses websocket connection limit reached (60 minutes). Create a new websocket connection to continue.",
            true,
        ),
        ("Codex error: websocket_connection_limit_reached", true),
        ("WEBSOCKET CONNECTION LIMIT REACHED", true),
        ("websocket-connection-limit-reached", true),
        ("connection limit reached", false),
        ("websocket connection limit", false),
        ("connection limit reached on the websocket", false),
        (
            "websocket connection limit reached: insufficient_quota",
            false,
        ),
    ] {
        let message = json!({"role": "assistant", "stopReason": "error", "errorMessage": text});
        assert_eq!(is_retryable_assistant_error(&message), want, "{text}");
    }
}

#[test]
fn the_default_retry_delay_cap_is_pis() {
    assert_eq!(DEFAULT_MAX_AGENT_RETRY_DELAY_MS, 60_000.0);
}
