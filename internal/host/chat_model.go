package host

import "encoding/json"

const (
	modelLite = "iceman-contributor-free"
	modelPro  = "deepseek-v4.1-flash"

	// opencodeSessionHeader carries one stable conversation id. OpenCode Go
	// rejects requests that omit it, including auxiliary requests such as
	// title generation.
	opencodeSessionHeader = "x-opencode-session"
)

func allowedChatModel(model string) bool {
	switch model {
	case modelLite, modelPro:
		return true
	default:
		return false
	}
}

// rewriteChatModel replaces only the model field. Nested JSON stays as the
// agent sent it, so a running container can keep its startup model while the
// console selects another one.
func rewriteChatModel(body []byte, model string) ([]byte, error) {
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(model)
	if err != nil {
		return nil, err
	}
	payload["model"] = encoded
	return json.Marshal(payload)
}
