package main

import (
	tea "github.com/charmbracelet/bubbletea"
	"strings"
	"testing"
)

func press(m tuiModel, k string) (tuiModel, tea.Cmd) {
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)})
	return next.(tuiModel), cmd
}
func TestNavigationAndEditing(t *testing.T) {
	m := newTUI(config{Root: "old", Version: "3", Minutes: 10})
	m, _ = press(m, "j")
	if m.cursor != 1 {
		t.Fatal("j 未向下")
	}
	m, _ = press(m, "k")
	if m.cursor != 0 {
		t.Fatal("k 未向上")
	}
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = next.(tuiModel)
	if !m.editing {
		t.Fatal("未进入编辑")
	}
	m, _ = press(m, "q")
	if !m.editing || !strings.Contains(m.input.Value(), "q") {
		t.Fatal("编辑时 q 应输入")
	}
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = next.(tuiModel)
	if m.editing || m.config.Root != "old" {
		t.Fatal("Esc 应取消")
	}
	m, _ = press(m, "k")
	if m.cursor != len(menuNames)-1 {
		t.Fatal("应循环选择")
	}
	m.cursor = 3
	m, _ = press(m, "h")
	if m.config.Version != "2" {
		t.Fatal("h 应切换版本")
	}
	m, _ = press(m, "l")
	if m.config.Version != "3" {
		t.Fatal("l 应切换版本")
	}
	_, cmd := press(m, "q")
	if cmd == nil {
		t.Fatal("q 应退出")
	}
}
func TestInvalidInterval(t *testing.T) {
	m := newTUI(config{Minutes: 10})
	m.cursor = 4
	if e := m.apply("0"); e == nil || m.config.Minutes != 10 {
		t.Fatal("无效间隔不应保存")
	}
}
func TestBusyAllowsQuitAndNavigation(t *testing.T) {
	m := newTUI(config{})
	m.busy = true
	m, _ = press(m, "j")
	if m.cursor != 1 {
		t.Fatal("处理中应允许导航")
	}
	_, cmd := press(m, "q")
	if cmd == nil {
		t.Fatal("处理中应允许退出")
	}
}
func TestFormatProgress(t *testing.T) {
	v := formatProgress(status{Phase: "写入 Markdown", Completed: 3, Total: 4})
	if !strings.Contains(v, "75%") || !strings.Contains(v, "3/4") {
		t.Fatal(v)
	}
	v = formatProgress(status{Phase: "扫描聊天记录", Completed: 256})
	if !strings.Contains(v, "256") || strings.Contains(v, "100%") {
		t.Fatal(v)
	}
	v = formatProgress(status{Phase: "同步完成"})
	if !strings.Contains(v, "100%") {
		t.Fatal(v)
	}
}
func TestTUIShowsLiveProgress(t *testing.T) {
	m := newTUI(config{})
	next, cmd := m.Update(statusResult{state: status{Running: true, Syncing: true, Phase: "写入 Markdown", Completed: 2, Total: 5}})
	m = next.(tuiModel)
	if cmd == nil || !strings.Contains(m.View(), "40%") || !strings.Contains(m.View(), "2/5") {
		t.Fatal("界面未显示进度或未调度刷新")
	}
	next, _ = m.Update(statusResult{state: status{Running: true, Phase: "同步完成"}})
	m = next.(tuiModel)
	if !strings.Contains(m.View(), "100%") {
		t.Fatal("界面未显示完成")
	}
}
func TestPhaseTrackerKeepsAllStages(t *testing.T) {
	var tr phaseTracker
	tr.update("扫描聊天记录", 10, 0)
	tr.update("写入 SQLite", 1, 4)
	tr.update("写入 SQLite", 4, 4)
	tr.update("生成缩略图", 0, 3)
	tr.finish()
	if len(tr.phases) != 3 {
		t.Fatalf("阶段数=%d", len(tr.phases))
	}
	if !tr.phases[0].Done || tr.phases[0].Completed != 10 {
		t.Fatalf("第一阶段未正确完成: %+v", tr.phases[0])
	}
	if !tr.phases[1].Done || tr.phases[1].Completed != 4 || tr.phases[1].Total != 4 {
		t.Fatalf("写入阶段未正确完成: %+v", tr.phases[1])
	}
	if !tr.phases[2].Done {
		t.Fatalf("最后阶段未标记完成: %+v", tr.phases[2])
	}
}
func TestFormatPhaseLines(t *testing.T) {
	s := status{Syncing: true, Phase: "生成缩略图", Phases: []phaseStatus{
		{Name: "写入 SQLite", Completed: 4, Total: 4, Done: true, DurationMs: 1200},
		{Name: "生成缩略图", Completed: 1, Total: 4},
	}}
	lines := formatPhaseLines(s)
	if len(lines) != 2 {
		t.Fatalf("行数=%d", len(lines))
	}
	if !strings.Contains(lines[0], "✓ 写入 SQLite") || !strings.Contains(lines[0], "已完成 4/4") {
		t.Fatalf("完成行不正确: %q", lines[0])
	}
	if !strings.Contains(lines[1], "● 生成缩略图") || !strings.Contains(lines[1], "1/4") {
		t.Fatalf("进行中行不正确: %q", lines[1])
	}
	s.Syncing = false
	s.Phase = "同步完成"
	s.Count = 2
	lines = formatPhaseLines(s)
	if got := lines[len(lines)-1]; !strings.Contains(got, "同步完成") || !strings.Contains(got, "新增 2 条") {
		t.Fatalf("完成摘要不正确: %q", got)
	}
}
