use std::sync::Mutex;

use crate::key_hint;
use crate::tui::{KeybindingDefinition, KeybindingsManager, set_host_theme, set_keybindings};
use serde_json::json;

/// The global theme and keybindings are process state: one test at a time installs them.
pub(crate) static STATE: Mutex<()> = Mutex::new(());

// Pi 9376c8d1 (#4748) hands renderers the host's keyText and keyHint on the message and entry render options (the tool render
// context is built only by the request path, which the conformance row exercises); each answers as the module function does,
// from the host's keybindings, with Pi's strings for a bound, an unbound and a multi-key id.
#[test]
fn render_options_hints_read_the_host_keybindings() {
    let _guard = STATE.lock().unwrap_or_else(|e| e.into_inner());
    crate::keybinding_hints::DARWIN.with(|darwin| darwin.set(false)); // the platform key hints are written for
    // A palette carrying the two tokens keyHint styles with: another test may have left a palette without them installed.
    set_host_theme(
        &json!({"foregrounds": {"dim": "\u{1b}[2m", "muted": "\u{1b}[90m"}, "backgrounds": {}}),
    );
    let definitions = vec![
        (
            "app.tools.expand".to_string(),
            KeybindingDefinition {
                default_keys: vec!["ctrl+o".to_string()],
                description: None,
            },
        ),
        (
            "app.session.rename".to_string(),
            KeybindingDefinition {
                default_keys: vec!["ctrl+r".to_string()],
                description: None,
            },
        ),
        (
            "tui.select.cancel".to_string(),
            KeybindingDefinition {
                default_keys: vec!["escape".to_string(), "ctrl+c".to_string()],
                description: None,
            },
        ),
    ];
    let user = vec![
        ("app.tools.expand".to_string(), vec!["ctrl+e".to_string()]),
        ("app.session.rename".to_string(), Vec::new()),
    ];
    set_keybindings(KeybindingsManager::new(definitions, user));
    let message = crate::extension::MessageRenderOptions::default();
    let entry = crate::extension::EntryRenderOptions::default();
    for (id, want) in [
        ("app.tools.expand", "ctrl+e"),
        ("app.session.rename", ""),
        ("tui.select.cancel", "escape/ctrl+c"),
    ] {
        assert_eq!(message.key_text(id), want, "message KeyText({id})");
        assert_eq!(entry.key_text(id), want, "entry KeyText({id})");
        assert_eq!(
            message.key_hint(id, "to expand"),
            key_hint(id, "to expand"),
            "message KeyHint({id})"
        );
        assert_eq!(
            entry.key_hint(id, "to expand"),
            key_hint(id, "to expand"),
            "entry KeyHint({id})"
        );
    }
    assert_eq!(entry.key_text("x.missing.id"), "");
}
