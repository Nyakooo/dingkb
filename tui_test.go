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
