package daemon

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"
)

func TestParseClaudeMeta(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "session.jsonl")
	content := "" +
		`{"type":"last-prompt","lastPrompt":"排查视频分片上传失败"}` + "\n" +
		`{"type":"last-prompt","lastPrompt":"/model"}` + "\n" +
		`{"type":"assistant","message":{"content":[{"type":"text","text":"## 结论：**Ceph 分片缺失**，需要页面重试\n\n详细说明"}]}}` + "\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	title, reply := parseClaudeMeta(path)
	if title != "排查视频分片上传失败" {
		t.Fatalf("title = %q, want 排查视频分片上传失败", title)
	}
	if reply != "结论：Ceph 分片缺失，需要页面重试" {
		t.Fatalf("reply = %q, want 结论：Ceph 分片缺失，需要页面重试", reply)
	}

	// custom-title overrides last-prompt.
	content += `{"type":"custom-title","customTitle":"视频分片排查"}` + "\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	title, _ = parseClaudeMeta(path)
	if title != "视频分片排查" {
		t.Fatalf("custom title = %q, want 视频分片排查", title)
	}
}

func TestParseAgyTranscript(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "transcript.jsonl")
	content := "" +
		`{"source":"USER_EXPLICIT","type":"USER_INPUT","content":"<USER_REQUEST>\n帮我把字体设置迁移过去\n</USER_REQUEST>"}` + "\n" +
		`{"source":"MODEL","type":"PLANNER_RESPONSE","content":"**全部回退干净了**：字体已恢复。"}` + "\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	title, reply := parseAgyTranscript(path)
	if title != "帮我把字体设置迁移过去" {
		t.Fatalf("title = %q, want 帮我把字体设置迁移过去", title)
	}
	if reply != "全部回退干净了：字体已恢复。" {
		t.Fatalf("reply = %q, want 全部回退干净了：字体已恢复。", reply)
	}
}

func TestParseCodexReply(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "rollout.jsonl")
	content := `{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"### 订阅跑通了\n原价 200 美元"}]}}` + "\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := parseCodexReply(path); got != "订阅跑通了" {
		t.Fatalf("reply = %q, want 订阅跑通了", got)
	}
}

func TestAntigravityOSC7501TitleAndLastReply(t *testing.T) {
	p := testPane(t)
	titleB64 := base64.StdEncoding.EncodeToString([]byte("终端二开"))
	p.output([]byte("\x1b]7501;state=working:app=antigravity:msg=" + titleB64 + "\x1b\\"))
	if p.info.AgentTitle != "终端二开" || p.info.Message != "" {
		t.Fatalf("after working: AgentTitle=%q Message=%q", p.info.AgentTitle, p.info.Message)
	}
	replyB64 := base64.StdEncoding.EncodeToString([]byte("**全部改好了**"))
	p.output([]byte("\x1b]7501;state=done:app=antigravity:msg=" + replyB64 + "\x1b\\"))
	if p.info.LastReply != "全部改好了" {
		t.Fatalf("after done: LastReply=%q, want 全部改好了", p.info.LastReply)
	}
	// Transitioning to idle clears transient Message, but preserves AgentTitle & LastReply.
	p.output([]byte("\x1b]7501;state=idle:app=antigravity\x1b\\"))
	if p.info.Message != "" || p.info.AgentTitle != "终端二开" || p.info.LastReply != "全部改好了" {
		t.Fatalf("after idle: Message=%q AgentTitle=%q LastReply=%q", p.info.Message, p.info.AgentTitle, p.info.LastReply)
	}
}
