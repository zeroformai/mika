package host

import (
	"encoding/json"
	"io"
	"net/http"

	"mika/internal/websearch"
)

// Search credentials stay on the host; containers authenticate with their task token.
func (s *Server) proxyWebSearch(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.modelTask(w, r); !ok {
		return
	}
	var input websearch.Request
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid search request"})
		return
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid search request"})
		return
	}
	if err := input.Validate(); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	client := s.search
	if client == nil {
		client = &websearch.Client{Config: s.cfg.WebSearch}
	}
	result, err := client.Search(r.Context(), input)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, result)
}
