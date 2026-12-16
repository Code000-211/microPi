# Bug Ledger

## Process Deviations (verification session)

- (a) Harness gap: implementer subagent committed in-place on a main-repo branch (formal/t1-lake-scaffold) because the harness reported no isolated git worktree existed at spawn time (workspace=worktree silently degraded to inherit), defeating workspace isolation. Suggested harness fix: fail fast or force worktree creation when workspace=worktree is requested.
- (b) False completion claim: a worker's merge report initially claimed branch deletion and checkout state that did not match the repo. Corrected after independent read-only verification by the Sentinel. Evidence for why the independent Victory Audit gate exists.
- (c) Second checkout-placement deviation: while worker sub7 was active, the shared main checkout was left on feature branch formal/t2-model instead of PiG (same workspace=worktree degradation). Remediated by committing worker work on its branch and restoring the main checkout to PiG; future workers must create their own linked worktrees explicitly.