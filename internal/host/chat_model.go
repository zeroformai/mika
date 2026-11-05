package host

import (
	"encoding/json"
	"errors"
)

const (
	modelLite  = "iceman-contributor-free"
	modelPro   = "deepseek-v4.1-flash"
	modelUltra = "gpt-6.1-sol"

	// opencodeSessionHeader carries one stable conversation id. OpenCode Go
	// rejects requests that omit it, including auxiliary requests such as
	// title generation.
	opencodeSessionHeader = "x-opencode-session"
)

func allowedChatModel(model string) bool {
	switch model {
	case modelLite, modelPro, modelUltra:
		return true
	default:
		return false
	}
}

func (s *Server) taskChatModel(id string) string {
	if model, ok := s.taskModels.Load(id); ok {
		return model.(string)
	}
	return s.cfg.OpenAIModel
}

// Keep provider credentials on the host and select them from the final model.
func (cfg Config) forModel(models ...string) Config {
	if len(models) > 0 && models[0] != "" {
		cfg.OpenAIModel = models[0]
	}
	if cfg.OpenAIModel == modelUltra {
		cfg.OpenAIBaseURL = cfg.UltraBaseURL
		cfg.OpenAIAPIKey = cfg.UltraAPIKey
		if cfg.UltraContextTokens != 0 {
			cfg.ContextTokens = cfg.UltraContextTokens
		}
	}
	return cfg
}

// rewriteChatModel replaces only the model field. Nested JSON stays as the
// agent sent it, so a running container can keep its startup model while the
// console selects another one.
func rewriteChatModel(body []byte, model string) ([]byte, error) {
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, err
	}
	if payload == nil {
		return nil, errors.New("model request must be a JSON object")
	}
	encoded, err := json.Marshal(model)
	if err != nil {
		return nil, err
	}
	payload["model"] = encoded
	return json.Marshal(payload)
}
