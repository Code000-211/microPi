package subagents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/coding"
	"github.com/MichaelKinsy/PiG/coding/extension"
	"github.com/MichaelKinsy/PiG/internal/codingagent/jobs"
)

// ExtraChildToolProvider supplies additional tools to spawned child subagents (e.g. teamwork task-board tools).
type ExtraChildToolProvider func(agentID, role, agentType string) []extension.ToolDefinition

// InvokeSpec describes one subagent launch request.
type InvokeSpec struct {
	TypeName      string `json:"type_name"`
	Role          string `json:"role"`
	Prompt        string `json:"prompt"`
	Model         string `json:"model,omitempty"`
	ThinkingLevel string `json:"thinking_level,omitempty"`
	Workspace     string `json:"workspace,omitempty"` // "inherit" (default) | "worktree"
	ParentID      string `json:"-"`
	Depth         int    `json:"-"`
	KeepWorktree  bool   `json:"-"`
	SilentParent  bool   `json:"-"` // when true (e.g. internal InvokeAndWait), skip automatic parent JobReporter steer
}

// InvokeResult is returned when a subagent is launched (and optionally waited on).
type InvokeResult struct {
	ID             string `json:"id"`
	Role           string `json:"role"`
	TypeName       string `json:"typeName"`
	Model          string `json:"model,omitempty"`
	ThinkingLevel  string `json:"thinkingLevel,omitempty"`
	Workspace      string `json:"workspace"`
	WorktreePath   string `json:"worktreePath,omitempty"`
	WorktreeBranch string `json:"worktreeBranch,omitempty"`
	TranscriptPath string `json:"transcriptPath,omitempty"`
	Status         string `json:"status"`
	Output         string `json:"output,omitempty"`
	Error          string `json:"error,omitempty"`
}

// SubagentInfo summarizes an existing subagent for manage_subagents("list").
type SubagentInfo struct {
	ID             string `json:"id"`
	ParentID       string `json:"parentId,omitempty"`
	Role           string `json:"role"`
	Type           string `json:"type"`
	Model          string `json:"model,omitempty"`
	ThinkingLevel  string `json:"thinkingLevel,omitempty"`
	State          string `json:"state"`
	StateDetail    string `json:"stateDetail,omitempty"`
	WorktreePath   string `json:"worktreePath,omitempty"`
	WorktreeBranch string `json:"worktreeBranch,omitempty"`
	TranscriptPath string `json:"transcriptPath,omitempty"`
	LastMessage    string `json:"lastMessage,omitempty"`
}

// Manager coordinates all subagents attached to a root coding.Session and its unified jobs.Manager hub.
type Manager struct {
	rootSess *coding.Session
	hub      *jobs.Manager

	mu             sync.Mutex
	instances      map[string]*subagentInstance
	customRoles    map[string]RoleSpec
	extraProviders []ExtraChildToolProvider
	disposed       bool
}

type subagentInstance struct {
	id             string
	parentID       string
	depth          int
	role           string
	typeName       string
	modelLabel     string
	thinkingLevel  string
	cwd            string
	repoCWD        string
	worktreePath   string
	worktreeBranch string
	keepWorktree   bool
	silentParent   bool
	transcriptPath string

	mgr    *Manager
	sess   *coding.Session
	svcs   *coding.AgentSessionServices
	handle *jobs.JobHandle
	inbox  chan jobs.HubMessage
	cancel context.CancelFunc
	done   chan struct{}

	mu         sync.Mutex
	running    bool
	closed     bool
	transcript []jobs.TranscriptEntry
	lastOutput string
	lastErr    string
	turnWaiter chan struct{}
}

var (
	registryMu sync.Mutex
	managers   = map[*jobs.Manager]*Manager{}
)

// ForSession returns (creating if needed) the subagent Manager attached to rootSess's hub.
func ForSession(rootSess *coding.Session) *Manager {
	if rootSess == nil {
		return nil
	}
	hub := rootSess.BackgroundJobs()
	if hub == nil {
		return nil
	}
	registryMu.Lock()
	defer registryMu.Unlock()
	if mgr, ok := managers[hub]; ok {
		return mgr
	}
	mgr := &Manager{
		rootSess:    rootSess,
		hub:         hub,
		instances:   make(map[string]*subagentInstance),
		customRoles: make(map[string]RoleSpec),
	}
	managers[hub] = mgr
	return mgr
}

// ReleaseSession detaches and disposes the subagent Manager for rootSess.
func ReleaseSession(rootSess *coding.Session) {
	if rootSess == nil || rootSess.BackgroundJobs() == nil {
		return
	}
	hub := rootSess.BackgroundJobs()
	registryMu.Lock()
	mgr := managers[hub]
	delete(managers, hub)
	registryMu.Unlock()
	if mgr != nil {
		mgr.Dispose()
	}
}

// RegisterExtraChildToolProvider registers a callback adding domain-specific tools to spawned subagents.
func (m *Manager) RegisterExtraChildToolProvider(fn ExtraChildToolProvider) {
	if m == nil || fn == nil {
		return
	}
	m.mu.Lock()
	m.extraProviders = append(m.extraProviders, fn)
	m.mu.Unlock()
}

// Config reads the current subagent configuration from the root session's SettingsManager.
func (m *Manager) Config() Config {
	if m == nil || m.rootSess == nil || m.rootSess.Services() == nil {
		return DefaultConfig()
	}
	return LoadConfig(m.rootSess.Services().SettingsManager())
}

// DefineRole registers a dynamic custom subagent role for this session.
func (m *Manager) DefineRole(spec RoleSpec) error {
	spec.Name = strings.ToLower(strings.TrimSpace(spec.Name))
	if spec.Name == "" {
		return errors.New("subagent role name is required")
	}
	if strings.TrimSpace(spec.SystemPrompt) == "" {
		return errors.New("subagent system_prompt is required")
	}
	if spec.Description == "" {
		spec.Description = "Custom subagent " + spec.Name
	}
	m.mu.Lock()
	m.customRoles[spec.Name] = spec
	m.mu.Unlock()
	return nil
}

// ResolveRole finds a role by name across dynamic custom roles, project/global Markdown files, and built-in presets.
func (m *Manager) ResolveRole(name string) (RoleSpec, bool) {
	key := strings.ToLower(strings.TrimSpace(name))
	if key == "" {
		key = "self"
	}
	m.mu.Lock()
	if custom, ok := m.customRoles[key]; ok {
		m.mu.Unlock()
		return custom, true
	}
	m.mu.Unlock()

	var agentDir, cwd string
	if m.rootSess != nil {
		cwd = m.rootSess.CWD()
		if svcs := m.rootSess.Services(); svcs != nil {
			agentDir = svcs.AgentDir()
		}
	}
	if fileRoles := DiscoverFileRoles(agentDir, cwd); len(fileRoles) > 0 {
		if spec, ok := fileRoles[key]; ok {
			return spec, true
		}
	}
	builtins := BuiltinRoles()
	spec, ok := builtins[key]
	return spec, ok
}

// AvailableRoles lists all built-in, file-discovered, and custom roles.
func (m *Manager) AvailableRoles() []RoleSpec {
	merged := BuiltinRoles()
	var agentDir, cwd string
	if m.rootSess != nil {
		cwd = m.rootSess.CWD()
		if svcs := m.rootSess.Services(); svcs != nil {
			agentDir = svcs.AgentDir()
		}
	}
	for k, v := range DiscoverFileRoles(agentDir, cwd) {
		merged[k] = v
	}
	m.mu.Lock()
	for k, v := range m.customRoles {
		merged[k] = v
	}
	m.mu.Unlock()

	keys := make([]string, 0, len(merged))
	for k := range merged {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	out := make([]RoleSpec, 0, len(keys))
	for _, k := range keys {
		out = append(out, merged[k])
	}
	return out
}

// Invoke starts a new background subagent registered on the root hub and returns immediately.
func (m *Manager) Invoke(ctx context.Context, spec InvokeSpec) (InvokeResult, error) {
	if m == nil || m.rootSess == nil || m.hub == nil {
		return InvokeResult{}, errors.New("subagent manager is not initialized")
	}
	if strings.TrimSpace(spec.Prompt) == "" {
		return InvokeResult{}, errors.New("subagent prompt is required")
	}
	cfg := m.Config()
	nextDepth := spec.Depth
	if nextDepth <= 0 {
		nextDepth = 1
	}
	if nextDepth > cfg.MaxDepth {
		return InvokeResult{}, fmt.Errorf("subagent depth limit reached (depth %d > maxDepth %d)", nextDepth, cfg.MaxDepth)
	}

	m.mu.Lock()
	if m.disposed {
		m.mu.Unlock()
		return InvokeResult{}, errors.New("subagent manager is disposed")
	}
	runningCount := 0
	for _, inst := range m.instances {
		inst.mu.Lock()
		if inst.running && !inst.closed {
			runningCount++
		}
		inst.mu.Unlock()
	}
	if runningCount >= cfg.MaxConcurrent {
		m.mu.Unlock()
		return InvokeResult{}, fmt.Errorf("subagent concurrency limit reached (%d/%d running)", runningCount, cfg.MaxConcurrent)
	}
	extraProviders := append([]ExtraChildToolProvider(nil), m.extraProviders...)
	m.mu.Unlock()

	roleSpec, ok := m.ResolveRole(spec.TypeName)
	if !ok {
		return InvokeResult{}, fmt.Errorf("unknown subagent type %q (define it with define_subagent or use a built-in role: research, architect, implementer, challenger, verifier, orchestrator, sentinel, self)", spec.TypeName)
	}
	roleLabel := strings.TrimSpace(spec.Role)
	if roleLabel == "" {
		roleLabel = roleSpec.Name
	}

	rootSvcs := m.rootSess.Services()
	if rootSvcs == nil {
		return InvokeResult{}, errors.New("root session services unavailable")
	}

	parentCWD := m.rootSess.CWD()
	if spec.ParentID != "" {
		if parentInst := m.lookup(spec.ParentID); parentInst != nil && parentInst.cwd != "" {
			parentCWD = parentInst.cwd
		}
	}

	// Resolve workspace isolation ("worktree" falls back cleanly to "inherit" outside git repos).
	childCWD := parentCWD
	workspaceMode := "inherit"
	var wtPath, wtBranch string
	// Register a placeholder ID first or allocate after worktree? Allocate worktree after reserving hub ID so branch names match subagent IDs cleanly.
	inst := &subagentInstance{
		parentID:     spec.ParentID,
		depth:        nextDepth,
		role:         roleLabel,
		typeName:     roleSpec.Name,
		repoCWD:      m.rootSess.CWD(),
		keepWorktree: spec.KeepWorktree,
		silentParent: spec.SilentParent,
		mgr:          m,
		inbox:        make(chan jobs.HubMessage, 32),
		done:         make(chan struct{}),
		running:      true,
		turnWaiter:   make(chan struct{}),
	}

	model := ResolveModel(rootSvcs.ModelRuntime(), cfg, roleSpec.Name, spec.Model, roleSpec.Model, m.rootSess.Model())
	if model != nil {
		inst.modelLabel = model.ProviderID() + "/" + model.ID
	}
	thinking := ResolveThinkingLevel(cfg, roleSpec.Name, spec.ThinkingLevel, roleSpec.ThinkingLevel, m.rootSess.ThinkingLevel(), model)
	inst.thinkingLevel = string(thinking)

	// Register on unified Hub first to get the canonical subagent ID (sub1, sub2, ...).
	handle := m.hub.Add(jobs.JobSpec{
		Kind:          jobs.KindSubagent,
		ParentID:      spec.ParentID,
		Role:          roleLabel,
		AgentType:     roleSpec.Name,
		Model:         inst.modelLabel,
		ThinkingLevel: inst.thinkingLevel,
		StateDetail:   "starting",
		Command:       oneLineSummary(spec.Prompt, 120),
		CWD:           childCWD,
		Output:        inst.liveOutput,
		Kill:          inst.kill,
		Deliver:       inst.deliver,
		Transcript:    inst.snapshotTranscript,
	}, time.Now())
	inst.id = handle.Job.ID
	inst.handle = handle

	if strings.EqualFold(strings.TrimSpace(spec.Workspace), "worktree") {
		if p, br, wtErr := CreateWorktree(ctx, m.rootSess.CWD(), inst.id, roleLabel); wtErr == nil {
			wtPath, wtBranch = p, br
			childCWD = wtPath
			workspaceMode = "worktree"
			inst.worktreePath = wtPath
			inst.worktreeBranch = wtBranch
			handle.Update(func(j *jobs.Job) {
				j.CWD = childCWD
				j.WorktreePath = wtPath
				j.WorktreeBranch = wtBranch
			})
		}
	}
	inst.cwd = childCWD

	// Build persisted child session manager under <session-dir>/subagents/<root-id>/<sub-id>.jsonl
	var childSM *coding.SessionManager
	if rootPath := m.rootSess.Path(); rootPath != "" {
		subDir := filepath.Join(filepath.Dir(rootPath), "subagents", m.rootSess.ID())
		if mkErr := os.MkdirAll(subDir, 0o700); mkErr == nil {
			if sm, smErr := coding.SessionManagerFor(rootSvcs, coding.SessionStartOptions{
				SessionDir: subDir,
				SessionID:  inst.id,
			}); smErr == nil {
				childSM = sm
				inst.transcriptPath = sm.Path()
				handle.Update(func(j *jobs.Job) {
					j.TranscriptPath = inst.transcriptPath
					j.OutputFile = inst.transcriptPath
				})
			}
		}
	}
	if childSM == nil {
		sm, smErr := coding.NewInMemorySessionManager(childCWD)
		if smErr != nil {
			m.cleanupFailedStart(inst, smErr)
			return InvokeResult{}, smErr
		}
		childSM = sm
	}

	// Build inline guards & child system prompt.
	var inlineExts []extension.InlineExtension
	if roleSpec.ReadOnlyBash && !roleSpec.EnableWrite && !roleSpec.AllowTestBash {
		inlineExts = append(inlineExts, extension.NamedInlineExtension{
			Name: "subagent-readonly-guard",
			Factory: func(pi extension.API) error {
				pi.OnToolCall(func(_ context.Context, rawEvt extension.ToolCallEvent) (extension.ToolCallEventResult, error) {
					evt, ok := rawEvt.(extension.CustomToolCallEvent)
					if !ok {
						return extension.ToolCallEventResult{}, nil
					}
					if evt.ToolName == "edit" || evt.ToolName == "write" {
						return extension.ToolCallEventResult{
							Block:  true,
							Reason: fmt.Sprintf("Subagent role %q is read-only: %s is disabled.", roleSpec.Name, evt.ToolName),
						}, nil
					}
					if evt.ToolName == "bash" {
						cmd, _ := evt.Input["command"].(string)
						if !IsSafeReadOnlyBash(cmd) {
							return extension.ToolCallEventResult{
								Block:  true,
								Reason: fmt.Sprintf("Subagent role %q is read-only: mutating bash command blocked (%s).", roleSpec.Name, oneLineSummary(cmd, 80)),
							}, nil
						}
					}
					return extension.ToolCallEventResult{}, nil
				})
				return nil
			},
		})
	} else if !roleSpec.EnableWrite {
		inlineExts = append(inlineExts, extension.NamedInlineExtension{
			Name: "subagent-nowrite-guard",
			Factory: func(pi extension.API) error {
				pi.OnToolCall(func(_ context.Context, rawEvt extension.ToolCallEvent) (extension.ToolCallEventResult, error) {
					evt, ok := rawEvt.(extension.CustomToolCallEvent)
					if !ok {
						return extension.ToolCallEventResult{}, nil
					}
					if evt.ToolName == "edit" || evt.ToolName == "write" {
						return extension.ToolCallEventResult{
							Block:  true,
							Reason: fmt.Sprintf("Subagent role %q cannot edit files directly.", roleSpec.Name),
						}, nil
					}
					return extension.ToolCallEventResult{}, nil
				})
				return nil
			},
		})
	}

	var sysPrompt strings.Builder
	sysPrompt.WriteString(roleSpec.SystemPrompt)
	fmt.Fprintf(&sysPrompt, "\n\nSubagent runtime identity:\n- Your hub ID: %s\n- Your role: %s (type: %s)\n- Parent recipient ID: %s\n", inst.id, roleLabel, roleSpec.Name, parentRecipient(spec.ParentID))
	if wtBranch != "" {
		fmt.Fprintf(&sysPrompt, "- Isolated git worktree branch: %s (path: %s)\n", wtBranch, wtPath)
	}
	sysPrompt.WriteString("- Use send_message to communicate asynchronously with your parent or peers. Your final reply automatically reports back to your parent.\n")

	childSvcs, err := coding.CreateAgentSessionServices(coding.CreateAgentSessionServicesOptions{
		CWD:             childCWD,
		AgentDir:        rootSvcs.AgentDir(),
		ModelRuntime:    rootSvcs.ModelRuntime(),
		SettingsManager: rootSvcs.SettingsManager(),
		ResourceLoaderOptions: &coding.DefaultResourceLoaderOptions{
			NoExtensions:       true,
			NoThemes:           true,
			NoPromptTemplates:  true,
			AppendSystemPrompt: []string{sysPrompt.String()},
			ExtensionFactories: inlineExts,
		},
	})
	if err != nil {
		m.cleanupFailedStart(inst, err)
		return InvokeResult{}, fmt.Errorf("create subagent services: %w", err)
	}

	// Assemble child custom tools: always send_message, plus subagent tools if allowed and depth < maxDepth.
	customTools := []extension.ToolDefinition{m.makeSendMessageTool(inst.id)}
	if roleSpec.EnableSubagents && nextDepth < cfg.MaxDepth {
		customTools = append(customTools,
			m.makeInvokeTool(inst.id, nextDepth),
			m.makeManageTool(inst.id),
			m.makeDefineTool(),
		)
	}
	for _, provider := range extraProviders {
		customTools = append(customTools, provider(inst.id, roleLabel, roleSpec.Name)...)
	}

	createOpts := coding.CreateAgentSessionFromServicesOptions{
		Services:             childSvcs,
		SessionManager:       childSM,
		Model:                model,
		ThinkingLevel:        thinking,
		CustomTools:          customTools,
		BackgroundJobs:       m.hub,
		SharedBackgroundJobs: true,
	}
	if len(roleSpec.Tools) > 0 {
		createOpts.Tools = slices.Clone(roleSpec.Tools)
	} else if !roleSpec.EnableWrite {
		createOpts.ExcludeTools = []string{"edit", "write"}
	}

	created, err := coding.CreateAgentSessionFromServices(createOpts)
	if err != nil {
		childSvcs.Close()
		m.cleanupFailedStart(inst, err)
		return InvokeResult{}, fmt.Errorf("create subagent session: %w", err)
	}
	_ = created.Session.BindExtensions(context.Background(), coding.ExtensionBindings{
		Mode: extension.ModePrint,
	})

	runCtx, cancel := context.WithCancel(context.Background())
	inst.sess = created.Session
	inst.svcs = childSvcs
	inst.cancel = cancel

	// Subscribe to child events for live transcript and Hub stateDetail updates.
	unsub := created.Session.Subscribe(inst.onAgentEvent)

	m.mu.Lock()
	m.instances[inst.id] = inst
	m.mu.Unlock()

	go inst.runLoop(runCtx, spec.Prompt, unsub)

	return InvokeResult{
		ID:             inst.id,
		Role:           roleLabel,
		TypeName:       roleSpec.Name,
		Model:          inst.modelLabel,
		ThinkingLevel:  inst.thinkingLevel,
		Workspace:      workspaceMode,
		WorktreePath:   wtPath,
		WorktreeBranch: wtBranch,
		TranscriptPath: inst.transcriptPath,
		Status:         string(jobs.StatusRunning),
	}, nil
}

// InvokeAndWait launches a subagent and blocks until its first turn settles (idle/done/failed/killed) or ctx cancels.
func (m *Manager) InvokeAndWait(ctx context.Context, spec InvokeSpec) (InvokeResult, error) {
	res, err := m.Invoke(ctx, spec)
	if err != nil {
		return res, err
	}
	inst := m.lookup(res.ID)
	if inst == nil {
		return res, nil
	}
	inst.mu.Lock()
	waitCh := inst.turnWaiter
	inst.mu.Unlock()

	select {
	case <-waitCh:
	case <-inst.done:
	case <-ctx.Done():
		m.Kill(res.ID)
		return res, ctx.Err()
	}

	inst.mu.Lock()
	res.Output = inst.lastOutput
	res.Error = inst.lastErr
	inst.mu.Unlock()
	if job, ok := m.hub.Get(res.ID); ok {
		res.Status = string(job.Status)
	}
	return res, nil
}

func (m *Manager) cleanupFailedStart(inst *subagentInstance, err error) {
	if inst.worktreePath != "" || inst.worktreeBranch != "" {
		RemoveWorktree(context.Background(), inst.repoCWD, inst.worktreePath, inst.worktreeBranch)
	}
	if inst.handle != nil {
		inst.handle.End(jobs.StatusFailed, nil, err.Error())
	}
	close(inst.done)
}

func (m *Manager) lookup(id string) *subagentInstance {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.instances[id]
}

// SendMessage sends a hub message from `from` to `to`.
func (m *Manager) SendMessage(from, to, body string) (jobs.HubMessage, error) {
	if m == nil || m.hub == nil {
		return jobs.HubMessage{}, errors.New("subagent hub unavailable")
	}
	return m.hub.SendMessage(from, to, body)
}

// List returns live metadata for all tracked subagents.
func (m *Manager) List() []SubagentInfo {
	if m == nil || m.hub == nil {
		return nil
	}
	subs := m.hub.Subagents()
	out := make([]SubagentInfo, 0, len(subs))
	for _, j := range subs {
		out = append(out, SubagentInfo{
			ID:             j.ID,
			ParentID:       j.ParentID,
			Role:           j.Role,
			Type:           j.AgentType,
			Model:          j.Model,
			ThinkingLevel:  j.ThinkingLevel,
			State:          string(j.Status),
			StateDetail:    j.StateDetail,
			WorktreePath:   j.WorktreePath,
			WorktreeBranch: j.WorktreeBranch,
			TranscriptPath: j.TranscriptPath,
			LastMessage:    j.LastMessage,
		})
	}
	return out
}

// Kill terminates a subagent and all of its descendant subagents recursively.
func (m *Manager) Kill(id string) bool {
	if m == nil || m.hub == nil {
		return false
	}
	// Collect descendants first so children terminate cleanly with their parent.
	var descendants []string
	m.mu.Lock()
	var walk func(parent string)
	walk = func(parent string) {
		for cid, inst := range m.instances {
			if inst.parentID == parent {
				descendants = append(descendants, cid)
				walk(cid)
			}
		}
	}
	walk(id)
	m.mu.Unlock()
	for _, cid := range descendants {
		m.hub.Kill(cid)
	}
	return m.hub.Kill(id)
}

// KillAll terminates every active subagent managed by this Manager.
func (m *Manager) KillAll() {
	if m == nil || m.hub == nil {
		return
	}
	for _, sub := range m.hub.ActiveSubagents() {
		m.hub.Kill(sub.ID)
	}
}

// PreserveWorktree marks a subagent's worktree as kept (e.g., on merge conflict for user review).
func (m *Manager) PreserveWorktree(id string, keep bool) {
	if inst := m.lookup(id); inst != nil {
		inst.mu.Lock()
		inst.keepWorktree = keep
		inst.mu.Unlock()
	}
}

// WorktreeInfo returns the worktree path and branch of subagent id, if any.
func (m *Manager) WorktreeInfo(id string) (wtPath, branch string, ok bool) {
	inst := m.lookup(id)
	if inst == nil || inst.worktreePath == "" {
		return "", "", false
	}
	return inst.worktreePath, inst.worktreeBranch, true
}

// ClearWorktree clears a subagent's tracked worktree after successful merge & cleanup.
func (m *Manager) ClearWorktree(id string) {
	inst := m.lookup(id)
	if inst == nil {
		return
	}
	inst.mu.Lock()
	inst.worktreePath = ""
	inst.worktreeBranch = ""
	inst.mu.Unlock()
	if inst.handle != nil {
		inst.handle.Update(func(j *jobs.Job) {
			j.WorktreePath = ""
			j.WorktreeBranch = ""
		})
	}
}

// Dispose stops all subagents and waits briefly for cleanup.
func (m *Manager) Dispose() {
	m.mu.Lock()
	if m.disposed {
		m.mu.Unlock()
		return
	}
	m.disposed = true
	all := make([]*subagentInstance, 0, len(m.instances))
	for _, inst := range m.instances {
		all = append(all, inst)
	}
	m.mu.Unlock()

	for _, inst := range all {
		inst.kill()
	}
	deadline := time.After(3 * time.Second)
	for _, inst := range all {
		select {
		case <-inst.done:
		case <-deadline:
			return
		}
	}
}

func (inst *subagentInstance) appendTranscript(entry jobs.TranscriptEntry) {
	if entry.Timestamp.IsZero() {
		entry.Timestamp = time.Now()
	}
	inst.mu.Lock()
	inst.transcript = append(inst.transcript, entry)
	if len(inst.transcript) > 200 {
		inst.transcript = inst.transcript[len(inst.transcript)-200:]
	}
	inst.mu.Unlock()
}

func (inst *subagentInstance) snapshotTranscript() []jobs.TranscriptEntry {
	inst.mu.Lock()
	defer inst.mu.Unlock()
	out := make([]jobs.TranscriptEntry, len(inst.transcript))
	copy(out, inst.transcript)
	return out
}

func (inst *subagentInstance) liveOutput() string {
	inst.mu.Lock()
	defer inst.mu.Unlock()
	var b strings.Builder
	for _, e := range inst.transcript {
		fmt.Fprintf(&b, "[%s] %s", e.Role, e.Text)
		if !strings.HasSuffix(e.Text, "\n") {
			b.WriteByte('\n')
		}
	}
	return b.String()
}

func (inst *subagentInstance) onAgentEvent(ev agent.AgentEvent) {
	switch e := ev.(type) {
	case agent.ToolExecutionStartEvent:
		detail := "tool: " + e.ToolName
		inst.handle.Update(func(j *jobs.Job) { j.StateDetail = detail })
		argsText := ""
		if len(e.Args) > 0 {
			argsText = oneLineSummary(string(e.Args), 120)
		}
		inst.appendTranscript(jobs.TranscriptEntry{
			Role:     "tool",
			ToolName: e.ToolName,
			Text:     fmt.Sprintf("%s %s", e.ToolName, argsText),
		})
	case agent.ToolExecutionEndEvent:
		if e.IsError {
			inst.appendTranscript(jobs.TranscriptEntry{
				Role:     "tool",
				ToolName: e.ToolName,
				IsError:  true,
				Text:     fmt.Sprintf("%s failed", e.ToolName),
			})
		}
		inst.handle.Update(func(j *jobs.Job) { j.StateDetail = "thinking" })
	case agent.MessageEndEvent:
		if e.Message.Assistant != nil {
			if txt := extractAssistantMessageText(e.Message.Assistant); txt != "" {
				inst.appendTranscript(jobs.TranscriptEntry{
					Role: "assistant",
					Text: txt,
				})
			}
		}
	}
}

func (inst *subagentInstance) deliver(msg jobs.HubMessage) error {
	formatted := fmt.Sprintf("[Message from %s]:\n%s", msg.From, msg.Body)
	inst.appendTranscript(jobs.TranscriptEntry{
		Role: "message",
		Text: fmt.Sprintf("from %s: %s", msg.From, msg.Body),
	})
	inst.mu.Lock()
	if inst.closed {
		inst.mu.Unlock()
		return fmt.Errorf("subagent %s is closed", inst.id)
	}
	isRunning := inst.running
	sess := inst.sess
	inst.mu.Unlock()

	if isRunning && sess != nil {
		sess.QueueSteer(formatted, nil)
		return nil
	}
	select {
	case inst.inbox <- msg:
		return nil
	default:
		return fmt.Errorf("subagent %s inbox is full", inst.id)
	}
}

func (inst *subagentInstance) kill() {
	inst.mu.Lock()
	if inst.closed {
		inst.mu.Unlock()
		return
	}
	inst.closed = true
	cancel := inst.cancel
	sess := inst.sess
	inst.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if sess != nil {
		sess.RequestAbort()
	}
}

func (inst *subagentInstance) runLoop(ctx context.Context, initialPrompt string, unsub func()) {
	defer func() {
		if unsub != nil {
			unsub()
		}
		inst.mu.Lock()
		inst.running = false
		inst.closed = true
		tail := inst.lastOutput
		if tail == "" && inst.lastErr != "" {
			tail = inst.lastErr
		}
		keepWT := inst.keepWorktree
		wtPath := inst.worktreePath
		wtBranch := inst.worktreeBranch
		if inst.turnWaiter != nil {
			select {
			case <-inst.turnWaiter:
			default:
				close(inst.turnWaiter)
			}
		}
		inst.mu.Unlock()

		if inst.sess != nil {
			_ = inst.sess.Close()
		}
		if inst.svcs != nil {
			inst.svcs.Close()
		}
		if !keepWT && (wtPath != "" || wtBranch != "") {
			RemoveWorktree(context.Background(), inst.repoCWD, wtPath, wtBranch)
		}
		inst.handle.End(jobs.StatusDone, nil, tail)
		close(inst.done)
	}()

	runPrompt := func(promptText string, notifyOnFinish bool) {
		inst.mu.Lock()
		inst.running = true
		inst.mu.Unlock()
		inst.handle.Update(func(j *jobs.Job) {
			j.Status = jobs.StatusRunning
			j.StateDetail = "thinking"
		})
		inst.appendTranscript(jobs.TranscriptEntry{Role: "user", Text: promptText})

		_, err := inst.sess.Send(ctx, promptText)

		var reply string
		if last := inst.sess.LastAssistantText(); last != nil {
			reply = strings.TrimSpace(*last)
		}
		if err != nil && ctx.Err() == nil {
			if reply == "" {
				reply = "Error: " + err.Error()
			}
		}

		inst.mu.Lock()
		inst.running = false
		inst.lastOutput = reply
		if err != nil {
			inst.lastErr = err.Error()
		} else {
			inst.lastErr = ""
		}
		if inst.turnWaiter != nil {
			select {
			case <-inst.turnWaiter:
			default:
				close(inst.turnWaiter)
			}
		}
		inst.mu.Unlock()

		if ctx.Err() != nil {
			return
		}

		if err != nil {
			inst.handle.Update(func(j *jobs.Job) {
				j.Status = jobs.StatusIdle
				j.StateDetail = "error: " + oneLineSummary(err.Error(), 80)
				j.Tail = reply
				j.LastMessage = reply
			})
		} else {
			inst.handle.Update(func(j *jobs.Job) {
				j.Status = jobs.StatusIdle
				j.StateDetail = ""
				j.Tail = reply
				j.LastMessage = reply
			})
		}

		if notifyOnFinish && !inst.silentParent && reply != "" {
			if inst.parentID == "" || inst.parentID == jobs.RootAgentID {
				inst.handle.NotifyParent(reply)
			} else {
				_, _ = inst.mgr.hub.SendMessage(inst.id, inst.parentID, reply)
			}
		}
	}

	runPrompt(initialPrompt, true)

	for {
		select {
		case <-ctx.Done():
			return
		case msg := <-inst.inbox:
			if ctx.Err() != nil {
				return
			}
			formatted := fmt.Sprintf("[Message from %s]:\n%s", msg.From, msg.Body)
			runPrompt(formatted, true)
		}
	}
}

func parentRecipient(parentID string) string {
	if parentID == "" {
		return jobs.RootAgentID
	}
	return parentID
}

func oneLineSummary(s string, maxLen int) string {
	s = strings.Join(strings.Fields(s), " ")
	if maxLen > 0 && len(s) > maxLen {
		return s[:maxLen-3] + "..."
	}
	return s
}

func extractAssistantMessageText(msg *agent.AssistantMessage) string {
	if msg == nil {
		return ""
	}
	var parts []string
	for _, block := range msg.Content {
		if tc, ok := block.(ai.TextContent); ok && strings.TrimSpace(tc.Text) != "" {
			parts = append(parts, strings.TrimSpace(tc.Text))
		}
	}
	return strings.Join(parts, "\n")
}

// MarshalJSONRaw encodes v to indented JSON for tool results.
func marshalToolJSON(v any) string {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Sprintf("%+v", v)
	}
	return string(b)
}
