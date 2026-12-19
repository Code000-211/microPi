# Development

PiG is a Go implementation of upstream Pi. µPi retired the Pi fidelity contract on 2026-12-17. Read the repository instructions before changing behavior.

## Requirements

If PiG is already available, use the repository Skill for guided setup:

```bash
pig --skill ./.agents/skills/setup-pig
```

The Skill checks only the tools required for the selected task. It asks before installing software.

The qualified verification toolchain is:

- Go 1.27.4;
- macOS 13 or later for native macOS builds;
- Git;
- Node.js 24.22.2;
- npm 12.2.1;
- Python 3.12, and CPython 3.11 for `make test-sdk-py-311`, which `make check` runs (`PIG_SDK_PY_311` names the interpreter; the default is `python3.11`);
- Rust and Cargo 1.97.1;
- tmux 3.7 on Unix.

Use the versions pinned by the repository and CI image metadata. The root module declares Go 1.27 as its language floor, because it imports `encoding/json/v2`; the extension SDK and the other nested modules keep Go 1.26.

## Build

```bash
go build -o bin/pig ./cmd/pig
./bin/pig --version
```

Do not use `go install ./cmd/pig` in a development checkout. Keep test and candidate binaries under the repository `bin/` directory or another explicit temporary path.

After editing `coding/extension/host/subprocess/runtime-node/`, run `go generate ./coding/extension/host/subprocess` before a direct `go build`. Commit both `runtime-node.pack` and `runtime_node_digest_generated.go` with the source changes. The archive holds the same runtime files in a few solid zstd blocks (`noderuntimepack`); its generated content digest keys the immutable runtime cache. `make pig`, `make build` and `make install` regenerate it automatically. The blocks are written by the pinned zstd command at its highest level (22), like every other embedded frame (`automation/ci/install-zstd.sh` builds it; `internal/zstdblob`); a block of the archive on disk that already decodes to the same bytes is kept, so those targets need the command only after a runtime source changed. `TestNodeRuntimeArchiveMatchesSources` rejects added, removed, or changed source files that are missing from the archive.

`make generate` packs the Node runtime for this host (`make node-runtime`); vendoring Pi's runtime from the installed pinned Pi was removed with the parity apparatus. `make node-runtime-drift` fails when the pack is stale. The observation oracles (`automation/gen/regenerate-observation-oracles.sh`) are recordings under a pinned Node, not derivations. `make generate` does not re-record them, and their timestamps are not drift.

## Release version

Change the PiG release version with `make set-version VERSION=x.y.z`. Use `SET_VERSION_ARGS=--dry-run` to inspect the diff without writing files. The command updates the release pin, Standard development version, and changelog heading, then runs the version consistency tests. It preserves Go module requirements and checksums so `main` continues to resolve published dependencies between releases. It leaves Unreleased entries in place unless you pass `SET_VERSION_ARGS=--move-unreleased`.

Use `SET_VERSION_ARGS=--release-modules` only on an unpublished release branch to prepare matching nested-module pins and checksums. Publish the nested SDK tag before merging those requirements to `main`. Run `make module-publication` to check the required public tags and downloaded checksums without workspace or SDK-cache assistance. Go factory builds retain required versions and checksums for locally replaced workspace modules (D20).

`make release-notes-draft` writes draft release notes for the current release from the changelog, the bug fix ledger and the divergence records. It never overwrites an existing draft.

See [`docs/project/RELEASING.md`](https://github.com/MichaelKinsy/PiG/blob/main/docs/project/RELEASING.md) for candidate renaming and publication rules.

## Upstream mirror

PiG was ported from one pinned Pi build. The pin, the upstream mirror and the Pi comparator were removed on 2026-12-17 with the rest of the parity apparatus; PiG is maintained as its own implementation.

## Model catalog generation

The model catalog is Pi's: the data Pi's own catalog generator (`packages/ai/catalog/generate.ts`, `generate-models` before `build` in Pi) makes from live models.dev, OpenRouter, Vercel AI Gateway, NVIDIA NIM and Radius responses. It is not the frozen snapshot the published `@earendil-works/pi-ai` 1.5.2 package ships (that snapshot is the day Pi built its release). PiG commits the responses of one live fetch, `automation/gen/catalog-source/responses.tar.gz`, and `meta.json` beside it: the fetch time, every URL with its status and sha256, the sha256 of the archive, and the Pi commit whose generator is run over it (the pin) and the Pi commit of the three provider catalog files (`pi-overlay/`) that Pi main changed after the pin. The catalog now in the tree was fetched at the `fetchedAt` of that file. `cmd/gen-models` reads only that recording and is offline: `-replay-source` ports Pi's generator over it, and `-src` emits the Go catalogs from a catalog barrel and shards.

A refresh is a reviewed data change, not a side effect of a build. To refresh near the cut:

1. A live fetch replaces the recording and regenerates the Go catalogs with `cmd/gen-models` (the only step that reads the network).
2. Regenerate the committed outputs the recording feeds: the Go catalogs under `ai/catalog_records` and the files `cmd/gen-models` writes.
3. Review `git diff --stat` and the model list: models removed, models added, changed limits and prices (the diff of `ai/catalog_records` is not readable; compare `automation/gen/catalog-source/meta.json` and the fetched data with the previous commit's). A removed model that is a default (`defaultModelPerProvider`) or that a test restores from a session must be handled in that test.
4. Re-run: `go test ./ai/... ./cmd/gen-models ./coding ./coding/extension ./internal/codingagent/...`, `make test-sdk-ts`, the size rows (`TestReleaseBinarySizeGate`; the data moves the binaries), then the lane precheck. Pinned values in tests come from Pi's own tests or from the fetched data, never from the Go output. A refresh needs no test edit: a test that needs a model of fixed values uses a hand-written `zz-fixture` model.

`cmd/gen-models -src <models.generated.js> -out <file>` translates a Pi catalog barrel into Go; `automation/gen/generate-model-catalogs.sh` runs it.

The command also exposes the ported models.dev Fireworks and Qwen Token Plan generation stages. Use `--json-only --json-output <directory>` to inspect their JSON catalogs without changing the committed Go catalog. Add `--strict` to reject an Individual model list that loses a required tool-capable model before publishing output. Other upstream network-provider stages and TypeScript publication are not implemented by this mode. Without `--json-only`, this mode writes the selected stages to `-out`; use a separate output file, not the complete committed catalog.

## Primary checks

Choose the test tier by the moment, as `docs/project/test-economy.md` defines. While you iterate, run `go test ./<pkg> -run '<Tests>'`. Before a handoff commit, run the checks for the packages your change touches:

```bash
make test-changed
make lint-changed
```

`make test-changed` tests only the packages a change can affect and runs edited packages under `-race`. It keeps the `go test -json` events in `tmp/test-changed/`.

Run the deterministic main gate:

```bash
make check
```

Other focused commands include:

```bash
make build
make vet
make lint
make test
make port-lint
make docs-drift
make changelog-check
make bug-ledger-check
```

`make test` requires and exercises the Go, Node, Python, and Rust toolchains, and it fails a test group that leaves a process running. `make port-lint` runs the analyzers for porting anti-patterns, such as map key order, nil versus empty JSON and UTF-16 units, against a ratcheting baseline. `make docs-drift` checks the documentation against its sources, including every fenced code sample, `pig` command line, flag, setting key and relative link. Record each user-facing change as a `changelog.d/<lane>-<sha>.md` fragment; `make changelog-check` validates the fragments. `make bug-ledger` regenerates the public [bug fix ledger](/docs/latest/bug-ledger), and `make bug-ledger-check` fails when a fix has no entry.

A green gate is necessary but does not prove that a change is faithful. Compare observable behavior with upstream Pi and fix or document every difference.

### Live provider tests

Live provider tests skip when their required environment variables are unset or empty. Use the normal Pi provider key names, such as `OPENAI_API_KEY` and `GEMINI_API_KEY`. A supplied credential that fails authentication fails the test; it does not skip.

```bash
go test -tags live ./ai ./coding -count=1 -v
```

Read the [live-test secrets inventory](https://github.com/MichaelKinsy/PiG/blob/main/docs/testing/live-secrets.md) for every credential, the Codex OAuth-token exception, optional cloud configuration, and integration-test commands. Use an isolated home directory in CI. A credential-free run proves skip behavior, not live-provider acceptance.

The optional `Live providers` workflow runs nightly on `main` and uses the protected `live-providers` GitHub environment. It does not run on PRs or participate in required checks. Dispatch it with `gh workflow run live-providers.yml -f packages=./ai/...`. Add `-f run='<Go test regex>'` to select tests. The job summary reports which providers' live tests ran or skipped.

## Parity workflow

µPi retired the Pi fidelity contract on 2026-12-17 and removed the parity workflow with it: there is no upstream mirror to read, no divergence ledger to record in, and no paired scenarios to run. Behavior changes are reviewed against the repository's own tests.

Fix root causes instead of hiding failures with timeouts, retries, sleeps, skips, or weaker comparisons.

### Faithful, general implementations

Follow the repository `AGENTS.md` rule of the same name: keep Pi's shared data-driven paths, cite Pi's own provider-specific branches, and fix sibling defects together. Test applicable OAuth, API-key, custom-base-URL OpenAI-compatible, and no-default-model shapes; Copilot and `test-faux` alone are not enough.

## Extensions

Create an extension with the running PiG SDK staging path:

```bash
pig extension init ./my-extension --lang go
pig install ./my-extension --validate-only --json
```

A new extension API capability must reach the Go, Rust, Python, and Node bridges where applicable. Add cross-SDK conformance that can detect a missing or fabricated implementation.

See [Extensions](/docs/latest/extensions).

## Piglet applications

Define product or workflow behavior in an ordinary Piglet and Resource set. Do not add derivative-harness behavior to Stock PiG.

```bash
pig piglet validate ./my-agent.yaml
pig --piglet ./my-agent.yaml
```

See [Build a derivative harness](/docs/latest/derivative-harnesses).

## Documentation website

User documentation is authored as Markdown under `docs/site/docs/`, and `docs/site/docs/docs.json` classifies and orders every page. The website at https://pi-in-go.dev is built from these files by a separate, private hosting repository, as pi.dev is for Pi. `make docs-drift` checks the page manifest here; the installer the site serves is `docs/site/public/install.sh`.

The embedded agent reference remains under `internal/pigdocs/content/` and ships in the executable.

## Contribution requirements

Contributions use Developer Certificate of Origin 1.1 sign-off. Preserve upstream and third-party attribution. Do not claim endorsement, sponsorship, certification, or release status without recorded approval.

See the repository `.github/CONTRIBUTING.md`, `AGENTS.md`, and `RELEASING.md` files.
