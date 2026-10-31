package protocol

// ModelContext is provider-specific model metadata, never a token estimate.
type ModelContext struct {
	Model         string `json:"model"`
	ContextTokens int    `json:"context_tokens"`
	InputTokens   int    `json:"input_tokens,omitempty"`
	Source        string `json:"source"`
}

func (m ModelContext) InputLimit() int {
	if m.InputTokens > 0 && m.InputTokens < m.ContextTokens {
		return m.InputTokens
	}
	return m.ContextTokens
}
