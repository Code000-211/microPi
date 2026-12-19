# Test audit: parity suite findings and placement options

Status: draft (Slice-6). Facts verified read-only against the tree on this
commit; numbers cite their source. The final placement decision belongs to the
user; this memo presents data and options, not a unilateral change.

## 1. What parity is and what it protects

- **Fidelity contract.** PiG is Pi rebuilt in Go. `.upstream/pin` names the exact
  build targeted: `ref=v1.6.0`, `commit=faac585884ae2c013a6b1400f3e9e77f10b34bac`.
  It is the one committed setting; it changes only via `make pin-bump`, which
  regenerates every derived file. README_PIG.md states the contract directly:
  "If PiG behaves differently from Pi, that is either a bug or a documented
  divergence."
- **Scenario suite.** 1,034 canonical TOML scenarios under
  `test/parity/scenarios/<family>/` (28 families; the generated coverage report
  counts 1,034 parity scenarios). Each runs PiG and the pinned Pi through
  `test/parity/runner` with isolated homes, tmux servers and equal-length
  working copies, then compares observable output.
- **Divergence ledger.** `docs/parity/DIVERGENCES.md` holds 157 active records
  and 56 retired ones. Every active record requires a `// pig divergence (D<N>)`
  call-site marker, parity coverage or an explicit allowance, and an owner
  approval line binding the record's text (`SCRUTINIZED:approved <date>
  text-sha256:<16 hex>`). Three gates in `make check` enforce this:
  `divergence-consistency`, `divergence-quality`, `divergence-guard` (fails on
  hidden divergences with no ledger entry).
- **Port-map enforcement.** `test/parity/generated/coverage.md`, generated from
  1,166 PORT_MAP entries: 1,046/1,049 intended-portable entries ported (99.7%),
  828/1,046 behaviorally verified (79.2%), 218 untested. `port-map-drift` and
  `coverage-drift` are in `check-core`, so a port that loses evidence fails the
  gate.
- **Project rules.** AGENTS.md: "Keep PiG's behavior where µPi does not change
  it: PiG matches Pi, and its parity tests check that," and "Always ask before
  removing functionality or code that appears intentional."

## 2. What it costs

| Target | Placement | Measured / bounded cost |
|---|---|---|
| `parity-fast` | in `make check` (`check: module-publication check-core parity-fast`) | `PARITY_TIMEOUT` default 20m; one strict PiG/Pi pair per hermetic scenario, shardable via `PARITY_SHARD=N/M`. No measured duration is committed in the repo; ~10–20% of the `make check` gate is an audit estimate, not a measured figure. |
| `parity-live` | `release-check` only (plus nightly-adjacent groups) | Measured 2026-10-13 (Makefile comment): 774 scenarios, 2,522 s wall (~42 min), durations summing 9,278 s (mean 12.0 s, p50 5.9 s, p90 27.3 s, p99 88.1 s, longest 269 s). Timeout 90m. |
| `release-check` | release | `parity-live` + `parity-perf` + `test-timing` + `piglet-strip-matrix` (2,610 s / 43.5 min in default mode) + divergence/coverage delta gates. Release-only by design. |
| `make test` | prerequisite of `check-core` | removed (2026-12-17): `parity-deps` no longer exists — the parity apparatus was retired (§6) — and `make test` no longer builds the oracle. The oracle-dependent conversions above (P1) went with the removal. |

The dominant cost in the everyday loop is the `parity-deps` prerequisite, not
the parity-fast run itself.

## 3. Placement options

| Option | Change | Pros | Cons |
|---|---|---|---|
| **A. Keep as-is** | `parity-fast` stays in `make check`; `parity-live` stays release-only | Fidelity contract checked on every pre-commit gate; no policy change; drift gates already catch evidence loss | Pays the parity cost on every `make check` run |
| **B. Demote to nightly/release** | Remove `parity-fast` from `make check`; keep it as a CI/nightly job and in `release-check` | `make check` and `make test` loops get faster immediately; behavioral parity still gated nightly and at release | A behavior regression can land between nightly runs; weakens the "parity tests check that" rule in AGENTS.md until CI catches it |
| **C. Retire scenario families** | Delete selected families from `test/parity/scenarios/` | Removes their runtime from every tier | **Data does not support it:** the pin is actively tracked (v1.6.0, refreshed via `pin-bump`), all 157 active divergences are owner-approved, porting is at 99.7%, and AGENTS.md requires asking before removing intentional functionality. Retirement would silently narrow the fidelity contract. |

**Recommendation:** Option A, with B as the fallback if the in-flight speed
analysis shows `parity-fast` remains a meaningful fraction of the loop after
the `make test`/`parity-deps` fix. Nothing in the data supports option C.
The final placement is the user's decision; this memo does not change any
Makefile target.

## 4. Tiered loop recommendation

Measured on this machine (12 CPU / 23 GiB, disk-backed /tmp): full scheduler
default run 892 s (14 m 52 s) up to the first failing group; the committed
artifacts put the complete serial shard workload at ~9,000 s (~2.5 h) when
every group runs.

| Tier | Command | Duration | Notes |
|---|---|---|---|
| Inner loop (per edit) | `go test ./<pkg> -run '<Tests>'`; `make dev` | seconds–~2 min | matches docs/project/test-economy.md |
| Session gate (before handoff) | `make test-warm` once per session/after lock changes, then `make test-changed` (+ `make lint-changed`) | minutes | only affected packages, `-race` on edited ones, JSON timings in `tmp/test-changed/` |
| Full local suite | `TMPDIR=$HOME/tmp/pig-audit ./automation/ci/test-grouped.sh` (or `make test` once prereqs are installed) | ~15 min to first failing group; full run needs §5 P1/P2 fixes | always set TMPDIR off any tmpfs |
| Pre-commit / CI | `make check` (incl. `parity-fast`) | unchanged | parity placement per §3 |
| Nightly | stress/race/fuzz tiers (`test-grouped.sh stress`) | bounded by nightly workflow | |

Promotion trigger between tiers: none needed — parity placement is gate-level
(§3), not scenario-family-level.

## 5. Audit results (2026-12-17, this machine)

### Baseline (`tmp/test-audit/baseline.md`)

- Full scheduler run: 892 s, no hang, no OOM — but it **aborted after the
  first group**: `test-grouped.sh` runs `set -euo pipefail` and calls
  `run_group fast-parallel` bare, so the first failing group kills the script;
  sharded, fault, cli-shard and serial groups never execute locally. The user's
  "15 min when it succeeds" is this run; "sometimes deadlocks" is memory
  exhaustion (below), not a lock deadlock alone.
- fast-parallel wave: 84 FAIL / 284 ok packages, 345 failing tests:
  - ~50 packages **env-missing**: parity oracle, `.upstream/current` mirror
    (`make upstream-mirror`), pinned zstd 1.5.5, Xvfb, npm oracles.
  - ~14 **stale tests**: committed-artifact drift (ci-images guards, piglet
    schema ids, pig→upi rename, `xdg/pig` vs `xdg/micropi`, configroot
    `"/pig"→"/micropi"` ReplaceAll broken by the scheduler's own
    `pig-tests.*` scratch path).
  - 8 **code-broken, filing-worthy**: agent-dir-guard violation (memoryext
    wrote `pig-home/state/memory/memory.db`), os.Symlink guard, tlsdistrust
    hook (4 pkgs), AuthEvent `device_code` gap, `pig_strip_mcp` still links
    mcp, compaction StripActiveFilesRestoration corruption, sessionscale token
    mismatch (deterministic).
  - 2 **flaky-suspect**: plugins flood test (node subprocess crash), subagents
    scoped-waiter test.

### µPi e2e suite (`tests/e2e`, `tmp/test-audit/e2e-fixes.md`)

10 deterministic failures (zero flakes over 3x reruns). 9 fixed — all stale
tests whose expectations drifted from intentional behavior (version string,
skip_verify gate 218301b0d, read dedup dc21161bf, goal verifier rename
aaddeec43, NO_COLOR env leak in the harness). 1 left failing deliberately:
`TestT2_F17_InstallScriptRejectsUnknownArgsCleanly` — genuine product gap
(`install.sh` silently ignores unknown flags); product change is the user's
call.

### Deadlocks: root causes and fixes applied

1. **WSL memory exhaustion (primary)**: 15 GiB box, swap saturated, test
   scratch on the /tmp ramdisk; `FAST_PARALLEL=12` + N concurrent worktree
   builds (worktrees bypass the checkout flock, each with its own cargo
target) OOM-killed the machine twice. Mitigated (23 GiB, disk /tmp);
   permanent fixes pending (P4 below).
2. **Checkout flock silent infinite wait** — fixed: bounded retry with holder
   named (`test-grouped.sh`, new `test/ci-images/checkout_lock_test.go`).
3. **Unbounded cargo/cell-cache waits** — fixed: ctx-threaded rust cell
   builds, bounded cell-cache claim.
4. **Unbounded oracle/tmux subprocess waits** — fixed: `CommandContext` at all
   audited sites; tmux commands bounded at 30 s.
5. **Reaper gaps** — fixed: cwd-based matching, foreign-owner reporting,
   reap wired into integration-tests.sh.

### Applied in this checkout (uncommitted, 56 files)

- Deadlock hardening (33 files + 1 new test) — see `tmp/test-audit/u8-verify.md`.
- Oracle soft-gate: 13 sites across pipeline-diff, mermaid, evalsuites, ai,
  agent, coding/cli, extension-host/subprocess now skip cleanly without the
  oracle; `PIG_REQUIRE_PI_ORACLE=1` still fails them — see
  `tmp/test-audit/u9-verify.md`.
- e2e test fixes (5 files in `tests/e2e/`).

### Pending / user decisions

| # | Item | Why it waits |
|---|---|---|
| P1 | Finish oracle conversion (~190 `./ai` tests, ~12 configschema sites), then drop `parity-deps` from `make test` | Mechanical but large; half-done it makes fresh-machine runs worse |
| P2 | Scheduler continue-on-fail (env-gated, e.g. `PIG_TEST_CONTINUE_ON_FAIL=1`) so local runs reach all groups | Changes fail-fast behavior; CI may want to keep aborting |
| P3 | The 8 code-broken packages: fix now vs file issues | Product-code changes; user decides |
| P4 | Memory-aware parallelism: size `FAST_PARALLEL` off available RAM, not cores; share one cargo target across worktrees or serialize builds | Design change to the scheduler |
| P5 | `install.sh` unknown-flag validation (product gap) | Product change |
| P6 | `coding/cli/doctor.go:186` gosec G204 missing `//nolint` (pre-existing, fails `make check`) | Unrelated one-liner, bundled here for awareness |

### Parity placement decision

Data supports **Option A (keep as-is)**: parity scenarios never run in the
local 15-min loop (zero scenario cost there), the pin is actively tracked, and
all divergences are approved. The local-loop speed problem is the
`parity-deps` prerequisite and the scheduler issues above, not `parity-fast`.
If P1 lands and `make check` still feels heavy, Option B (demote `parity-fast`
to nightly) is the fallback. Final placement: user's decision.

## 6. Decision (2026-12-17)

The user retired the parity apparatus entirely, superseding the §3 options
table (and its Option A recommendation). Removed: the scenario suite and the
parity runner, the pin and upstream mirror, the divergence and port-map gates,
the oracle tests, and the parity CI jobs. The fidelity contract ("PiG matches
Pi, checked by parity tests") is retired with them: upstream divergence made
it moot.

The audit data above is kept as the historical record of what the apparatus
cost. Of the pending items, P1 (oracle conversion, then drop `parity-deps`)
is moot with the removal; P2–P6 are scheduler or product findings and stand
on their own.