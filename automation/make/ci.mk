# SPDX-License-Identifier: MIT

# Hosted Linux jobs (the preflight job and the Linux shards) partition make check. test/ci-images checks this against the current prerequisite graph so adding a gate cannot silently omit it from CI.
# ci-preflight ci-preflight-platforms vet-native vet-platforms is the compile gate the Windows, macOS and Node loader jobs wait for, so a change that does not build or vet fails before they spend their minutes.
ci-preflight: build vet-native
ci-preflight-platforms: vet-platforms
autofix-check: ## Unit-test the derived-file autofix tool that the bookkeeping job and the autofix workflow share
	@python3 -B -m unittest discover -s automation/ci -p test_autofix.py

# ci-bookkeeping is the fail-fast job every other job waits for: the committed derived files, ledgers and policy gates that need only Go and Python (no test binaries). A stale ledger or a missing sign-off stops the run in minutes instead of after the 30-minute shards. CI runs it with make -k -j, so one failing gate does not hide the others; automation/ci/autofix-gates.txt names the gates whose remedy is make generate.
ci-bookkeeping: autofix-check piglet-strip-ids-drift sdk-bundles-drift gui-import-guard module-pins docs-drift bug-ledger-check perf-scoreboard-check
ci-startup: startup-proxies
ci-build: module-publication lint go-fix-clean race-coverage fixture-guard node-runtime-drift
# The light pull-request run (automation/ci/ci-tiers.txt) lints the whole changed files (CI sets LINT_BASE=origin/main); the full run keeps the repository-wide lint.
ci-build-pr: module-publication lint-changed go-fix-clean race-coverage fixture-guard node-runtime-drift
# Short gates share one hosted job each, so their setup is paid once. CI runs them with make -k, so one failing gate does not hide the others.
ci-checks: ci-startup ci-drift
ci-checks-pr: ci-startup ci-drift-pr
ci-toolchains: ci-race ci-integration ci-sdk ci-extensions ci-term-engines
# CI runs test-fast and test-cli in halves on separate jobs; each pair together is the whole target.
ci-test-fast: test-fast-parallel
ci-test-fast-sharded: test-fast-sharded-1
ci-test-fast-sharded-2: test-fast-sharded-2
# The light pull-request run's test-fast shard (automation/ci/ci-tiers.txt): the fast-parallel packages the change affects (TEST_BASE names the pull request's base), no -race so it runs what the full run does, and the whole ci-test-fast when the change touches go.mod, go.sum, go.work or go.work.sum or a file no package test reads.
ci-test-changed: export TEST_CHANGED_FOR := fast-parallel
ci-test-changed: export TEST_CHANGED_RACE := none
ci-test-changed: test-changed
# The allocation ratchet's own shard (automation/ci/ci-tiers.txt): the nightly's alloc-baseline for the hot packages the change touches or imports (TEST_BASE names the base). It blocks like every shard of the linux matrix (a failure fails "Linux verification" and so "CI result"). It is its own shard because a change to ai or tui makes it measure most of the hot packages, about 22 minutes, which test-fast must not carry; a change that touches none measures nothing.
ci-alloc-ratchet: alloc-baseline-changed
ci-test-cli-1: test-cli-1
ci-test-cli-2: test-cli-2
ci-test-subprocess: test-subprocess
ci-test-conformance-1: test-conformance-1
ci-test-conformance-2: test-conformance-2
ci-test-conformance-3: test-conformance-3
ci-test-conformance-4: test-conformance-4
ci-sdk: test-go-modules lint-rust test-sdk-rs lint-sdk-py test-sdk-py test-sdk-py-311 test-sdk-lisp test-sdk-ts
ci-extensions: examples-check standard-check
ci-race: test-race
ci-term-engines: test-term-engines
ci-integration: test-integration
# module-size's install proof is the one drift gate the light pull-request run leaves to the full run.
ci-drift: ci-drift-pr module-size
ci-drift-pr: port-lint any-trap perf-lint
# The Durable core conformance gate in CI: the host's npm tree linked to the pinned Pi build first (durable-contract only checks out the reference); the job picks one build with DURABLE_CONTRACT_ARGS="--impls <pi|wasm-tinygo|native> -j 4".
ci-durable-contract: durable-core-host-deps durable-contract
# The Durable conformance tooling's own Go and Node tests in CI: build the TinyGo and native core artifacts first, then require them so an absent artifact fails instead of skipping.
ci-durable-contract-test:
	$(MAKE) -C durable/core build-tinygo
	sh durable/core/budget/build-native.sh
	DURABLE_CONTRACT_REQUIRE_BUILDS=1 $(MAKE) durable-contract-test

# ci-chord-tui runs the terminal surface's tests under the Node on the PATH, which must be 26.5.1 or later (the sandbox's floor): CI sets
# CHORD_REQUIRE_TUI_NODE, so a Node that is too old fails them rather than skipping them (Pi skips; the Go suite must not hide them).
ci-chord-tui:
	CHORD_TUI_NODE="$$(command -v node)" CHORD_REQUIRE_TUI_NODE=1 go test -count=1 ./chord/nextnode/tui

# ci-chord-web runs the web surface's tests in a real Chromium (the page, React hooks, language, stylesheets, and the reload suite's rows
# with the delegate test: reload_*_test.go, app_delegate_test.go) and the React stores under the Node on the PATH. CI sets CHORD_REQUIRE_CHROMIUM, so a missing browser fails them rather than skipping them.
# The page tests of the reference web client of plugin views (examples/ui-view-web, TestPage*) run in the same Chromium under the same rule.
ci-chord-web:
	CHROMIUM_BIN="$${CHROMIUM_BIN:-$$(command -v google-chrome-stable || command -v google-chrome || command -v chromium || command -v chromium-browser)}" CHORD_REQUIRE_CHROMIUM=1 \
		go test -count=1 ./chord/nextnode/app -run '^Test(React|ThePagesLanguage|APage|AChangeOfBaseCode|AReload|ARollout|AJobRunning|AServerPluginsObject)'
	go test -count=1 ./chord/nextnode/surfaces -run '^TestReact'
	CHROMIUM_BIN="$${CHROMIUM_BIN:-$$(command -v google-chrome-stable || command -v google-chrome || command -v chromium || command -v chromium-browser)}" CHORD_REQUIRE_CHROMIUM=1 \
		go test -count=1 ./examples/ui-view-web -run '^TestPage'

.PHONY: ci-chord-tui ci-chord-web

test-fast: test-prereqs
	@./automation/ci/test-grouped.sh fast

test-cli: test-prereqs
	@./automation/ci/test-grouped.sh cli

test-fast-parallel: test-prereqs
	@./automation/ci/test-grouped.sh fast-parallel

test-fast-sharded: test-prereqs
	@./automation/ci/test-grouped.sh fast-sharded

test-fast-sharded-1: test-prereqs
	@./automation/ci/test-grouped.sh fast-sharded 1 2

test-fast-sharded-2: test-prereqs
	@./automation/ci/test-grouped.sh fast-sharded 2 2

test-cli-1: test-prereqs
	@./automation/ci/test-grouped.sh cli 1 4

test-cli-2: test-prereqs
	@./automation/ci/test-grouped.sh cli 5 8

test-subprocess: test-prereqs
	@./automation/ci/test-grouped.sh subprocess

test-conformance: test-prereqs
	@./automation/ci/test-grouped.sh conformance

# CI runs the conformance shards in four jobs of five; the four ranges together are test-conformance. The shards run one after another, each as its own go test process under go test's 10-minute package limit (automation/ci/test-shard-weights.txt packs them, generated by automation/ci/shard-pack.py from measured timings); the processes share the extension cells (testenv.SharedCellCacheDir). On GitHub's 4-CPU runner two jobs of ten took 45 to 48 minutes warm and hit the 60-minute limit cold (runs 44870314130 and 44880357753); four jobs of five keep every job under 50% of the 60-minute limit warm and under 44 minutes cold.
test-conformance-1: test-prereqs
	@./automation/ci/test-grouped.sh conformance 1 5

test-conformance-2: test-prereqs
	@./automation/ci/test-grouped.sh conformance 6 10

test-conformance-3: test-prereqs
	@./automation/ci/test-grouped.sh conformance 11 15

test-conformance-4: test-prereqs
	@./automation/ci/test-grouped.sh conformance 16 20

.PHONY: ci-durable-contract ci-durable-contract-test ci-preflight ci-test-changed ci-bookkeeping autofix-check ci-startup ci-build ci-build-pr ci-checks ci-checks-pr ci-toolchains ci-test-fast ci-test-fast-sharded test-fast-sharded-1 test-fast-sharded-2 ci-test-fast-sharded-2 ci-test-cli-1 ci-test-cli-2 ci-test-subprocess ci-test-conformance-1 ci-test-conformance-2 ci-test-conformance-3 ci-test-conformance-4 ci-sdk ci-extensions ci-race ci-term-engines ci-integration ci-drift ci-drift-pr test-fast test-fast-parallel test-fast-sharded test-cli test-cli-1 test-cli-2 test-subprocess test-conformance test-conformance-1 test-conformance-2 test-conformance-3 test-conformance-4
