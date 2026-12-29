package clisidecar

import (
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// ServerConfig configures the sidecar HTTP server.
type ServerConfig struct {
	Secret  string
	AuthMgr *AuthManager
	Catalog *ModelCatalog
	Runner  *Runner
}

// Server serves management, auth, model discovery, and streaming agent execution APIs.
type Server struct {
	secret  string
	authMgr *AuthManager
	catalog *ModelCatalog
	runner  *Runner
	mux     *http.ServeMux
}

// NewServer creates a sidecar HTTP handler.
func NewServer(cfg ServerConfig) *Server {
	s := &Server{
		secret:  strings.TrimSpace(cfg.Secret),
		authMgr: cfg.AuthMgr,
		catalog: cfg.Catalog,
		runner:  cfg.Runner,
		mux:     http.NewServeMux(),
	}
	s.mux.HandleFunc("GET /healthz", s.handleHealthz)
	s.mux.HandleFunc("GET /v1/cli/status", s.withAuth(s.handleStatus))
	s.mux.HandleFunc("GET /v1/cli/models", s.withAuth(s.handleModels))
	s.mux.HandleFunc("POST /v1/cli/auth/start", s.withAuth(s.handleAuthStart))
	s.mux.HandleFunc("POST /v1/cli/auth/submit-code", s.withAuth(s.handleAuthSubmitCode))
	s.mux.HandleFunc("POST /v1/cli/auth/cancel", s.withAuth(s.handleAuthCancel))
	s.mux.HandleFunc("POST /v1/cli/auth/logout", s.withAuth(s.handleAuthLogout))
	s.mux.HandleFunc("POST /v1/agent/run", s.withAuth(s.handleAgentRun))
	s.mux.HandleFunc("POST /v1/chat/completions", s.withAuth(s.handleChatCompletions))
	return s
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mux.ServeHTTP(w, r)
}

func (s *Server) withAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.secret != "" {
			got := strings.TrimSpace(r.Header.Get(SecretHeader))
			if got == "" {
				if bearer, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
					got = strings.TrimSpace(bearer)
				}
			}
			if subtle.ConstantTimeCompare([]byte(got), []byte(s.secret)) != 1 {
				writeJSON(w, http.StatusUnauthorized, SidecarErrorResponse{Error: "unauthorized"})
				return
			}
		}
		next(w, r)
	}
}

func (s *Server) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.authMgr.Status(r.Context()))
}

func (s *Server) handleModels(w http.ResponseWriter, r *http.Request) {
	provider := strings.TrimSpace(r.URL.Query().Get("provider"))
	if provider == "" {
		writeJSON(w, http.StatusBadRequest, SidecarErrorResponse{Error: "provider query parameter is required"})
		return
	}
	resp, err := s.catalog.List(r.Context(), provider)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, SidecarErrorResponse{Error: err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleAuthStart(w http.ResponseWriter, r *http.Request) {
	var req StartLoginRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, SidecarErrorResponse{Error: "invalid JSON payload"})
		return
	}
	snap, err := s.authMgr.StartLogin(req.Provider, req.Mode)
	if err != nil {
		code := http.StatusBadRequest
		if strings.Contains(err.Error(), "disabled") {
			code = http.StatusForbidden
		}
		writeJSON(w, code, SidecarErrorResponse{Error: err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleAuthSubmitCode(w http.ResponseWriter, r *http.Request) {
	var req SubmitCodeRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, SidecarErrorResponse{Error: "invalid JSON payload"})
		return
	}
	snap, err := s.authMgr.SubmitCode(req.Provider, req.FlowID, req.Code)
	if err != nil {
		code := http.StatusBadRequest
		if strings.Contains(err.Error(), "disabled") {
			code = http.StatusForbidden
		}
		writeJSON(w, code, SidecarErrorResponse{Error: err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleAuthCancel(w http.ResponseWriter, r *http.Request) {
	var req ProviderRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, SidecarErrorResponse{Error: "invalid JSON payload"})
		return
	}
	if err := s.authMgr.CancelLogin(req.Provider); err != nil {
		writeJSON(w, http.StatusBadRequest, SidecarErrorResponse{Error: err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	var req ProviderRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, SidecarErrorResponse{Error: "invalid JSON payload"})
		return
	}
	if err := s.authMgr.Logout(r.Context(), req.Provider); err != nil {
		writeJSON(w, http.StatusInternalServerError, SidecarErrorResponse{Error: err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, s.authMgr.Status(r.Context()))
}

func (s *Server) handleAgentRun(w http.ResponseWriter, r *http.Request) {
	var req AgentRunRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, SidecarErrorResponse{Error: "invalid JSON payload"})
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, http.StatusInternalServerError, SidecarErrorResponse{Error: "streaming unsupported"})
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	var writeMu sync.Mutex
	send := func(ev AgentStreamEvent) {
		b, err := json.Marshal(ev)
		if err != nil {
			return
		}
		writeMu.Lock()
		_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
		flusher.Flush()
		writeMu.Unlock()
	}

	if err := s.runner.Run(r.Context(), req, send); err != nil {
		send(AgentStreamEvent{Type: "error", Error: sanitizeCLIOutput(err.Error())})
	}
}

func (s *Server) handleChatCompletions(w http.ResponseWriter, r *http.Request) {
	var req ChatCompletionRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, SidecarErrorResponse{Error: "invalid JSON payload"})
		return
	}
	provider := strings.TrimSpace(req.Provider)
	if provider == "" {
		provider = strings.TrimSpace(r.Header.Get("X-CLI-Provider"))
	}
	if provider == "" {
		provider = inferProviderFromModel(req.Model)
	}
	var sysParts []string
	var history []ChatMessage
	query := ""
	for _, m := range req.Messages {
		role := strings.ToLower(strings.TrimSpace(m.Role))
		if role == "system" {
			sysParts = append(sysParts, m.Content)
		} else {
			history = append(history, m)
		}
	}
	if len(history) > 0 && strings.EqualFold(history[len(history)-1].Role, "user") {
		query = history[len(history)-1].Content
		history = history[:len(history)-1]
	}

	runReq := AgentRunRequest{
		Provider:        provider,
		Model:           req.Model,
		ReasoningEffort: req.ReasoningEffort,
		SystemPrompt:    strings.Join(sysParts, "\n\n"),
		Messages:        history,
		Query:           query,
		TimeoutSeconds:  req.TimeoutSeconds,
	}

	if req.Stream {
		flusher, ok := w.(http.Flusher)
		if !ok {
			writeJSON(w, http.StatusInternalServerError, SidecarErrorResponse{Error: "streaming unsupported"})
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.WriteHeader(http.StatusOK)
		flusher.Flush()

		var writeMu sync.Mutex
		id := "cli-" + newFlowID()
		created := time.Now().Unix()
		writeChunk := func(payload any) {
			b, err := json.Marshal(payload)
			if err != nil {
				return
			}
			writeMu.Lock()
			_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
			flusher.Flush()
			writeMu.Unlock()
		}
		err := s.runner.Run(r.Context(), runReq, func(ev AgentStreamEvent) {
			switch ev.Type {
			case "answer_delta":
				writeChunk(map[string]any{
					"id":      id,
					"object":  "chat.completion.chunk",
					"created": created,
					"model":   req.Model,
					"choices": []map[string]any{{
						"index": 0,
						"delta": map[string]string{"content": ev.Content},
					}},
				})
			case "done":
				writeChunk(map[string]any{
					"id":      id,
					"object":  "chat.completion.chunk",
					"created": created,
					"model":   req.Model,
					"choices": []map[string]any{{
						"index":         0,
						"delta":         map[string]string{},
						"finish_reason": "stop",
					}},
				})
			}
		})
		if err != nil {
			writeChunk(map[string]any{"error": map[string]string{"message": sanitizeCLIOutput(err.Error())}})
		}
		writeMu.Lock()
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
		flusher.Flush()
		writeMu.Unlock()
		return
	}

	var content strings.Builder
	var usage UsageInfo
	err := s.runner.Run(r.Context(), runReq, func(ev AgentStreamEvent) {
		switch ev.Type {
		case "answer_delta":
			content.WriteString(ev.Content)
		case "usage":
			if ev.Usage != nil {
				usage = *ev.Usage
			}
		}
	})
	if err != nil {
		writeJSON(w, http.StatusBadGateway, SidecarErrorResponse{Error: sanitizeCLIOutput(err.Error())})
		return
	}
	writeJSON(w, http.StatusOK, ChatCompletionResponse{
		ID:      "cli-" + newFlowID(),
		Object:  "chat.completion",
		Created: time.Now().Unix(),
		Model:   req.Model,
		Choices: []ChatCompletionChoice{{
			Index:        0,
			Message:      ChatMessage{Role: "assistant", Content: content.String()},
			FinishReason: "stop",
		}},
		Usage: usage,
	})
}

func inferProviderFromModel(model string) string {
	lower := strings.ToLower(strings.TrimSpace(model))
	switch {
	case strings.HasPrefix(lower, "claude"):
		return ProviderClaude
	case strings.HasPrefix(lower, "gemini"):
		return ProviderAgy
	default:
		return ProviderCodex
	}
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
