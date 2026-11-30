package daemon

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"kero/internal/proto"
)

const (
	agentMetaInterval = 2 * time.Second
	agyListTTL        = 10 * time.Second
	metaTailBytes     = 512 << 10
)

type agentMetaEntry struct {
	mod   time.Time
	title string
	reply string
}

type agentMetaStore struct {
	mu          sync.Mutex
	lastRun     time.Time
	cache       map[string]agentMetaEntry
	agyTitlesAt time.Time
	agyTitles   map[string]string
}

// refresh updates AgentTitle and LastReply for active coding-agent panes
// from their local conversation logs when files change. Runs outside d.mu.
func (m *agentMetaStore) refresh(panes []*pane, now time.Time) (changed bool) {
	m.mu.Lock()
	if !m.lastRun.IsZero() && now.Sub(m.lastRun) < agentMetaInterval {
		m.mu.Unlock()
		return false
	}
	m.lastRun = now
	m.mu.Unlock()

	for _, p := range panes {
		p.mu.Lock()
		as := p.info.AgentSession
		curTitle, curReply := p.info.AgentTitle, p.info.LastReply
		p.mu.Unlock()
		if as == nil || as.ID == "" {
			continue
		}
		var title, reply string
		switch as.Agent {
		case "claude":
			title, reply = m.readClaudeMeta(as.ID)
		case "agy":
			title, reply = m.readAgyMeta(as.ID, curTitle == "", now)
		case "codex":
			_, reply = m.readCodexMeta(as.ID)
		default:
			continue
		}
		if title == "" && reply == "" {
			continue
		}
		p.mu.Lock()
		if p.info.AgentSession != nil && *p.info.AgentSession == *as {
			updated := false
			if title != "" && title != p.info.AgentTitle {
				// For agy, keep a live OSC 7501 title unless we didn't have one
				// or agy conversations list provided a newer official title.
				if as.Agent != "agy" || curTitle == "" || title != curTitle {
					p.info.AgentTitle = title
					updated = true
				}
			}
			if reply != "" && reply != p.info.LastReply {
				// For agy, only backfill LastReply from transcript when OSC done
				// has not populated it yet, or transcript advanced.
				if as.Agent != "agy" || curReply == "" || reply != curReply {
					p.info.LastReply = reply
					updated = true
				}
			}
			if updated {
				changed = true
			}
		}
		p.mu.Unlock()
	}
	return changed
}

func (m *agentMetaStore) getCached(key string, mod time.Time) (agentMetaEntry, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.cache[key]
	return e, ok && e.mod.Equal(mod)
}

func (m *agentMetaStore) putCached(key string, e agentMetaEntry) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cache == nil {
		m.cache = map[string]agentMetaEntry{}
	}
	m.cache[key] = e
}

func (m *agentMetaStore) readClaudeMeta(id string) (title, reply string) {
	path, mod, err := claudeTranscript(id)
	if err != nil {
		return "", ""
	}
	key := "claude:" + id
	if e, ok := m.getCached(key, mod); ok {
		return e.title, e.reply
	}
	title, reply = parseClaudeMeta(path)
	m.putCached(key, agentMetaEntry{mod: mod, title: title, reply: reply})
	return title, reply
}

// parseClaudeMeta reads a Claude Code transcript tail for title (matching
// `claude -r`: custom-title > ai-title > last-prompt) and the latest
// assistant text reply.
func parseClaudeMeta(path string) (title, reply string) {
	f, err := os.Open(path)
	if err != nil {
		return "", ""
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil && st.Size() > metaTailBytes {
		f.Seek(st.Size()-metaTailBytes, io.SeekStart)
	}
	var custom, ai, lastPrompt, nonSlashPrompt string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
	for sc.Scan() {
		line := sc.Bytes()
		switch {
		case bytes.Contains(line, []byte(`-title"`)) || bytes.Contains(line, []byte(`"last-prompt"`)):
			var e struct {
				Type        string `json:"type"`
				CustomTitle string `json:"customTitle"`
				AITitle     string `json:"aiTitle"`
				LastPrompt  string `json:"lastPrompt"`
			}
			if json.Unmarshal(line, &e) != nil {
				continue
			}
			switch e.Type {
			case "custom-title":
				if t := strings.TrimSpace(e.CustomTitle); t != "" {
					custom = t
				}
			case "ai-title":
				if t := strings.TrimSpace(e.AITitle); t != "" {
					ai = t
				}
			case "last-prompt":
				if t := strings.TrimSpace(e.LastPrompt); t != "" {
					lastPrompt = t
					if !strings.HasPrefix(t, "/") {
						nonSlashPrompt = t
					}
				}
			}
		case bytes.Contains(line, []byte(`"type":"assistant"`)) || bytes.Contains(line, []byte(`"type": "assistant"`)):
			var e struct {
				Type    string `json:"type"`
				Message struct {
					Content json.RawMessage `json:"content"`
				} `json:"message"`
			}
			if json.Unmarshal(line, &e) != nil || e.Type != "assistant" {
				continue
			}
			if text := extractAssistantText(e.Message.Content); text != "" {
				reply = text
			}
		}
	}
	switch {
	case custom != "":
		title = titleLine(custom)
	case ai != "":
		title = titleLine(ai)
	case nonSlashPrompt != "":
		title = cleanMarkdownLine(nonSlashPrompt)
	case lastPrompt != "":
		title = cleanMarkdownLine(lastPrompt)
	}
	return title, cleanMarkdownLine(reply)
}

func extractAssistantText(raw json.RawMessage) string {
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) == nil {
		for i := len(blocks) - 1; i >= 0; i-- {
			if blocks[i].Type == "text" {
				if t := strings.TrimSpace(blocks[i].Text); t != "" {
					return t
				}
			}
		}
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s)
	}
	return ""
}

func (m *agentMetaStore) readAgyMeta(id string, needTitle bool, now time.Time) (title, reply string) {
	if !agentSessionRe.MatchString(id) {
		return "", ""
	}
	if needTitle {
		title = m.lookupAgyTitle(id, now)
	}
	path := filepath.Join(proto.Home(), ".gemini", "antigravity-cli", "brain", id, ".system_generated", "logs", "transcript.jsonl")
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() {
		return title, ""
	}
	key := "agy:" + id
	if e, ok := m.getCached(key, st.ModTime()); ok {
		if title == "" {
			title = e.title
		}
		return title, e.reply
	}
	fallbackTitle, parsedReply := parseAgyTranscript(path)
	m.putCached(key, agentMetaEntry{mod: st.ModTime(), title: fallbackTitle, reply: parsedReply})
	if title == "" {
		title = fallbackTitle
	}
	return title, parsedReply
}

var agyListLineRe = regexp.MustCompile(`^([0-9a-f-]{36})\s+\S+\s+[A-Z]+\s+\d{4}-\d{2}-\d{2}\s+\d{2}:\d{2}\s+\S+\s+(.+)$`)

func (m *agentMetaStore) lookupAgyTitle(id string, now time.Time) string {
	m.mu.Lock()
	fresh := !m.agyTitlesAt.IsZero() && now.Sub(m.agyTitlesAt) < agyListTTL
	titles := m.agyTitles
	m.mu.Unlock()
	if fresh {
		return titles[id]
	}
	out, err := exec.Command("agy", "conversations", "list", "--limit", "0").Output()
	parsed := map[string]string{}
	if err == nil {
		for _, line := range strings.Split(string(out), "\n") {
			match := agyListLineRe.FindStringSubmatch(strings.TrimSpace(line))
			if len(match) != 3 {
				continue
			}
			t := strings.TrimSpace(match[2])
			if t != "" && t != "(untitled)" {
				parsed[match[1]] = titleLine(t)
			}
		}
	}
	m.mu.Lock()
	m.agyTitles = parsed
	m.agyTitlesAt = now
	m.mu.Unlock()
	return parsed[id]
}

// parseAgyTranscript reads the first USER_REQUEST as fallback title and the
// latest PLANNER_RESPONSE text from the tail as LastReply.
func parseAgyTranscript(path string) (fallbackTitle, reply string) {
	f, err := os.Open(path)
	if err != nil {
		return "", ""
	}
	defer f.Close()
	// First user prompt is near the very beginning of the file.
	head := make([]byte, 32<<10)
	if n, _ := f.Read(head); n > 0 {
		for _, line := range bytes.Split(head[:n], []byte("\n")) {
			if !bytes.Contains(line, []byte(`"USER_INPUT"`)) {
				continue
			}
			var e struct {
				Source  string `json:"source"`
				Type    string `json:"type"`
				Content string `json:"content"`
			}
			if json.Unmarshal(line, &e) == nil && e.Type == "USER_INPUT" && strings.HasPrefix(e.Source, "USER") {
				if req := extractUserRequest(e.Content); req != "" {
					fallbackTitle = cleanMarkdownLine(req)
					break
				}
			}
		}
	}
	// Latest reply is near the tail.
	if st, err := f.Stat(); err == nil && st.Size() > metaTailBytes {
		f.Seek(st.Size()-metaTailBytes, io.SeekStart)
	} else {
		f.Seek(0, io.SeekStart)
	}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
	for sc.Scan() {
		line := sc.Bytes()
		if !bytes.Contains(line, []byte(`"PLANNER_RESPONSE"`)) {
			continue
		}
		var e struct {
			Source  string `json:"source"`
			Type    string `json:"type"`
			Content string `json:"content"`
		}
		if json.Unmarshal(line, &e) == nil && e.Source == "MODEL" && e.Type == "PLANNER_RESPONSE" {
			if c := strings.TrimSpace(e.Content); c != "" {
				reply = c
			}
		}
	}
	return fallbackTitle, cleanMarkdownLine(reply)
}

func extractUserRequest(s string) string {
	const openTag, closeTag = "<USER_REQUEST>", "</USER_REQUEST>"
	if i := strings.Index(s, openTag); i >= 0 {
		rest := s[i+len(openTag):]
		if j := strings.Index(rest, closeTag); j >= 0 {
			return strings.TrimSpace(rest[:j])
		}
		return strings.TrimSpace(rest)
	}
	return strings.TrimSpace(s)
}

func (m *agentMetaStore) readCodexMeta(id string) (title, reply string) {
	if !agentSessionRe.MatchString(id) {
		return "", ""
	}
	matches, _ := filepath.Glob(filepath.Join(proto.Home(), ".codex", "sessions", "*", "*", "*", "*-"+id+".jsonl"))
	if len(matches) == 0 {
		return "", ""
	}
	path := matches[0]
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() {
		return "", ""
	}
	key := "codex:" + id
	if e, ok := m.getCached(key, st.ModTime()); ok {
		return e.title, e.reply
	}
	reply = parseCodexReply(path)
	m.putCached(key, agentMetaEntry{mod: st.ModTime(), reply: reply})
	return "", reply
}

func parseCodexReply(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil && st.Size() > metaTailBytes {
		f.Seek(st.Size()-metaTailBytes, io.SeekStart)
	}
	reply := ""
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
	for sc.Scan() {
		line := sc.Bytes()
		if !bytes.Contains(line, []byte(`"assistant"`)) && !bytes.Contains(line, []byte(`"agent_message"`)) {
			continue
		}
		var e struct {
			Type    string `json:"type"`
			Payload struct {
				Type    string `json:"type"`
				Role    string `json:"role"`
				Message string `json:"message"`
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			} `json:"payload"`
		}
		if json.Unmarshal(line, &e) != nil {
			continue
		}
		if e.Type == "event_msg" && e.Payload.Type == "agent_message" && strings.TrimSpace(e.Payload.Message) != "" {
			reply = e.Payload.Message
		} else if e.Type == "response_item" && e.Payload.Type == "message" && e.Payload.Role == "assistant" {
			for i := len(e.Payload.Content) - 1; i >= 0; i-- {
				c := e.Payload.Content[i]
				if (c.Type == "output_text" || c.Type == "text") && strings.TrimSpace(c.Text) != "" {
					reply = c.Text
					break
				}
			}
		}
	}
	return cleanMarkdownLine(reply)
}

var mdLinkRe = regexp.MustCompile(`\[([^\]]+)\]\([^)]+\)`)

// cleanMarkdownLine turns a Markdown reply/prompt into a clean single-line
// summary suitable for the sidebar.
func cleanMarkdownLine(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	// Take the first non-empty meaningful line when multi-line.
	for _, raw := range strings.Split(s, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "```") || line == "---" {
			continue
		}
		line = mdLinkRe.ReplaceAllString(line, "$1")
		line = strings.TrimLeft(line, "#>-*• ")
		line = strings.ReplaceAll(line, "**", "")
		line = strings.ReplaceAll(line, "__", "")
		line = strings.ReplaceAll(line, "`", "")
		line = strings.Join(strings.Fields(line), " ")
		if line != "" {
			return truncateRunes(line, 120)
		}
	}
	return ""
}

func truncateRunes(s string, maxRunes int) string {
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	n := 0
	for i := range s {
		if n == maxRunes {
			return s[:i]
		}
		n++
	}
	return s
}
