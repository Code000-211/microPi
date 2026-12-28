package workflows

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/coding/extension/extensiontest"
	"github.com/MichaelKinsy/PiG/coding/subagents"
)

func TestSMATCuratedBoardPostSearchEditDeleteAndClaimRelease(t *testing.T) {
	sess, _ := newWorkflowTestSession(t, func(_ ai.TranscriptContext, _ int) []ai.AssistantContentBlock {
		return []ai.AssistantContentBlock{ai.TextContent{Text: "ok"}}
	}, newFakeAskUI(), nil)
	ctrl := forSession(sess, extensiontest.NewFake())
	defer releaseSession(sess)

	ctrl.startSwarm("Build an SMT solver")
	defer ctrl.stopSwarm("done")

	// Post claim, finding, and duplicate warning.
	n1, err := ctrl.postBoardNote("claim", "Parser module", "Owning parser.go and lexer.go", "sub1")
	if err != nil || n1.Kind != "claim" {
		t.Fatalf("post claim: %+v err=%v", n1, err)
	}
	n2, err := ctrl.postBoardNote("finding", "Failing test", "TestParseClause fails on nested NOT", "sub1")
	if err != nil {
		t.Fatalf("post finding: %v", err)
	}
	n3, err := ctrl.postBoardNote("warning", "Duplicate failure", "TestParseClause fails on nested NOT (dup)", "sub2")
	if err != nil {
		t.Fatalf("post warning: %v", err)
	}

	// Search by multi-term keyword + kind filter.
	hits := ctrl.searchBoardNotes("nested not", "finding", 10)
	if len(hits) != 1 || hits[0].ID != n2.ID {
		t.Fatalf("searchBoardNotes = %+v, want only %s", hits, n2.ID)
	}

	// Any peer (sub2) can edit sub1's note in-place to keep shared context current.
	edited, err := ctrl.editBoardNote(n2.ID, "", "", "Root cause found: missing precedence check in parseUnary", "sub2")
	if err != nil || !strings.Contains(edited.Body, "parseUnary") {
		t.Fatalf("editBoardNote = %+v err=%v", edited, err)
	}

	// Delete duplicate note n3.
	if _, err := ctrl.deleteBoardNote(n3.ID); err != nil {
		t.Fatalf("deleteBoardNote: %v", err)
	}
	if afterDel := ctrl.searchBoardNotes("dup", "", 10); len(afterDel) != 0 {
		t.Fatalf("expected deleted note gone from search, got %+v", afterDel)
	}

	// Releasing sub1's claims removes n1 (claim) but preserves n2 (finding).
	released := ctrl.releaseBoardClaimsByAuthor("sub1")
	if released != 1 {
		t.Fatalf("releaseBoardClaimsByAuthor = %d, want 1", released)
	}
	remaining := ctrl.readBoardNotes("", "", 20)
	if len(remaining) != 1 || remaining[0].ID != n2.ID {
		t.Fatalf("expected only finding %s remaining after claim release, got %+v", n2.ID, remaining)
	}
}

func TestSMATEqualAuthorityRecruitWakeRetireAndPeerCap(t *testing.T) {
	sess, svcs := newWorkflowTestSession(t, func(_ ai.TranscriptContext, _ int) []ai.AssistantContentBlock {
		return []ai.AssistantContentBlock{ai.TextContent{Text: "peer ready"}}
	}, newFakeAskUI(), nil)
	defer svcs.Close()
	initTempGitRepo(t, sess.CWD())

	ctrl := forSession(sess, extensiontest.NewFake())
	defer releaseSession(sess)
	mgr := subagents.ForSession(sess)

	ctrl.startSwarm("Parallel compiler pass")
	defer ctrl.stopSwarm("done")

	// Lower maxPeers to 1 to verify cap enforcement + recovery after retire.
	ctrl.mu.Lock()
	ctrl.swarm.maxPeers = 1
	ctrl.mu.Unlock()

	// Verify recruited peers receive all equal-authority SMAT tools.
	peerTools := ctrl.teamworkExtraChildTools(mgr, "sub1", "Optimizer", "implementer")
	wantTools := map[string]bool{
		"team_recruit": false,
		"team_wake":    false,
		"team_retire":  false,
		"team_peers":   false,
		"board_post":   false,
		"board_search": false,
		"board_edit":   false,
		"board_delete": false,
	}
	for _, td := range peerTools {
		if _, ok := wantTools[td.Name]; ok {
			wantTools[td.Name] = true
		}
	}
	for name, seen := range wantTools {
		if !seen {
			t.Fatalf("SMAT child peer missing equal-authority tool %q", name)
		}
	}

	// Recruit peer 1 via team_recruit.
	recruitTool := ctrl.makeTeamRecruitTool(mgr, "root")
	recRes, err := recruitTool.Execute(context.Background(), "call-1", json.RawMessage(`{
		"role": "Lexer Engineer",
		"handoff": "Own lexer tokenization",
		"workspace": "inherit"
	}`), nil)
	if err != nil {
		t.Fatalf("team_recruit failed: %v", err)
	}
	peerInfo, ok := recRes.Details.(smatPeerInfo)
	if !ok || peerInfo.ID == "" {
		t.Fatalf("expected smatPeerInfo details, got %#v", recRes.Details)
	}

	// 2nd recruit while cap=1 must be rejected.
	if _, err := recruitTool.Execute(context.Background(), "call-2", json.RawMessage(`{
		"role": "Extra Peer",
		"handoff": "Should hit cap",
		"workspace": "inherit"
	}`), nil); err == nil || !strings.Contains(err.Error(), "cap") {
		t.Fatalf("expected peer cap error, got %v", err)
	}

	// Peer 1 posts a claim, gets woken via team_wake, then retires via team_retire.
	if _, err := ctrl.postBoardNote("claim", "lexer.go", "Editing lexer.go", peerInfo.ID); err != nil {
		t.Fatalf("post claim: %v", err)
	}
	wakeTool := ctrl.makeTeamWakeTool(mgr, "root")
	if _, err := wakeTool.Execute(context.Background(), "call-3", json.RawMessage(`{
		"peer_id": "`+peerInfo.ID+`",
		"message": "Parser contract is ready"
	}`), nil); err != nil {
		t.Fatalf("team_wake failed: %v", err)
	}

	retireTool := ctrl.makeTeamRetireTool(mgr, peerInfo.ID, peerInfo.Role)
	if _, err := retireTool.Execute(context.Background(), "call-4", json.RawMessage(`{
		"summary": "Lexer complete and verified"
	}`), nil); err != nil {
		t.Fatalf("team_retire failed: %v", err)
	}

	// Claim must be released, handoff posted, and peer moved to retiredPeers (freeing cap!).
	if claims := ctrl.readBoardNotes("claim", "", 10); len(claims) != 0 {
		t.Fatalf("expected all claims released on retire, got %+v", claims)
	}
	if handoffs := ctrl.readBoardNotes("handoff", "", 10); len(handoffs) != 1 {
		t.Fatalf("expected 1 handoff note on retire, got %+v", handoffs)
	}

	// Recruiting a replacement peer now succeeds because the cap slot was freed.
	if _, err := recruitTool.Execute(context.Background(), "call-5", json.RawMessage(`{
		"role": "Verifier",
		"handoff": "Verify lexer output",
		"workspace": "inherit"
	}`), nil); err != nil {
		t.Fatalf("expected recruit after retire to succeed, got %v", err)
	}

	// Retired peer cannot recruit, wake, or retire again; waking a retired target is also rejected.
	retiredRecruit := ctrl.makeTeamRecruitTool(mgr, peerInfo.ID)
	if _, err := retiredRecruit.Execute(context.Background(), "call-6", json.RawMessage(`{"role":"X","handoff":"Y"}`), nil); err == nil || !strings.Contains(err.Error(), "retired") {
		t.Fatalf("expected retired peer recruit rejected, got %v", err)
	}
	if _, err := wakeTool.Execute(context.Background(), "call-6b", json.RawMessage(`{"peer_id":"`+peerInfo.ID+`","message":"ping"}`), nil); err == nil || !strings.Contains(err.Error(), "retired") {
		t.Fatalf("expected waking retired target peer rejected, got %v", err)
	}
	if _, err := retireTool.Execute(context.Background(), "call-7", json.RawMessage(`{"summary":"again"}`), nil); err == nil || !strings.Contains(err.Error(), "retired") {
		t.Fatalf("expected duplicate retire rejected, got %v", err)
	}

	// Pause clears activePeers and releases their claims while preserving persisted retiredPeers.
	if err := ctrl.pauseSwarm("pause test"); err != nil {
		t.Fatalf("pauseSwarm: %v", err)
	}
	ctrl.mu.Lock()
	activeAfterPause := len(ctrl.swarm.activePeers)
	persistedRetired := len(ctrl.swarm.board.RetiredPeers)
	ctrl.mu.Unlock()
	if activeAfterPause != 0 {
		t.Fatalf("expected activePeers cleared on pauseSwarm, got %d", activeAfterPause)
	}
	if persistedRetired != 1 {
		t.Fatalf("expected 1 persisted RetiredPeer on SwarmBoard, got %d", persistedRetired)
	}
}
