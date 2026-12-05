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
	config    config
	cursor    int
	editing   bool
	input     textinput.Model
	notice    string
	busy      bool
	width     int
	state     status
	statusErr error
}

var menuNames = []string{"文档路径", "钉钉账号目录", "UID", "数据库版本", "同步间隔", "保存设置", "查看状态", "启动后台", "停止后台", "立即同步"}

func newTUI(c config) tuiModel {
	in := textinput.New()
	in.CharLimit = 1024
	in.Prompt = ""
	return tuiModel{config: c, input: in, width: 80}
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
	green := lipgloss.NewStyle().Foreground(lipgloss.Color("10"))
	yellow := lipgloss.NewStyle().Foreground(lipgloss.Color("11"))
	red := lipgloss.NewStyle().Foreground(lipgloss.Color("9"))
	dim := lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	out := make([]string, 0, len(s.Phases)+1)
	for i, p := range s.Phases {
		last := i == len(s.Phases)-1
		icon, style := "○", dim
		switch {
		case p.Done:
			icon, style = "✓", green
		case last && (s.Phase == "同步失败" || s.Phase == "已停止"):
			icon, style = "✗", red
		case last && s.Syncing:
			icon, style = "●", yellow
		}
		line := style.Render(icon+" "+p.Name) + "  " + phaseDetail(p, s, last)
		out = append(out, strings.TrimRight(line, " "))
	}
	if !s.Syncing {
		switch s.Phase {
		case "同步完成":
			out = append(out, green.Render(fmt.Sprintf("✓ 同步完成 · 新增 %d 条", s.Count)))
		case "同步失败":
			out = append(out, red.Render("✗ 同步失败"))
		case "已停止":
			out = append(out, yellow.Render("■ 同步已停止"))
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
		filled := pct * 16 / 100
		return fmt.Sprintf("[%s%s] %d%%  %d/%d %s", strings.Repeat("█", filled), strings.Repeat("░", 16-filled), pct, p.Completed, p.Total, unit)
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
	case 0:
		return m.config.Root
	case 1:
		return m.config.DataDir
	case 2:
		return m.config.UID
	case 3:
		return m.config.Version
	case 4:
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
	case 0:
		m.config.Root = v
	case 1:
		m.config.DataDir = v
	case 2:
		m.config.UID = v
	case 3:
		if v != "2" && v != "3" {
			return fmt.Errorf("版本只能是 2 或 3")
		}
		m.config.Version = v
	case 4:
		n, e := strconv.Atoi(v)
		if e != nil || n < 1 {
			return fmt.Errorf("间隔必须是大于 0 的整数")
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
		return fmt.Sprintf("未运行 · 上次成功: %s · 最近错误: %s", s.LastSuccess, s.LastError), nil
	}
	return fmt.Sprintf("运行中 · 同步中: %v · 上次成功: %s · 下次: %s · 新增: %d · 错误: %s", s.Syncing, s.LastSuccess, s.Next, s.Count, s.LastError), nil
}
func (m tuiModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch v := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = v.Width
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
		return m, nil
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
				m.input.Blur()
				m.notice = "已修改，选择“保存设置”后生效"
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
		case "left", "right", "h", "l":
			if m.cursor == 3 {
				if m.config.Version == "2" {
					m.config.Version = "3"
				} else {
					m.config.Version = "2"
				}
				m.notice = "已修改，选择“保存设置”后生效"
			}
		case "enter", " ":
			if m.busy {
				return m, nil
			}
			if m.cursor < 5 {
				m.editing = true
				m.input.SetValue(m.value())
				m.input.CursorEnd()
				m.input.Focus()
				m.notice = ""
				return m, textinput.Blink
			}
			switch m.cursor {
			case 5:
				err := saveConfig(&m.config)
				if err != nil {
					m.notice = "错误：" + err.Error()
				} else {
					m.notice = "设置已保存；后台运行时需重启后生效"
				}
			case 6:
				m.busy = true
				return m, func() tea.Msg { s, e := readStatus(); return tuiResult{s, e} }
			case 7:
				if e := saveConfig(&m.config); e != nil {
					m.notice = "错误：" + e.Error()
					return m, nil
				}
				m.busy = true
				return m, func() tea.Msg { return tuiResult{"后台已启动", startWorkerOutput(false)} }
			case 8:
				m.busy = true
				return m, func() tea.Msg {
					return tuiResult{"已请求停止；当前同步完成后后台会退出，可查看状态", callWorker("stop")}
				}
			case 9:
				m.busy = true
				return m, func() tea.Msg { return tuiResult{"已请求立即同步", commandWorkerOutput("sync", false)} }
			}
		}
	}
	return m, nil
}
func (m tuiModel) View() string {
	var b strings.Builder
	title := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("12")).Render("DingKB · 本地钉钉知识库")
	fmt.Fprintf(&b, "\n  %s\n\n", title)
	if m.statusErr != nil {
		fmt.Fprintf(&b, "  状态读取失败：%s\n\n", m.statusErr)
	} else if m.state.Running {
		fmt.Fprintln(&b, "  后台：运行中")
		for _, line := range formatPhaseLines(m.state) {
			fmt.Fprintf(&b, "  %s\n", line)
		}
		fmt.Fprintln(&b)
	} else {
		fmt.Fprint(&b, "  后台：未运行\n\n")
	}
	for i, name := range menuNames {
		pointer := "  "
		if m.cursor == i {
			pointer = "❯ "
			name = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("12")).Render(name)
		}
		value := ""
		switch i {
		case 0:
			value = m.config.Root
		case 1:
			value = m.config.DataDir
		case 2:
			value = m.config.UID
		case 3:
			value = "V" + m.config.Version
		case 4:
			value = fmt.Sprintf("%d 分钟", m.config.Minutes)
		}
		if m.editing && m.cursor == i {
			value = m.input.View() + "  (Enter 确认 · Esc 取消)"
		}
		if i < 5 {
			fmt.Fprintf(&b, "  %s%s：%s\n", pointer, name, value)
		} else {
			fmt.Fprintf(&b, "  %s%s\n", pointer, name)
		}
	}
	if m.busy {
		fmt.Fprintln(&b, "\n  正在处理，请稍候…")
	} else if m.notice != "" {
		fmt.Fprintf(&b, "\n  %s\n", m.notice)
	}
	if m.editing {
		fmt.Fprintln(&b, "\n  编辑模式：Enter 确认  Esc 取消")
	} else {
		fmt.Fprintln(&b, "\n  ↑/↓ 或 j/k 选择  Enter 操作  ←/→ 或 h/l 切换版本  q 退出")
	}
	return b.String()
}
func tui() error {
	c, e := initialConfig()
	if e != nil {
		return e
	}
	_, e = tea.NewProgram(newTUI(c), tea.WithAltScreen()).Run()
	return e
}
