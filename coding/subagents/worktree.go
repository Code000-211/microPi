package subagents

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

// ErrNotGitRepo reports that worktree isolation was requested outside a Git repository.
var ErrNotGitRepo = errors.New("not a git repository")

// MergeResult summarizes the outcome of squash-merging a subagent worktree back into the active branch.
type MergeResult struct {
	Changed        bool   `json:"changed"`
	Branch         string `json:"branch"`
	CommitMessage  string `json:"commitMessage,omitempty"`
	Conflict       bool   `json:"conflict,omitempty"`
	ConflictOutput string `json:"conflictOutput,omitempty"`
	CleanedUp      bool   `json:"cleanedUp"`
}

var branchSanitizeRE = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

func sanitizeBranchSegment(s string) string {
	s = strings.TrimSpace(strings.ToLower(s))
	s = branchSanitizeRE.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-.")
	if s == "" {
		return "worker"
	}
	if len(s) > 28 {
		s = s[:28]
	}
	return s
}

func runGit(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...) //nolint:gosec // G204: runs git with internal worktree management subcommands and sanitized branch names
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// GitRepoRoot returns the top-level Git repository directory for cwd, or ErrNotGitRepo.
func GitRepoRoot(ctx context.Context, cwd string) (string, error) {
	out, err := runGit(ctx, cwd, "rev-parse", "--show-toplevel")
	if err != nil || out == "" {
		return "", ErrNotGitRepo
	}
	return out, nil
}

// CreateWorktree creates an isolated git worktree and branch for a subagent.
// Returns ErrNotGitRepo when repoCWD is not inside a git repository.
func CreateWorktree(ctx context.Context, repoCWD, subagentID, role string) (wtPath, branch string, err error) {
	root, err := GitRepoRoot(ctx, repoCWD)
	if err != nil {
		return "", "", err
	}
	branch = fmt.Sprintf("wt/sub-%s-%s", sanitizeBranchSegment(subagentID), sanitizeBranchSegment(role))
	wtRoot := filepath.Join(os.TempDir(), "micropi-worktrees")
	if err := os.MkdirAll(wtRoot, 0o700); err != nil {
		return "", "", fmt.Errorf("create worktree root: %w", err)
	}
	wtPath, err = os.MkdirTemp(wtRoot, sanitizeBranchSegment(subagentID)+"-*")
	if err != nil {
		return "", "", fmt.Errorf("create worktree temp dir: %w", err)
	}
	// git worktree add requires a non-existent or empty target directory; remove the temp dir first so git creates it cleanly.
	_ = os.RemoveAll(wtPath)

	if out, gitErr := runGit(ctx, root, "worktree", "add", "-b", branch, wtPath, "HEAD"); gitErr != nil {
		_ = os.RemoveAll(wtPath)
		return "", "", fmt.Errorf("git worktree add failed: %s (%w)", out, gitErr)
	}
	return wtPath, branch, nil
}

// SquashMergeWorktree commits any pending worktree edits onto its temporary branch,
// squash-merges that branch into repoCWD's active branch, and cleans up the worktree and branch.
// On merge conflict, repoCWD is left clean and the worktree is preserved for inspection/escalation.
func SquashMergeWorktree(ctx context.Context, repoCWD, wtPath, branch, commitMessage string) (MergeResult, error) {
	res := MergeResult{Branch: branch}
	if wtPath == "" || branch == "" {
		return res, errors.New("worktree path and branch are required")
	}
	root, err := GitRepoRoot(ctx, repoCWD)
	if err != nil {
		return res, err
	}

	// Stage and commit any uncommitted worker edits inside the temporary worktree branch.
	statusOut, err := runGit(ctx, wtPath, "status", "--porcelain")
	if err != nil {
		return res, fmt.Errorf("inspect worktree status: %s (%w)", statusOut, err)
	}
	if statusOut != "" {
		if out, addErr := runGit(ctx, wtPath, "add", "-A"); addErr != nil {
			return res, fmt.Errorf("stage worktree changes: %s (%w)", out, addErr)
		}
		wtMsg := commitMessage
		if wtMsg == "" {
			wtMsg = "subagent worktree snapshot (" + branch + ")"
		}
		if out, cErr := runGit(ctx, wtPath, "-c", "user.name=microPi", "-c", "user.email=micropi@local", "commit", "-m", wtMsg); cErr != nil {
			return res, fmt.Errorf("commit worktree changes: %s (%w)", out, cErr)
		}
	}

	// Check if branch has commits ahead of root HEAD.
	aheadOut, err := runGit(ctx, root, "rev-list", "--count", "HEAD.."+branch)
	if err != nil {
		return res, fmt.Errorf("count worktree commits: %s (%w)", aheadOut, err)
	}
	if strings.TrimSpace(aheadOut) == "0" {
		RemoveWorktree(ctx, root, wtPath, branch)
		res.CleanedUp = true
		return res, nil
	}

	// Perform squash merge into root.
	mergeOut, mergeErr := runGit(ctx, root, "merge", "--squash", branch)
	if mergeErr != nil {
		// Restore root cleanly and keep worktree intact for escalation.
		_, _ = runGit(ctx, root, "reset", "--merge")
		res.Conflict = true
		res.ConflictOutput = mergeOut
		return res, nil
	}

	if commitMessage == "" {
		commitMessage = "teamwork: squash-merge " + branch
	}
	res.CommitMessage = commitMessage
	if out, cErr := runGit(ctx, root, "-c", "user.name=microPi", "-c", "user.email=micropi@local", "commit", "-m", commitMessage); cErr != nil {
		_, _ = runGit(ctx, root, "reset", "--merge")
		return res, fmt.Errorf("commit squash merge: %s (%w)", out, cErr)
	}
	res.Changed = true
	RemoveWorktree(ctx, root, wtPath, branch)
	res.CleanedUp = true
	return res, nil
}

// RemoveWorktree removes a temporary worktree directory and deletes its temporary branch.
func RemoveWorktree(ctx context.Context, repoCWD, wtPath, branch string) {
	if wtPath == "" && branch == "" {
		return
	}
	root, err := GitRepoRoot(ctx, repoCWD)
	if err != nil {
		if wtPath != "" {
			_ = os.RemoveAll(wtPath)
		}
		return
	}
	if wtPath != "" {
		_, _ = runGit(ctx, root, "worktree", "remove", "--force", wtPath)
		_ = os.RemoveAll(wtPath)
	}
	if branch != "" {
		_, _ = runGit(ctx, root, "branch", "-D", branch)
	}
}

// IsSafeReadOnlyBash reports whether a bash command is safe for read-only subagent roles
// (blocks redirections, destructive utilities, git mutations, package installs, etc.).
func IsSafeReadOnlyBash(cmd string) bool {
	trimmed := strings.TrimSpace(cmd)
	if trimmed == "" {
		return true
	}
	// Reject file redirections and destructive chaining patterns.
	if strings.Contains(trimmed, ">") || strings.Contains(trimmed, "tee ") {
		return false
	}
	for _, pat := range destructiveBashPatterns {
		if pat.MatchString(trimmed) {
			return false
		}
	}
	return safeReadOnlyCommandRE.MatchString(trimmed)
}

var destructiveBashPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\b(rm|rmdir|mv|cp|mkdir|touch|chmod|chown|chgrp|ln|install|dd|mkfs|truncate)\b`),
	regexp.MustCompile(`(?i)\bgit\s+(add|commit|push|pull|merge|rebase|reset|checkout|switch|restore|clean|stash|cherry-pick|revert|tag|branch\s+-[dDmM]|worktree)\b`),
	regexp.MustCompile(`(?i)\b(npm|pnpm|yarn|bun)\s+(install|add|remove|uninstall|update|publish|link)\b`),
	regexp.MustCompile(`(?i)\b(pip|pip3|uv|cargo|go)\s+(install|add|remove|get)\b`),
	regexp.MustCompile(`(?i)\bsed\s+(-[a-zA-Z]*i|--in-place)\b`),
	regexp.MustCompile(`(?i)\b(sudo|su|kill|pkill|killall|reboot|shutdown)\b`),
	regexp.MustCompile(`(?i)\b(curl|wget)\b.*\s(-o|-O|--output|-X\s*(POST|PUT|PATCH|DELETE))\b`),
}

var safeReadOnlyCommandRE = regexp.MustCompile(`^\s*(cat|head|tail|less|more|grep|rg|ag|find|fd|ls|tree|pwd|wc|sort|uniq|cut|tr|awk|jq|yq|diff|stat|file|du|df|env|printenv|uname|whoami|id|date|which|whereis|type|echo|printf|git\s+(status|log|diff|show|branch|tag|rev-parse|ls-files|blame|shortlog)|go\s+(doc|list|version|env)|node\s+-v|python3?\s+--version)\b`)
