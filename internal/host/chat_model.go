package host

import (
	"encoding/json"
	"errors"
	"net/http"
)

const (
	modelLite         = "iceman-contributor-free"
	modelPro          = "gpt-6.1-terra"
	modelUltra        = "gpt-6.2-sol"
	legacyModelPro    = "deepseek-v4.1-flash"
	retiredModelAstra = "gpt-6.2-astra"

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

func (s *Server) taskChatModel(id string, superMika bool) string {
	if s.cfg.UltraOnly {
		return modelUltra
	}
	if model, ok := s.taskModels.Load(id); ok {
		selected := model.(string)
		if (selected != modelLite || !s.cfg.LiteDisabled) && (selected != modelUltra || superMika) {
			return selected
		}
	}
	return s.cfg.accountDefaultChatModel(superMika)
}

func (cfg Config) accountDefaultChatModel(superMika bool) string {
	model := cfg.defaultChatModel()
	if model == modelUltra && !cfg.UltraOnly && !superMika {
		return modelPro
	}
	return model
}

func (cfg Config) defaultChatModel() string {
	if cfg.UltraOnly {
		return modelUltra
	}
	if cfg.LiteDisabled && cfg.OpenAIModel == modelLite {
		return modelPro
	}
	return cfg.OpenAIModel
}

func (s *Server) allowAvailableChatModel(w http.ResponseWriter, model string, superMika bool) bool {
	if model == retiredModelAstra {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "不支持的模型"})
		return false
	}
	var message string
	if model == modelUltra && !s.cfg.UltraOnly && !superMika {
		writeJSON(w, http.StatusForbidden, map[string]string{"code": "supermika_required", "error": "Ultra 只对 SuperMika 用户开放。"})
		return false
	}
	switch {
	case s.cfg.UltraOnly && model != modelUltra:
		message = "当前仅开放 Ultra，请刷新页面后选择该模型。"
	case s.cfg.LiteDisabled && model == modelLite:
		message = "Lite 暂停使用，请选择其他可用模型。"
	default:
		return true
	}
	writeJSON(w, http.StatusServiceUnavailable, map[string]string{
		"code":  "model_unavailable",
		"error": message,
	})
	return false
}

// Keep provider credentials on the host and select them from the final model.
func (cfg Config) forModel(models ...string) Config {
	if len(models) > 0 && models[0] != "" {
		cfg.OpenAIModel = models[0]
	}
	switch cfg.OpenAIModel {
	case modelPro:
		if cfg.ProBaseURL != "" {
			cfg.OpenAIBaseURL = cfg.ProBaseURL
			cfg.OpenAIAPIKey = cfg.ProAPIKey
		}
		if cfg.ProContextTokens != 0 {
			cfg.ContextTokens = cfg.ProContextTokens
		}
	case modelUltra:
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
