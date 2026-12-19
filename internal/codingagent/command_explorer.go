package codingagent

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/MichaelKinsy/PiG/tui"
	"github.com/MichaelKinsy/PiG/tui/widthx"
)

// CommandExplorerItem is one slash command entry shown in the command explorer modal.
// µPi: backs the `//` Mason-style command explorer overlay.
type CommandExplorerItem struct {
	Name           string
	Group          string
	Description    string
	ArgumentHint   string
	TakesArguments bool
}

// CommandExplorerOptions configures a CommandExplorerComponent.
type CommandExplorerOptions struct {
	Rows          func() int
	RequestRender func()
	OnSelect      func(CommandExplorerItem)
	OnClose       func()
}

// CommandExplorerComponent is a modal palette for discovering, grouping, and
// fuzzy-filtering slash commands.
type CommandExplorerComponent struct {
	items []CommandExplorerItem
	opts  CommandExplorerOptions

	tabs      []string // ["All", <group1>, <group2>, ...]
	activeTab int      // index into tabs
	query     string   // fuzzy filter query
	filtered  []int    // indices into items matching activeTab + query
	selected  int      // index into filtered
	scroll    int      // first visible row in filtered
	dirty     bool
}

var builtinGroupOrder = []string{
	"Session",
	"Model",
	"Workflow",
	"Config",
	"Info",
}

var trailingGroupOrder = []string{
	"Prompts",
	"Skills",
	"Uncategorized",
}

// NewCommandExplorerComponent builds a CommandExplorerComponent over items.
func NewCommandExplorerComponent(items []CommandExplorerItem, opts CommandExplorerOptions) *CommandExplorerComponent {
	c := &CommandExplorerComponent{
		items: slices.Clone(items),
		opts:  opts,
		dirty: true,
	}
	c.tabs = buildExplorerTabs(c.items)
	c.applyFilter()
	return c
}

func buildExplorerTabs(items []CommandExplorerItem) []string {
	seen := make(map[string]bool)
	for _, item := range items {
		g := strings.TrimSpace(item.Group)
		if g == "" {
			g = "Other"
		}
		seen[g] = true
	}

	tabs := []string{"All"}
	added := map[string]bool{"All": true}
	for _, g := range builtinGroupOrder {
		if seen[g] && !added[g] {
			tabs = append(tabs, g)
			added[g] = true
		}
	}

	var custom []string
	trailingSet := map[string]bool{}
	for _, g := range trailingGroupOrder {
		trailingSet[g] = true
	}
	for g := range seen {
		if !added[g] && !trailingSet[g] {
			custom = append(custom, g)
		}
	}
	slices.Sort(custom)
	for _, g := range custom {
		tabs = append(tabs, g)
		added[g] = true
	}

	for _, g := range trailingGroupOrder {
		if seen[g] && !added[g] {
			tabs = append(tabs, g)
			added[g] = true
		}
	}
	return tabs
}

// Invalidate marks the component dirty for the next render.
func (c *CommandExplorerComponent) Invalidate() {
	c.dirty = true
}

// IsDirty reports whether the component needs re-rendering.
func (c *CommandExplorerComponent) IsDirty() bool {
	return c.dirty
}

func (c *CommandExplorerComponent) rows() int {
	if c.opts.Rows != nil {
		return max(10, c.opts.Rows())
	}
	return 20
}

func (c *CommandExplorerComponent) listRows() int {
	// 5 fixed rows: tabs, rule, search, rule, footer.
	return max(3, c.rows()-5)
}

func (c *CommandExplorerComponent) activeGroup() string {
	if c.activeTab <= 0 || c.activeTab >= len(c.tabs) {
		return ""
	}
	return c.tabs[c.activeTab]
}

func (c *CommandExplorerComponent) groupCount(group string) int {
	if group == "" || group == "All" {
		return len(c.items)
	}
	n := 0
	for _, item := range c.items {
		g := strings.TrimSpace(item.Group)
		if g == "" {
			g = "Other"
		}
		if g == group {
			n++
		}
	}
	return n
}

func (c *CommandExplorerComponent) applyFilter() {
	group := c.activeGroup()
	q := strings.TrimSpace(c.query)

	type scoredItem struct {
		idx   int
		score float64
	}
	var matches []scoredItem
	var fuzzyQ tui.FuzzyQuery
	if q != "" {
		fuzzyQ = tui.NewFuzzyQuery(q)
	}

	for i, item := range c.items {
		itemGroup := strings.TrimSpace(item.Group)
		if itemGroup == "" {
			itemGroup = "Other"
		}
		if group != "" && itemGroup != group {
			continue
		}
		if q == "" {
			matches = append(matches, scoredItem{idx: i})
			continue
		}
		nameMatch := tui.NewFuzzyText(item.Name).Match(fuzzyQ)
		if nameMatch.Matches {
			matches = append(matches, scoredItem{idx: i, score: nameMatch.Score})
			continue
		}
		groupMatch := tui.NewFuzzyText(itemGroup).Match(fuzzyQ)
		if groupMatch.Matches {
			matches = append(matches, scoredItem{idx: i, score: groupMatch.Score + 40})
			continue
		}
		descMatch := tui.NewFuzzyText(item.Description).Match(fuzzyQ)
		if descMatch.Matches {
			matches = append(matches, scoredItem{idx: i, score: descMatch.Score + 80})
			continue
		}
	}

	if q != "" {
		slices.SortStableFunc(matches, func(a, b scoredItem) int {
			return cmp.Compare(a.score, b.score)
		})
	}

	c.filtered = make([]int, len(matches))
	for i, m := range matches {
		c.filtered[i] = m.idx
	}
	c.selected = 0
	c.scroll = 0
	c.dirty = true
}

func (c *CommandExplorerComponent) clampSelection() {
	if len(c.filtered) == 0 {
		c.selected = 0
		c.scroll = 0
		return
	}
	c.selected = max(0, min(c.selected, len(c.filtered)-1))
	vis := c.listRows()
	if c.selected < c.scroll {
		c.scroll = c.selected
	} else if c.selected >= c.scroll+vis {
		c.scroll = c.selected - vis + 1
	}
	maxScroll := max(0, len(c.filtered)-vis)
	c.scroll = max(0, min(c.scroll, maxScroll))
}

// HandleInput handles keyboard navigation, tab switching, fuzzy search, and selection.
func (c *CommandExplorerComponent) HandleInput(data string) {
	kb := tui.GetTUIKeybindings()
	listRows := c.listRows()

	switch {
	case kb.Matches(data, tui.KBSelectCancel):
		if c.opts.OnClose != nil {
			c.opts.OnClose()
		}
		return

	case kb.Matches(data, tui.KBSelectConfirm):
		if len(c.filtered) > 0 && c.selected >= 0 && c.selected < len(c.filtered) {
			item := c.items[c.filtered[c.selected]]
			if c.opts.OnSelect != nil {
				c.opts.OnSelect(item)
			}
		} else if c.opts.OnClose != nil {
			c.opts.OnClose()
		}
		return

	case tui.MatchesKeyID(data, "tab"), tui.MatchesKeyID(data, "right"):
		if len(c.tabs) > 1 {
			c.activeTab = (c.activeTab + 1) % len(c.tabs)
			c.applyFilter()
		}

	case tui.MatchesKeyID(data, "shift+tab"), tui.MatchesKeyID(data, "left"):
		if len(c.tabs) > 1 {
			c.activeTab = (c.activeTab - 1 + len(c.tabs)) % len(c.tabs)
			c.applyFilter()
		}

	case kb.Matches(data, tui.KBSelectUp), tui.MatchesKeyID(data, "ctrl+p"):
		if len(c.filtered) > 0 {
			c.selected = (c.selected - 1 + len(c.filtered)) % len(c.filtered)
			c.clampSelection()
			c.dirty = true
		}

	case kb.Matches(data, tui.KBSelectDown), tui.MatchesKeyID(data, "ctrl+n"):
		if len(c.filtered) > 0 {
			c.selected = (c.selected + 1) % len(c.filtered)
			c.clampSelection()
			c.dirty = true
		}

	case kb.Matches(data, tui.KBSelectPageUp):
		if len(c.filtered) > 0 {
			c.selected = max(0, c.selected-listRows)
			c.clampSelection()
			c.dirty = true
		}

	case kb.Matches(data, tui.KBSelectPageDown):
		if len(c.filtered) > 0 {
			c.selected = min(len(c.filtered)-1, c.selected+listRows)
			c.clampSelection()
			c.dirty = true
		}

	case tui.MatchesKeyID(data, "home"):
		if len(c.filtered) > 0 {
			c.selected = 0
			c.clampSelection()
			c.dirty = true
		}

	case tui.MatchesKeyID(data, "end"):
		if len(c.filtered) > 0 {
			c.selected = len(c.filtered) - 1
			c.clampSelection()
			c.dirty = true
		}

	case tui.MatchesKeyID(data, "ctrl+u"):
		if c.query != "" {
			c.query = ""
			c.applyFilter()
		}

	case kb.Matches(data, tui.KBEditorDeleteCharBack), tui.MatchesKeyID(data, "backspace"), data == "\x7f", data == "\b":
		if len(c.query) > 0 {
			_, size := utf8.DecodeLastRuneInString(c.query)
			c.query = c.query[:len(c.query)-size]
			c.applyFilter()
		}

	default:
		if appended := extractPrintableRunes(data); appended != "" {
			c.query += appended
			c.applyFilter()
		} else {
			return
		}
	}

	if c.opts.RequestRender != nil {
		c.opts.RequestRender()
	}
}

func extractPrintableRunes(data string) string {
	if data == "" || strings.HasPrefix(data, "\x1b") {
		return ""
	}
	var b strings.Builder
	for _, r := range data {
		if unicode.IsControl(r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// Render renders the tab bar, search input, filtered command list, and footer.
func (c *CommandExplorerComponent) Render(width int) []string {
	c.dirty = false
	if width < 10 {
		width = 10
	}
	t := tui.ActiveTheme()
	rule := t.Fg("border", strings.Repeat("─", width))

	lines := make([]string, 0, c.rows())
	lines = append(lines, explorerPad(c.renderTabBar(width, t), width))
	lines = append(lines, rule)
	lines = append(lines, explorerPad(c.renderSearchBar(width, t), width))
	lines = append(lines, rule)

	vis := c.listRows()
	c.clampSelection()
	showGroupBadge := c.activeTab == 0

	if len(c.filtered) == 0 {
		msg := "No commands in this group."
		if strings.TrimSpace(c.query) != "" {
			msg = fmt.Sprintf("No commands matching %q.", c.query)
		}
		lines = append(lines, explorerPad(t.Fg("muted", "  "+msg), width))
		for i := 1; i < vis; i++ {
			lines = append(lines, strings.Repeat(" ", width))
		}
	} else {
		end := min(len(c.filtered), c.scroll+vis)
		for row := c.scroll; row < end; row++ {
			item := c.items[c.filtered[row]]
			selected := row == c.selected
			lines = append(lines, explorerPad(c.renderItemRow(item, selected, showGroupBadge, width, t), width))
		}
		for rendered := end - c.scroll; rendered < vis; rendered++ {
			lines = append(lines, strings.Repeat(" ", width))
		}
	}

	lines = append(lines, explorerPad(c.renderFooter(width, t), width))
	return lines
}

func (c *CommandExplorerComponent) renderTabBar(width int, t *tui.Theme) string {
	type tabText struct {
		plain string
		style string
	}
	rendered := make([]tabText, len(c.tabs))
	for i, name := range c.tabs {
		count := c.groupCount(name)
		label := fmt.Sprintf("%s (%d)", name, count)
		if i == c.activeTab {
			rendered[i] = tabText{
				plain: "[" + label + "]",
				style: t.Fg("accent", t.Bold("["+label+"]")),
			}
		} else {
			rendered[i] = tabText{
				plain: " " + label + " ",
				style: t.Fg("muted", " "+label+" "),
			}
		}
	}

	// Window around activeTab if all tabs don't fit on one line.
	start := 0
	end := len(rendered)
	totalW := func(s, e int) int {
		w := 0
		for i := s; i < e; i++ {
			if i > s {
				w++
			}
			w += widthx.VisibleWidth(rendered[i].plain)
		}
		if s > 0 {
			w += 2 // "‹ "
		}
		if e < len(rendered) {
			w += 2 // " ›"
		}
		return w
	}

	if totalW(start, end) > width {
		start = c.activeTab
		end = c.activeTab + 1
		for {
			expanded := false
			if start > 0 && totalW(start-1, end) <= width {
				start--
				expanded = true
			}
			if end < len(rendered) && totalW(start, end+1) <= width {
				end++
				expanded = true
			}
			if !expanded {
				break
			}
		}
	}

	var b strings.Builder
	if start > 0 {
		b.WriteString(t.Fg("muted", "‹ "))
	}
	for i := start; i < end; i++ {
		if i > start {
			b.WriteByte(' ')
		}
		b.WriteString(rendered[i].style)
	}
	if end < len(rendered) {
		b.WriteString(t.Fg("muted", " ›"))
	}
	return b.String()
}

func (c *CommandExplorerComponent) renderSearchBar(width int, t *tui.Theme) string {
	prefix := t.Fg("accent", "> ")
	if c.query == "" {
		return prefix + t.Fg("muted", "Type to fuzzy-filter commands...")
	}
	maxQueryW := max(1, width-4)
	q := widthx.TruncateToWidth(c.query, maxQueryW, "…", false)
	return prefix + q + t.Fg("accent", "█")
}

func (c *CommandExplorerComponent) renderItemRow(item CommandExplorerItem, selected, showGroup bool, width int, t *tui.Theme) string {
	pointer := "  "
	if selected {
		pointer = t.Fg("accent", "› ")
	}

	cmdText := "/" + item.Name
	hintText := ""
	if item.ArgumentHint != "" {
		hintText = " " + item.ArgumentHint
	}

	groupBadge := ""
	groupBadgeW := 0
	if showGroup && width >= 44 {
		g := strings.TrimSpace(item.Group)
		if g == "" {
			g = "Other"
		}
		badgePlain := "[" + g + "]"
		groupBadgeW = widthx.VisibleWidth(badgePlain) + 2
		groupBadge = "  " + t.Fg("muted", badgePlain)
	}

	// Reserve space for pointer (2) + command + optional hint + description + optional badge.
	cmdColMax := min(34, max(16, width/3))
	leftPlain := cmdText + hintText
	if widthx.VisibleWidth(leftPlain) > cmdColMax {
		leftPlain = widthx.TruncateToWidth(leftPlain, cmdColMax, "…", false)
	}
	leftPad := max(0, cmdColMax-widthx.VisibleWidth(leftPlain))

	var leftStyled string
	cmdW := widthx.VisibleWidth(cmdText)
	if cmdW >= widthx.VisibleWidth(leftPlain) {
		if selected {
			leftStyled = t.Fg("accent", t.Bold(leftPlain))
		} else {
			leftStyled = t.Bold(leftPlain)
		}
	} else if strings.HasPrefix(leftPlain, cmdText) {
		trimmedHint := strings.TrimPrefix(leftPlain, cmdText)
		if selected {
			leftStyled = t.Fg("accent", t.Bold(cmdText)) + t.Fg("muted", trimmedHint)
		} else {
			leftStyled = t.Bold(cmdText) + t.Fg("muted", trimmedHint)
		}
	} else {
		if selected {
			leftStyled = t.Fg("accent", t.Bold(leftPlain))
		} else {
			leftStyled = t.Bold(leftPlain)
		}
	}

	descMax := width - 2 - cmdColMax - 2 - groupBadgeW
	desc := ""
	if descMax > 4 && item.Description != "" {
		desc = "  " + t.Fg("muted", widthx.TruncateToWidth(item.Description, descMax, "…", false))
	}

	row := pointer + leftStyled + strings.Repeat(" ", leftPad) + desc
	if groupBadge != "" {
		used := widthx.VisibleWidth(row)
		gap := width - used - groupBadgeW
		if gap >= 0 {
			row += strings.Repeat(" ", gap) + groupBadge
		}
	}
	return row
}

func (c *CommandExplorerComponent) renderFooter(width int, t *tui.Theme) string {
	hints := "Enter select · Tab/←→ group · ↑↓ move · Esc close"
	pos := ""
	if len(c.filtered) > 0 {
		pos = fmt.Sprintf("%d/%d", c.selected+1, len(c.filtered))
	} else {
		pos = "0/0"
	}
	posW := widthx.VisibleWidth(pos)
	maxHintW := max(0, width-posW-2)
	hintsTrunc := widthx.TruncateToWidth(hints, maxHintW, "…", false)
	gap := max(1, width-widthx.VisibleWidth(hintsTrunc)-posW)
	return t.Fg("muted", hintsTrunc+strings.Repeat(" ", gap)+pos)
}

func explorerPad(text string, width int) string {
	if width <= 0 {
		return ""
	}
	text = widthx.TruncateToWidth(text, width, "", false)
	if pad := width - widthx.VisibleWidth(text); pad > 0 {
		return text + strings.Repeat(" ", pad)
	}
	return text
}

func (m *InteractiveMode) collectCommandExplorerItems() []CommandExplorerItem {
	builtins := BuiltinSlashCommands()
	items := make([]CommandExplorerItem, 0, len(builtins)+len(m.promptTemplates))

	for _, b := range builtins {
		if b.Hidden || strings.HasPrefix(b.Name, "probe-") {
			continue
		}
		group := b.Group
		if group == "" {
			group = "General"
		}
		items = append(items, CommandExplorerItem{
			Name:           b.Name,
			Group:          group,
			Description:    b.Description,
			ArgumentHint:   b.ArgumentHint,
			TakesArguments: b.TakesArguments,
		})
	}

	if m.newRunner != nil {
		builtinNames := upstreamBuiltinCommandNames()
		for _, rc := range m.newRunner.Commands() {
			if _, conflicts := builtinNames[rc.Name]; conflicts {
				continue
			}
			group := strings.TrimSpace(rc.Group)
			if group == "" {
				group = "Uncategorized"
			}
			items = append(items, CommandExplorerItem{
				Name:           rc.Name,
				Group:          group,
				Description:    rc.Description,
				TakesArguments: true,
			})
		}
	}

	for _, pt := range m.promptTemplates {
		items = append(items, CommandExplorerItem{
			Name:           pt.Name,
			Group:          "Prompts",
			Description:    pt.Description,
			ArgumentHint:   pt.ArgumentHint,
			TakesArguments: pt.ArgumentHint != "",
		})
	}

	skillCommandsEnabled := m.opts.SettingsManager == nil || m.opts.SettingsManager.GetEnableSkillCommands()
	if skillCommandsEnabled {
		for _, s := range m.opts.Skills {
			items = append(items, CommandExplorerItem{
				Name:           "skill:" + s.Name,
				Group:          "Skills",
				Description:    s.Description,
				TakesArguments: true,
			})
		}
	}

	return items
}

// openCommandExplorer opens the Mason-style slash command explorer modal.
// µPi: triggered by typing `//` in an empty editor.
func (m *InteractiveMode) openCommandExplorer() {
	if m.tuiInst == nil {
		return
	}
	if m.commandExplorer != nil {
		if m.tuiInst.ActiveOverlay() != nil {
			return
		}
		m.commandExplorer = nil
	}
	var handle *tui.OverlayHandle
	var explorer *CommandExplorerComponent
	closeExplorer := func() {
		if handle != nil {
			handle.Hide()
			handle = nil
		}
		m.commandExplorer = nil
		m.requestRender()
	}
	explorer = NewCommandExplorerComponent(m.collectCommandExplorerItems(), CommandExplorerOptions{
		Rows: func() int {
			return max(12, m.tuiInst.Height()*70/100-2)
		},
		RequestRender: m.requestRender,
		OnClose:       closeExplorer,
		OnSelect: func(item CommandExplorerItem) {
			closeExplorer()
			prefill := "/" + item.Name
			if item.TakesArguments || item.ArgumentHint != "" {
				prefill += " "
			}
			if m.editor != nil {
				m.editor.SetText(prefill)
			}
			m.requestRender()
		},
	})
	m.commandExplorer = explorer
	handle = m.tuiInst.ShowOverlay(explorer, tui.OverlayOptions{
		Title:          "Commands",
		WidthFraction:  0.85,
		HeightFraction: 0.70,
	})
	m.requestRender()
}
