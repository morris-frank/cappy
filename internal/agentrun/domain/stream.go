package domain

import "encoding/json"

// StreamUserMessage is text as one stream-json user message line, the form a
// steered session (Binding.SteerFlags) reads each turn in.
func StreamUserMessage(text string) []byte {
	line, _ := json.Marshal(streamLine{Type: "user", Message: &streamMessage{Role: "user", Content: text}})
	return append(line, '\n')
}

// StreamResult reads one stream-json output line, answering the turn's result
// text and true for the line that ends a turn, and false for every other.
func StreamResult(line []byte) (string, bool) {
	var l streamLine
	if json.Unmarshal(line, &l) != nil || l.Type != "result" {
		return "", false
	}
	return l.Result, true
}

type streamLine struct {
	Type    string         `json:"type"`
	Message *streamMessage `json:"message,omitempty"`
	Result  string         `json:"result,omitempty"`
}

type streamMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// ThreadStarted reads one `codex exec --json` line (Binding.ReportsThread),
// answering the thread's id for the line that starts one.
func ThreadStarted(line []byte) (string, bool) {
	var l threadLine
	if json.Unmarshal(line, &l) != nil || l.Type != "thread.started" || l.ThreadID == "" {
		return "", false
	}
	return l.ThreadID, true
}

// AgentMessage reads one `codex exec --json` line, answering the text of a
// completed agent_message item — what the agent said, and nothing it thought
// or ran.
func AgentMessage(line []byte) (string, bool) {
	var l threadLine
	if json.Unmarshal(line, &l) != nil || l.Type != "item.completed" || l.Item == nil || l.Item.Type != "agent_message" {
		return "", false
	}
	return l.Item.Text, true
}

type threadLine struct {
	Type     string `json:"type"`
	ThreadID string `json:"thread_id,omitempty"`
	Item     *struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"item,omitempty"`
}
