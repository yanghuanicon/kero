package proto

import (
	"path/filepath"
	"testing"
)

// A console's default title, its program's path, names nothing: the pane
// goes by its program.
func TestConsoleTitle(t *testing.T) {
	for title, want := range map[string]bool{
		`管理员: C:\Program Files\WindowsApps\Microsoft.PowerShell_7.6.7.0_x64__8wekyb3d8bbwe\pwsh.exe`: true,
		`Administrator: C:\Windows\system32\cmd.exe - ping  -n 6 127.0.0.1`:                          true,
		`C:\Program Files\PowerShell\7\pwsh.exe`:                                                     true,
		`C:\src\kero`:                                                                                true,
		`Fix the build`:                                                                              false,
		`Deploying: C:\deploy.ps1 running`:                                                           false,
	} {
		if got := looksLikePath(title); got != want {
			t.Errorf("looksLikePath(%q) = %v", title, got)
		}
	}
	p := Pane{Process: "node", Title: `管理员: C:\Program Files\PowerShell\7\pwsh.exe`}
	if got := p.PaneName(); got != "node" {
		t.Errorf("pane named %q", got)
	}
}

func TestWithin(t *testing.T) {
	sep := string(filepath.Separator)
	home := sep + "home" + sep + "me"
	for path, want := range map[string]bool{home: true, home + sep + "src": true, home + "2": false, sep + "home": false} {
		if got := Within(path, home); got != want {
			t.Errorf("Within(%q, %q) = %v", path, home, got)
		}
	}
}

// A Windows host's directory names its pane by its last element on any
// system the app runs on.
func TestDirName(t *testing.T) {
	for dir, want := range map[string]string{
		`C:\Users\egoist\dev\mygo`: "mygo",
		`C:\src\kero\`:             "kero",
		`C:\`:                      `C:\`,
		"/home/me/src":             "src",
		"/":                        "/",
	} {
		if got := DirName(dir); got != want {
			t.Errorf("DirName(%q) = %q", dir, got)
		}
	}
	p := Pane{Dir: `C:\Users\egoist\dev\mygo`}
	if got := p.PaneName(); got != "mygo" {
		t.Errorf("pane named %q", got)
	}
}

func TestAgentDisplayNameFallback(t *testing.T) {
	p := Pane{ID: "a", Process: "agy", Agent: "agy"}
	if got := p.PaneName(); got != "Antigravity" {
		t.Fatalf("PaneName() = %q, want Antigravity", got)
	}
	s := Session{Pane: p, Panes: []Pane{p}, Lead: "a", Focus: "a"}
	if got := s.DisplayName(NameFocused); got != "Antigravity" {
		t.Fatalf("DisplayName() = %q, want Antigravity", got)
	}
	p.AgentTitle = "终端二开"
	s.Pane, s.Panes[0] = p, p
	if got := s.DisplayName(NameFocused); got != "终端二开" {
		t.Fatalf("DisplayName() = %q, want 终端二开", got)
	}
	claude := Pane{ID: "c", Process: "claude", Agent: "claude", Title: "Claude Code", AgentTitle: "视频分片排查"}
	sc := Session{Pane: claude, Panes: []Pane{claude}, Lead: "c", Focus: "c"}
	if got := sc.DisplayName(NameFocused); got != "视频分片排查" {
		t.Fatalf("DisplayName() = %q, want 视频分片排查 over generic Claude Code", got)
	}
	codex := Pane{ID: "x", Process: "codex", Agent: "codex", Title: "分析截图问题 | codex"}
	sx := Session{Pane: codex, Panes: []Pane{codex}, Lead: "x", Focus: "x"}
	if got := sx.DisplayName(NameFocused); got != "分析截图问题" {
		t.Fatalf("DisplayName() = %q, want 分析截图问题", got)
	}
}
