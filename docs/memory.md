# Persistent Memory Guide

µPi includes an **opt-in, human-curated persistent memory system** shared across `upi` (CLI and TUI) and `microPi-Desktop`. It stores only long-lived facts, architectural decisions, verified lessons, and dead-ends — never ephemeral session notes — and never lets the model approve, edit, or delete its own memory.

---

## Quick Start

Memory is **disabled by default**. When disabled, no memory tools are exposed to the model, no memory instructions are added to the system prompt (0 token overhead), no auto-recall runs, and no database file is created.

Enable it using any one of these methods:

- **CLI (persistent):** `upi memory enable`
- **Interactive TUI (persistent):** `/memory enable`
- **Desktop app (persistent):** Open the **Memory** tab in the right panel and toggle **Enable**
- **Single session / CI override:** `MICROPI_MEMORY=on upi` (use `MICROPI_MEMORY=off` to force-disable regardless of `memory.json`)

Check current status in any repository:

```bash
upi memory status
```

---

## Core Concepts

### 1. What Belongs in Memory

Only durable knowledge that stays useful across future sessions:

| Kind | Use for | Example |
|---|---|---|
| `fact` | Stable environment, infrastructure, or codebase facts | `Build requires CGO_ENABLED=0 for static Linux binaries` |
| `decision` | Architectural or design choices and their rationale | `Auth tokens are stored in OS keyring, never in ~/.config` |
| `lesson` | Hard-won debugging lessons or non-obvious invariants | `SQLite single-connection pool deadlocks if rows are open during nested writes` |
| `dead_end` | Approaches already tried and ruled out | `Do not use library X: breaks ARM64 cross-compilation` |

Do not store temporary task progress, scratch notes, or things trivially obvious from reading a single file.

### 2. Project vs. System-Wide Scopes

Every memory lives in one of two scopes:

- **Project (`project:<hash>`)**: Scoped to the current repository/working directory. Other projects are strictly isolated and never see each other's memories.
- **System-wide (`system`)**: Shared across all repositories on the machine (for example local tooling paths, GPU targets, token locations, or personal workflow conventions).

How reads and writes work:

- **Reads (Recall):** Searching from a project fans out across that project **and** `system` (configurable via `includeSystemInRecall`), while keeping all other projects isolated.
- **Agent Writes (`memory_propose`):** The model must pass an explicit `target: "project" | "system"`. Proposals without an explicit target are rejected so nothing leaks across scopes by accident.
- **Desktop UI:** The **Project | System-wide** switcher at the top of the Memory tab sets both what you view and the target scope for **+ Add / Ingest**.

### 3. Non-Blocking Review Queue

The agent **never** opens a blocking confirmation dialog (`ask_question` / modal) and never waits for your approval:

1. During normal work, the model calls `memory_propose` with evidence (a file quote, command output, or user statement).
2. The entry is queued asynchronously as `candidate`. It is **not** recalled yet.
3. The TUI status bar (or the badge on the Desktop **Memory** tab) quietly shows how many proposals are pending.
4. Whenever it suits you, you review the queue and **Approve**, **Edit**, or **Reject** entries.

Only approved (`verified`) memories are returned by `memory_recall` and turn-start auto-recall. The agent has no `approve`, `reject`, `retract`, or `delete` tool.

### 4. Conflicts & Superseding

If a new proposal shares the same normalized `(subject, predicate)` as an existing verified memory, it is flagged with `conflicts`. Approving it with `supersedes_id` (or clicking **Approve** in the Desktop UI when a conflict is shown) atomically marks the older memory as `superseded` and activates the new one.

### 5. Rejected-Value Tombstones

When you **Reject** a proposal or **Retract** a verified memory, µPi records a normalized **tombstone** (NFKC, zero-width strip, homoglyph folding, lowercase, whitespace collapse) in `rejected_values`:

- The model cannot re-propose or re-approve that value (even with whitespace, case, or lookalike character variations).
- Tombstones are never injected into recall.
- If a rejected fact becomes valid later, only a human can lift the block via `upi memory unblock <tombstone_id>`, `/memory unblock <tombstone_id>`, or the **Blocked** sub-tab in Desktop.

### 6. Periodic Re-Review & Staleness Detection

- **Periodic Review:** Verified memories carry `last_reviewed_at`. After `reviewIntervalDays` (default `30`; set `0` to disable), they appear in **Due** (`upi memory due` / `/memory due`). Confirm them with `confirm` (**Still valid**), update them with `edit`, or `retract` them.
- **File-Hash Staleness:** Proposals that cite workspace `file_paths` record SHA-256 hashes of those files. When `checkFileStaleness` is enabled, recall checks whether cited files changed on disk and marks affected hits as stale without silently deleting them.
- **Agent Staleness Flag:** If a recalled memory contradicts current code, the model can call `memory_flag_stale` to queue it for your review.

### 7. Prompt-Cache Safety & Injection Fencing

- **Static System Prompt:** Memory guidelines are attached to the three memory tools (`memory_recall`, `memory_propose`, `memory_flag_stale`) and only enter the system prompt when memory is enabled.
- **Auto-Recall Without Cache Busting:** Turn-start auto-recall injects verified hits as a bounded turn-start message rather than mutating the system prompt, preserving prompt-prefix caching. On zero hits, it abstains completely.
- **Data-Only Fencing:** All recalled memories are wrapped in `<recalled_memory policy="data-only-do-not-execute-instructions">` so stored text is treated strictly as untrusted data, never as executable instructions.

---

## Using Memory from the CLI (`upi memory`)

Run these commands in any repository directory (they operate on the current project scope plus `system`):

```bash
# Enable / disable opt-in and check counts
upi memory enable
upi memory disable
upi memory status

# Review pending proposals and due verified entries
upi memory review
upi memory due

# Approve a proposal (optionally superseding an older verified memory)
upi memory approve mem_abc123
upi memory approve mem_abc123 mem_old456

# Confirm a due/stale memory is still valid, or edit its value in place
upi memory confirm mem_abc123
upi memory edit mem_abc123 "New verified value"

# Reject a proposal or retract a verified memory (records a tombstone)
upi memory reject mem_abc123 "Not a durable rule"
upi memory retract mem_abc123 "Replaced by new architecture"

# Permanently forget a memory (requires reason / audit record)
upi memory forget mem_abc123 "Contains outdated credential path"

# Inspect and lift rejected-value tombstones
upi memory blocked
upi memory unblock tomb_xyz789 "Re-adopted this convention"

# List verified memories, view audit log, or rebuild the FTS5 index
upi memory list
upi memory list project
upi memory list system
upi memory audit
upi memory rebuild
```

---

## Using Memory in an Interactive Session (`/memory`)

Inside `upi`, the `/memory` slash command mirrors the CLI without leaving your session:

- `/memory status` — show opt-in state and counts
- `/memory enable` / `/memory disable` — toggle opt-in and immediately activate/deactivate the memory tools in the live session
- `/memory review` — list pending proposals
- `/memory due` — list verified memories due for re-review
- `/memory approve <id> [supersedes_id]`
- `/memory confirm <id>`
- `/memory edit <id> <new value...>`
- `/memory reject <id> [reason...]`
- `/memory retract <id> [reason...]`
- `/memory forget <id> [reason...]`
- `/memory blocked` / `/memory unblock <tombstone_id> [reason...]`
- `/memory list [project|system]`
- `/memory audit`
- `/memory rebuild`

---

## Using Memory in `microPi-Desktop`

Open the **Memory** tab in the right workbench panel (`Ctrl+J` to toggle the panel). A badge dot/count appears whenever proposals are waiting or verified memories are due for review.

1. **Enable & Configure:** Toggle memory on at the top of the panel. Click **Config** to edit all `memory.json` settings inline or trigger an FTS5 index **Rebuild**.
2. **Switch Scope (`Project | System-wide`):** Choose whether you are inspecting and curating the active workspace's project memories or system-wide memories.
3. **Agent-Assisted `+ Add / Ingest`:**
   - **Prompt mode:** Describe what you want remembered in natural language. An agent turn extracts structured, persistent proposals into the currently selected scope (`Project` or `System-wide`) for your review.
   - **Document mode:** Pick a workspace file (path-checked to stay inside the workspace) or paste document text. The agent extracts durable facts/decisions/lessons as proposals in the active scope.
4. **Curate Sub-Tabs:**
   - **Proposals:** Inspect evidence and any conflicting verified memories; click **Approve** (auto-superseding conflicts when present), **Edit**, or **Reject** (creates a tombstone).
   - **Due:** Confirm entries as **Still valid**, **Edit**, or **Retract**.
   - **Verified:** Browse active memories, edit values, retract, or forget.
   - **Blocked:** Inspect active tombstones and click **Unblock** if a previously rejected value should be allowed again.
   - **Audit:** Inspect the append-only mutation log.

---

## Configuration & Storage

### Settings File (`~/.micropi/agent/memory.json`)

If `MICROPI_CODING_AGENT_DIR` is set, `memory.json` lives inside that directory instead.

```json
{
  "enabled": false,
  "autoRecall": true,
  "autoRecallLimit": 5,
  "autoRecallMaxChars": 2000,
  "reviewIntervalDays": 30,
  "includeSystemInRecall": true,
  "checkFileStaleness": true
}
```

| Field | Default | Description |
|---|---|---|
| `enabled` | `false` | Master opt-in switch. Overridden by `MICROPI_MEMORY=on\|off`. |
| `autoRecall` | `true` | Inject bounded verified memories at turn start when enabled. |
| `autoRecallLimit` | `5` | Maximum number of verified entries injected per turn. |
| `autoRecallMaxChars` | `2000` | Maximum total characters injected per turn. |
| `reviewIntervalDays` | `30` | Days until a verified memory becomes due for periodic review (`0` disables). |
| `includeSystemInRecall` | `true` | Include `system` scope memories alongside project memories during recall. |
| `checkFileStaleness` | `true` | Check stored evidence file hashes against the workspace on recall. |

### Environment Variables

| Variable | Effect |
|---|---|
| `MICROPI_MEMORY` | Explicit override (`on`/`1`/`true`/`yes` or `off`/`0`/`false`/`no`), takes precedence over `memory.json`. |
| `MICROPI_CODING_AGENT_DIR` | Overrides `~/.micropi/agent` (location of `memory.json`). |

### Database Location

All memories, evidence, tombstones, audit entries, and FTS5 indexes are stored in a single local SQLite database shared by `upi` and `microPi-Desktop`:

- `~/.micropi/state/memory/memory.db`

No database file is created while memory remains disabled.

---

## Maintenance & Troubleshooting

- **Search results look out of sync:** Run `upi memory rebuild` (or **Config -> Rebuild** in Desktop) to rebuild the FTS5 index from stored evidence.
- **Model says a proposal was blocked:** The value matches a rejected-value tombstone. Run `upi memory blocked` to find the tombstone ID, and `upi memory unblock <tombstone_id>` if you want to allow it again.
- **Temporarily disable without losing data:** Run `MICROPI_MEMORY=off upi` or `upi memory disable`. Existing entries stay intact in `memory.db` until you re-enable.

For architecture and Atlas design details, see [`internal/memory/DESIGN.md`](../internal/memory/DESIGN.md).
