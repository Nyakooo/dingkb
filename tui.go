package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

type tuiResult struct {
	message string
	err     error
}
type statusResult struct {
	state status
	err   error
}
type statusTick time.Time
type tuiModel struct {
	config        config
	cursor        int
	editing       bool
	input         textinput.Model
	notice        string
	busy          bool
	dirty         bool
	showAllPhases bool
	width         int
	height        int
	state         status
	statusErr     error
}

// menuNames 仅包含可编辑设置与操作项；账号目录、UID 与数据库版本为自动识别的只读信息。
var menuNames = []string{"文档路径", "同步间隔", "保存设置", "刷新状态", "启动后台", "停止后台", "立即同步"}

const (
	menuRoot = iota
	menuMinutes
	menuSave
	menuStatus
	menuStart
	menuStop
	menuSync
)

const (
	minTUIWidth  = 60
	minTUIHeight = 20
)

// TUI palette aligned with Scheme H (Zinc & Electric Blue).
var (
	tuiSelBg         = lipgloss.Color("#1E293B")
	tuiBrandStyle    = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#FFFFFF")).Background(lipgloss.Color("#2563EB")).Padding(0, 1)
	tuiTitleSubStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("#A1A1AA"))
	tuiCardStyle     = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("#3F3F46")).Padding(1, 2)
	tuiFocusCard     = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("#3B82F6")).Padding(1, 2)
	tuiSectionStyle  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#F4F4F5"))
	tuiLabelStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("#A1A1AA"))
	tuiValueStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("#F4F4F5"))
	tuiDimStyle      = lipgloss.NewStyle().Foreground(lipgloss.Color("#71717A"))
	tuiAccentStyle   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#60A5FA"))
	tuiGreenStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("#4ADE80"))
	tuiYellowStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("#FACC15"))
	tuiRedStyle      = lipgloss.NewStyle().Foreground(lipgloss.Color("#F87171"))
	tuiBadgeOK       = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#4ADE80")).Background(lipgloss.Color("#143826")).Padding(0, 1)
	tuiBadgeSync     = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#60A5FA")).Background(lipgloss.Color("#1E3A5F")).Padding(0, 1)
	tuiBadgeOff      = lipgloss.NewStyle().Foreground(lipgloss.Color("#A1A1AA")).Background(lipgloss.Color("#27272E")).Padding(0, 1)
	tuiBadgeWarn     = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#FACC15")).Background(lipgloss.Color("#422E12")).Padding(0, 1)
	tuiBadgeInfo     = lipgloss.NewStyle().Foreground(lipgloss.Color("#93C5FD")).Background(lipgloss.Color("#1E3A5F")).Padding(0, 1)
	tuiKeyStyle      = lipgloss.NewStyle().Foreground(lipgloss.Color("#D4D4D8")).Background(lipgloss.Color("#27272E")).Padding(0, 1)
	tuiSelAccent     = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#93C5FD")).Background(tuiSelBg)
	tuiSelValue      = lipgloss.NewStyle().Foreground(lipgloss.Color("#F4F4F5")).Background(tuiSelBg)
	tuiSelPad        = lipgloss.NewStyle().Background(tuiSelBg)
	tuiSelKey        = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#FFFFFF")).Background(lipgloss.Color("#2563EB")).Padding(0, 1)
	tuiEditBoxStyle  = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("#60A5FA")).Padding(0, 1)
	tuiDividerStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("#2E2E35"))
)

func newTUI(c config) tuiModel {
	in := textinput.New()
	in.CharLimit = 1024
	in.Prompt = "› "
	in.PromptStyle = tuiAccentStyle
	in.TextStyle = tuiValueStyle
	return tuiModel{config: c, input: in, width: 104, height: 30}
}
func (m tuiModel) Init() tea.Cmd { return fetchStatusCmd() }
func fetchStatusCmd() tea.Cmd {
	return func() tea.Msg { s, e := getStatus(); return statusResult{s, e} }
}
func nextStatusTick() tea.Cmd {
	return tea.Tick(time.Second, func(t time.Time) tea.Msg { return statusTick(t) })
}
func formatProgress(s status) string {
	if s.Phase == "" {
		if s.Syncing {
			return "同步中（后台版本不支持进度）"
		}
		return ""
	}
	if (s.Phase == "写入 Markdown" || s.Phase == "写入 SQLite" || s.Phase == "导入已有聊天记录" || s.Phase == "解析图片信息") && s.Total > 0 {
		pct := s.Completed * 100 / s.Total
		if pct > 100 {
			pct = 100
		}
		if pct < 0 {
			pct = 0
		}
		filled := pct * 20 / 100
		unit := "个文件"
		if s.Phase == "解析图片信息" || s.Phase == "写入 SQLite" {
			unit = "条"
		}
		return fmt.Sprintf("%s [%s%s] %d%%  %d/%d %s", s.Phase, strings.Repeat("█", filled), strings.Repeat("░", 20-filled), pct, s.Completed, s.Total, unit)
	}
	if s.Phase == "同步完成" {
		return "同步完成 [████████████████████] 100%"
	}
	if s.Phase == "写入 Markdown" && s.Total == 0 {
		return "写入 Markdown：没有需要更新的文件"
	}
	if s.Phase == "写入 SQLite" && s.Total == 0 {
		return "写入 SQLite：没有需要处理的消息"
	}
	if s.Phase == "扫描聊天记录" {
		return fmt.Sprintf("扫描聊天记录：已发现 %d 条（总量统计中）", s.Completed)
	}
	if s.Phase == "同步失败" || s.Phase == "已停止" {
		return s.Phase
	}
	return s.Phase + "（进度待统计）"
}
func phaseUnit(name string) string {
	switch name {
	case "写入 Markdown", "导入已有聊天记录":
		return "个文件"
	case "解析图片信息", "写入 SQLite", "扫描聊天记录":
		return "条"
	case "生成缩略图", "压缩资源":
		return "张"
	case "同步头像", "同步群头像":
		return "个"
	default:
		return "项"
	}
}

func formatElapsed(ms int64) string {
	if ms < 1000 {
		return fmt.Sprintf("%dms", ms)
	}
	return fmt.Sprintf("%.1fs", float64(ms)/1000)
}

// formatPhaseLines 把同步阶段渲染为多行清单：完成打勾，当前显示进度。
func formatPhaseLines(s status) []string {
	if len(s.Phases) == 0 {
		if p := formatProgress(s); p != "" {
			return []string{p}
		}
		return nil
	}
	out := make([]string, 0, len(s.Phases)+1)
	for i, p := range s.Phases {
		last := i == len(s.Phases)-1
		icon, style := "○", tuiDimStyle
		switch {
		case p.Done:
			icon, style = "✓", tuiGreenStyle
		case last && (s.Phase == "同步失败" || s.Phase == "已停止"):
			icon, style = "✗", tuiRedStyle
		case last && s.Syncing:
			icon, style = "●", tuiYellowStyle
		}
		detail := phaseDetail(p, s, last)
		line := style.Render(icon + " " + p.Name)
		if detail != "" {
			line += "  " + tuiDimStyle.Render(detail)
		}
		out = append(out, strings.TrimRight(line, " "))
	}
	if !s.Syncing {
		switch s.Phase {
		case "同步完成":
			out = append(out, tuiGreenStyle.Bold(true).Render(fmt.Sprintf("✓ 同步完成 · 新增 %d 条", s.Count)))
		case "同步失败":
			out = append(out, tuiRedStyle.Bold(true).Render("✗ 同步失败"))
		case "已停止":
			out = append(out, tuiYellowStyle.Bold(true).Render("■ 同步已停止"))
		}
	}
	return out
}

func phaseDetail(p phaseStatus, s status, last bool) string {
	unit := phaseUnit(p.Name)
	if p.Total > 0 {
		pct := p.Completed * 100 / p.Total
		if pct < 0 {
			pct = 0
		}
		if pct > 100 {
			pct = 100
		}
		if p.Done {
			d := fmt.Sprintf("已完成 %d/%d %s", p.Completed, p.Total, unit)
			if p.DurationMs > 0 {
				d += " · " + formatElapsed(p.DurationMs)
			}
			return d
		}
		filled := pct * 14 / 100
		return fmt.Sprintf("[%s%s] %d%%  %d/%d %s", strings.Repeat("█", filled), strings.Repeat("░", 14-filled), pct, p.Completed, p.Total, unit)
	}
	if p.Done {
		d := "已完成"
		if p.Completed > 0 {
			d += fmt.Sprintf(" · %d %s", p.Completed, unit)
		}
		if p.DurationMs > 0 {
			d += " · " + formatElapsed(p.DurationMs)
		}
		return d
	}
	if last && (s.Phase == "同步失败" || s.Phase == "已停止") {
		return "已中断"
	}
	if last && s.Syncing {
		if p.Completed > 0 {
			return fmt.Sprintf("进行中… 已发现 %d %s", p.Completed, unit)
		}
		return "进行中…"
	}
	return ""
}

func (m tuiModel) value() string {
	switch m.cursor {
	case menuRoot:
		return m.config.Root
	case menuMinutes:
		return strconv.Itoa(m.config.Minutes)
	}
	return ""
}
func (m *tuiModel) apply(v string) error {
	v = strings.TrimSpace(v)
	if v == "" {
		return fmt.Errorf("值不能为空")
	}
	switch m.cursor {
	case menuRoot:
		m.config.Root = v
	case menuMinutes:
		n, e := strconv.Atoi(v)
		if e != nil || n < 1 || n > 1440 {
			return fmt.Errorf("间隔必须是 1–1440 之间的整数")
		}
		m.config.Minutes = n
	}
	return nil
}
func getStatus() (status, error) {
	var state status
	c, e := loadConfig()
	if e != nil {
		return state, e
	}
	req, e := http.NewRequest("GET", "http://"+address+"/status", nil)
	if e != nil {
		return state, e
	}
	req.Header.Set("Authorization", c.Token)
	resp, e := (&http.Client{Timeout: 2 * time.Second}).Do(req)
	if e != nil {
		b, err := os.ReadFile(filepath.Join(configDir(), "status.json"))
		if err == nil && json.Unmarshal(b, &state) == nil {
			state.Running = false
			state.Syncing = false
			state.WebURL = ""
			return state, nil
		}
		return state, nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return state, fmt.Errorf("无法验证后台进程")
	}
	if e = json.NewDecoder(resp.Body).Decode(&state); e != nil {
		return state, e
	}
	state.Running = true
	return state, nil
}
func readStatus() (string, error) {
	s, e := getStatus()
	if e != nil {
		return "", e
	}
	if !s.Running {
		return fmt.Sprintf("未运行 · 上次成功: %s · 最近错误: %s", formatShortTime(s.LastSuccess), emptyDash(s.LastError)), nil
	}
	return fmt.Sprintf("运行中 · 同步中: %v · 上次成功: %s · 下次: %s · 新增: %d · 错误: %s", s.Syncing, formatShortTime(s.LastSuccess), formatShortTime(s.Next), s.Count, emptyDash(s.LastError)), nil
}

func (m *tuiModel) runAction(idx int) tea.Cmd {
	if m.busy {
		return nil
	}
	switch idx {
	case menuSave:
		if err := saveConfig(&m.config); err != nil {
			m.notice = "错误：" + err.Error()
		} else {
			m.dirty = false
			m.notice = "设置已保存；后台运行时需重启后生效"
		}
		return nil
	case menuStatus:
		m.busy = true
		return func() tea.Msg { s, e := readStatus(); return tuiResult{s, e} }
	case menuStart:
		if e := saveConfig(&m.config); e != nil {
			m.notice = "错误：" + e.Error()
			return nil
		}
		m.dirty = false
		m.busy = true
		return func() tea.Msg { return tuiResult{"后台已启动", startWorkerOutput(false)} }
	case menuStop:
		m.busy = true
		return func() tea.Msg {
			return tuiResult{"已请求停止；当前同步完成后后台会退出", callWorker("stop")}
		}
	case menuSync:
		m.busy = true
		return func() tea.Msg { return tuiResult{"已请求立即同步", commandWorkerOutput("sync", false)} }
	}
	return nil
}

func (m tuiModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch v := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = v.Width
		m.height = v.Height
		return m, nil
	case statusTick:
		return m, fetchStatusCmd()
	case statusResult:
		m.state, m.statusErr = v.state, v.err
		return m, nextStatusTick()
	case tuiResult:
		m.busy = false
		if v.err != nil {
			m.notice = "错误：" + v.err.Error()
		} else {
			m.notice = v.message
		}
		return m, fetchStatusCmd()
	case tea.KeyMsg:
		if v.Type == tea.KeyCtrlC {
			return m, tea.Quit
		}
		if m.editing {
			switch v.Type {
			case tea.KeyEsc:
				m.editing = false
				m.input.Blur()
				m.notice = "已取消编辑"
				return m, nil
			case tea.KeyEnter:
				if e := m.apply(m.input.Value()); e != nil {
					m.notice = "错误：" + e.Error()
					return m, nil
				}
				m.editing = false
				m.dirty = true
				m.input.Blur()
				m.notice = "已修改，按 w 或选择“保存设置”生效"
				return m, nil
			}
			var cmd tea.Cmd
			m.input, cmd = m.input.Update(v)
			return m, cmd
		}
		switch v.String() {
		case "q", "esc":
			return m, tea.Quit
		case "up", "k":
			m.cursor = (m.cursor + len(menuNames) - 1) % len(menuNames)
		case "down", "j":
			m.cursor = (m.cursor + 1) % len(menuNames)
		case "left", "h":
			if m.cursor == menuMinutes && m.config.Minutes > 1 {
				m.config.Minutes--
				m.dirty = true
				m.notice = "已修改，按 w 或选择“保存设置”生效"
			}
		case "right", "l":
			if m.cursor == menuMinutes && m.config.Minutes < 1440 {
				m.config.Minutes++
				m.dirty = true
				m.notice = "已修改，按 w 或选择“保存设置”生效"
			}
		case "w":
			return m, m.runAction(menuSave)
		case "r":
			return m, m.runAction(menuStatus)
		case "s":
			return m, m.runAction(menuStart)
		case "t":
			return m, m.runAction(menuStop)
		case "y":
			return m, m.runAction(menuSync)
		case "d":
			if detected, msg := detectAccount(m.config); msg != "" {
				m.notice = "错误：" + msg
			} else {
				m.config = detected
				if err := saveConfig(&m.config); err != nil {
					m.notice = "错误：" + err.Error()
				} else {
					m.notice = "已重新识别当前钉钉账号"
				}
			}
		case "e":
			m.showAllPhases = !m.showAllPhases
		case "enter", " ":
			if m.busy {
				return m, nil
			}
			if m.cursor <= menuMinutes {
				m.editing = true
				m.input.SetValue(m.value())
				m.input.CursorEnd()
				m.input.Focus()
				m.notice = ""
				return m, textinput.Blink
			}
			return m, m.runAction(m.cursor)
		}
	}
	return m, nil
}

func formatShortTime(v string) string {
	if strings.TrimSpace(v) == "" {
		return "—"
	}
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t.Local().Format("01-02 15:04:05")
	}
	return v
}

func emptyDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "无"
	}
	return s
}

func truncateMiddle(s string, maxWidth int) string {
	if maxWidth < 8 || lipgloss.Width(s) <= maxWidth {
		return s
	}
	r := []rune(s)
	if len(r) <= 8 {
		return s
	}
	keep := maxWidth - 3
	head := keep / 3
	if head < 3 {
		head = 3
	}
	tail := keep - head
	if tail < 3 {
		tail = 3
	}
	if head+tail >= len(r) {
		return s
	}
	return string(r[:head]) + "..." + string(r[len(r)-tail:])
}

func (m tuiModel) renderHeader(totalW int) string {
	left := tuiBrandStyle.Render("DingKB") + " " + tuiTitleSubStyle.Render("本地钉钉知识库")
	var badges []string
	if m.dirty {
		badges = append(badges, tuiBadgeWarn.Render("● 未保存"))
	}
	switch {
	case m.statusErr != nil:
		badges = append(badges, tuiRedStyle.Bold(true).Render("✗ 状态异常"))
	case m.state.Running && m.state.Syncing:
		badges = append(badges, tuiBadgeSync.Render("● 同步中"))
	case m.state.Running:
		badges = append(badges, tuiBadgeOK.Render("● 运行中"))
	default:
		badges = append(badges, tuiBadgeOff.Render("○ 未运行"))
	}
	right := strings.Join(badges, " ")
	gap := totalW - lipgloss.Width(left) - lipgloss.Width(right)
	if gap < 2 {
		return left + "  " + right
	}
	return left + strings.Repeat(" ", gap) + right
}

func (m tuiModel) renderAccountCard(cardW int) string {
	innerW := cardW - 6
	if innerW < 28 {
		innerW = 28
	}
	title := tuiSectionStyle.Render("当前账号")
	tag := tuiDimStyle.Render("自动识别 · 只读  [d] 重检")
	gap := innerW - lipgloss.Width(title) - lipgloss.Width(tag)
	if gap < 2 {
		gap = 2
	}
	head := title + strings.Repeat(" ", gap) + tag

	uid := m.config.UID
	if uid == "" {
		uid = "未识别"
	}
	ver := "V" + m.config.Version
	if m.config.Version == "" {
		ver = "—"
	}
	dir := m.config.DataDir
	if dir == "" {
		dir = "未识别"
	}
	dir = truncateMiddle(dir, innerW-12)

	lines := []string{
		head,
		"",
		tuiLabelStyle.Render("账号 UID  ") + tuiValueStyle.Render(uid) + "   " + tuiBadgeInfo.Render(ver),
		tuiLabelStyle.Render("账号目录  ") + tuiDimStyle.Render(dir),
	}
	return tuiCardStyle.Width(cardW - 2).Render(strings.Join(lines, "\n"))
}

func (m tuiModel) renderControlsCard(cardW, minHeight int) string {
	innerW := cardW - 6
	if innerW < 28 {
		innerW = 28
	}
	divider := tuiDividerStyle.Render(strings.Repeat("─", innerW))
	var lines []string
	lines = append(lines, tuiSectionStyle.Render("设置"))
	lines = append(lines, "")

	const labelW = 10
	valMax := innerW - labelW - 4
	if valMax < 12 {
		valMax = 12
	}

	for i := menuRoot; i <= menuMinutes; i++ {
		selected := m.cursor == i
		label := menuNames[i]
		var val string
		switch i {
		case menuRoot:
			val = truncateMiddle(m.config.Root, valMax)
		case menuMinutes:
			val = fmt.Sprintf("%d 分钟", m.config.Minutes)
			if selected {
				val += "  ←/→"
			}
		}

		pad := labelW - lipgloss.Width(label)
		if pad < 1 {
			pad = 1
		}
		if selected {
			prefix := "❯ " + label
			used := lipgloss.Width(prefix) + pad + lipgloss.Width(val)
			tail := innerW - used
			if tail < 0 {
				tail = 0
			}
			row := tuiSelAccent.Render(prefix) +
				tuiSelPad.Render(strings.Repeat(" ", pad)) +
				tuiSelValue.Render(val) +
				tuiSelPad.Render(strings.Repeat(" ", tail))
			lines = append(lines, row)
			if m.editing {
				in := m.input
				in.Width = innerW - 6
				if in.Width < 16 {
					in.Width = 16
				}
				lines = append(lines, tuiEditBoxStyle.Width(innerW-2).Render(in.View()))
			}
		} else {
			lines = append(lines, "  "+tuiLabelStyle.Render(label)+strings.Repeat(" ", pad)+tuiValueStyle.Render(val))
		}
	}

	lines = append(lines, "", divider, tuiSectionStyle.Render("操作"), "")

	hotkeys := map[int]string{
		menuSave:   "w",
		menuStatus: "r",
		menuStart:  "s",
		menuStop:   "t",
		menuSync:   "y",
	}
	for i := menuSave; i < len(menuNames); i++ {
		selected := m.cursor == i
		name := menuNames[i]
		dimmed := (i == menuStart && m.state.Running) || ((i == menuStop || i == menuSync) && !m.state.Running)

		if selected {
			leftText := "❯ " + name
			keyText := tuiSelKey.Render(hotkeys[i])
			gap := innerW - lipgloss.Width(leftText) - lipgloss.Width(keyText)
			if gap < 1 {
				gap = 1
			}
			row := tuiSelAccent.Render(leftText) + tuiSelPad.Render(strings.Repeat(" ", gap)) + keyText
			lines = append(lines, row)
		} else {
			keyText := tuiKeyStyle.Render(hotkeys[i])
			left := "  " + tuiValueStyle.Render(name)
			if dimmed {
				left = "  " + tuiDimStyle.Render(name)
			}
			gap := innerW - lipgloss.Width(left) - lipgloss.Width(keyText)
			if gap < 1 {
				gap = 1
			}
			lines = append(lines, left+strings.Repeat(" ", gap)+keyText)
		}
	}

	style := tuiFocusCard.Width(cardW - 2)
	if minHeight > 2 {
		style = style.Height(minHeight - 2)
	}
	return style.Render(strings.Join(lines, "\n"))
}

func (m tuiModel) renderStatusCard(cardW, minHeight, maxPhases int) string {
	innerW := cardW - 6
	if innerW < 28 {
		innerW = 28
	}
	divider := tuiDividerStyle.Render(strings.Repeat("─", innerW))
	var lines []string
	lines = append(lines, tuiSectionStyle.Render("后台状态"))
	lines = append(lines, "")

	if m.statusErr != nil {
		lines = append(lines, tuiRedStyle.Render("✗ 状态读取失败："+m.statusErr.Error()))
	} else {
		stateText := tuiDimStyle.Render("未运行")
		if m.state.Running && m.state.Syncing {
			stateText = tuiAccentStyle.Render("运行中 · 同步中")
		} else if m.state.Running {
			stateText = tuiGreenStyle.Render("运行中 · 空闲")
		}
		errText := tuiDimStyle.Render("无")
		if m.state.LastError != "" {
			errText = tuiRedStyle.Render(truncateMiddle(m.state.LastError, innerW-12))
		}
		lines = append(lines,
			tuiLabelStyle.Render("进程状态  ")+stateText,
			tuiLabelStyle.Render("上次成功  ")+tuiValueStyle.Render(formatShortTime(m.state.LastSuccess)),
			tuiLabelStyle.Render("下次同步  ")+tuiValueStyle.Render(formatShortTime(m.state.Next)),
			tuiLabelStyle.Render("最近新增  ")+tuiValueStyle.Render(fmt.Sprintf("%d 条", m.state.Count)),
			tuiLabelStyle.Render("最近错误  ")+errText,
		)
	}

	phaseLines := formatPhaseLines(m.state)
	if len(phaseLines) > 0 {
		lines = append(lines, "", divider)
		head := tuiSectionStyle.Render("同步进度")
		if len(phaseLines) > maxPhases && maxPhases > 0 {
			hint := tuiDimStyle.Render("按 e 展开全部")
			if m.showAllPhases {
				hint = tuiDimStyle.Render("按 e 收起")
			}
			gap := innerW - lipgloss.Width(head) - lipgloss.Width(hint)
			if gap < 2 {
				gap = 2
			}
			head += strings.Repeat(" ", gap) + hint
		}
		lines = append(lines, head, "")

		visible := phaseLines
		if !m.showAllPhases && maxPhases > 0 && len(phaseLines) > maxPhases {
			hidden := len(phaseLines) - maxPhases
			visible = append([]string{tuiDimStyle.Render(fmt.Sprintf("… 已折叠前 %d 个已完成阶段", hidden))}, phaseLines[hidden:]...)
		}
		lines = append(lines, visible...)
	}

	style := tuiCardStyle.Width(cardW - 2)
	if minHeight > 2 {
		style = style.Height(minHeight - 2)
	}
	return style.Render(strings.Join(lines, "\n"))
}

func (m tuiModel) renderNotice() string {
	if m.busy {
		return tuiAccentStyle.Render("◌ 正在处理，请稍候…")
	}
	if m.notice == "" {
		return ""
	}
	if strings.HasPrefix(m.notice, "错误：") {
		return tuiRedStyle.Render("✗ " + m.notice)
	}
	return tuiGreenStyle.Render("✓ " + m.notice)
}

func (m tuiModel) renderHelp() string {
	if m.editing {
		return tuiKeyStyle.Render("Enter") + tuiDimStyle.Render(" 确认  ") +
			tuiKeyStyle.Render("Esc") + tuiDimStyle.Render(" 取消")
	}
	return tuiKeyStyle.Render("↑/↓") + tuiDimStyle.Render(" 选择  ") +
		tuiKeyStyle.Render("Enter") + tuiDimStyle.Render(" 编辑/执行  ") +
		tuiKeyStyle.Render("w") + tuiDimStyle.Render(" 保存  ") +
		tuiKeyStyle.Render("s/t") + tuiDimStyle.Render(" 启停  ") +
		tuiKeyStyle.Render("y") + tuiDimStyle.Render(" 同步  ") +
		tuiKeyStyle.Render("d") + tuiDimStyle.Render(" 重检账号  ") +
		tuiKeyStyle.Render("q") + tuiDimStyle.Render(" 退出")
}

func (m tuiModel) renderTooSmall() string {
	msg := strings.Join([]string{
		tuiBrandStyle.Render("DingKB"),
		"",
		tuiYellowStyle.Bold(true).Render("终端窗口过小"),
		tuiLabelStyle.Render(fmt.Sprintf("当前：%d × %d", m.width, m.height)),
		tuiLabelStyle.Render(fmt.Sprintf("最小：%d × %d", minTUIWidth, minTUIHeight)),
		"",
		tuiDimStyle.Render("请放大窗口，或按 q 退出"),
	}, "\n")
	box := tuiCardStyle.Render(msg)
	return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, box)
}

func (m tuiModel) View() string {
	if m.width > 0 && m.height > 0 && (m.width < minTUIWidth || m.height < minTUIHeight) {
		return m.renderTooSmall()
	}

	totalW := m.width - 4
	if totalW < minTUIWidth-4 {
		totalW = minTUIWidth - 4
	}

	header := m.renderHeader(totalW)
	notice := m.renderNotice()
	help := m.renderHelp()

	footerParts := []string{}
	if notice != "" {
		footerParts = append(footerParts, notice)
	}
	footerParts = append(footerParts, help)
	footer := strings.Join(footerParts, "\n")

	// 计算平铺主区域可用高度（扣除上下边距 2 行、header、footer 及间距）。
	bodyH := 0
	if m.height > 0 {
		bodyH = m.height - 2 - lipgloss.Height(header) - lipgloss.Height(footer) - 2
		if bodyH < 12 {
			bodyH = 12
		}
	}

	var body string
	if totalW >= 96 {
		leftW := totalW * 46 / 100
		if leftW < 46 {
			leftW = 46
		}
		if leftW > 74 {
			leftW = 74
		}
		rightW := totalW - leftW - 2

		accountCard := m.renderAccountCard(leftW)
		accountH := lipgloss.Height(accountCard)
		controlsMinH := 0
		if bodyH > accountH {
			controlsMinH = bodyH - accountH
		}
		controlsCard := m.renderControlsCard(leftW, controlsMinH)
		leftCol := lipgloss.JoinVertical(lipgloss.Left, accountCard, controlsCard)
		colH := lipgloss.Height(leftCol)
		if bodyH > colH {
			colH = bodyH
		}

		// 右侧状态卡片除头部与指标外，其余高度全部动态分配给同步阶段清单。
		maxPhases := colH - 16
		if maxPhases < 3 {
			maxPhases = 3
		}
		statusCard := m.renderStatusCard(rightW, colH, maxPhases)
		body = lipgloss.JoinHorizontal(lipgloss.Top, leftCol, "  ", statusCard)
	} else {
		accountCard := m.renderAccountCard(totalW)
		controlsCard := m.renderControlsCard(totalW, 0)
		usedH := lipgloss.Height(accountCard) + lipgloss.Height(controlsCard)
		remainH := bodyH - usedH
		maxPhases := remainH - 15
		if maxPhases < 2 {
			maxPhases = 2
		}
		statusMinH := 0
		if remainH > 8 {
			statusMinH = remainH
		}
		statusCard := m.renderStatusCard(totalW, statusMinH, maxPhases)
		body = lipgloss.JoinVertical(lipgloss.Left, accountCard, controlsCard, statusCard)
	}

	content := header + "\n\n" + body
	if m.height > 0 {
		spacer := m.height - 2 - lipgloss.Height(content) - lipgloss.Height(footer)
		if spacer < 1 {
			spacer = 1
		}
		content += strings.Repeat("\n", spacer) + footer
	} else {
		content += "\n\n" + footer
	}
	return lipgloss.NewStyle().Padding(1, 2).Render(content)
}

func tui() error {
	c, e := initialConfig()
	if e != nil {
		return e
	}
	_, e = tea.NewProgram(newTUI(c), tea.WithAltScreen()).Run()
	return e
}
