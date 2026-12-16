package httpapi

import (
	"encoding/json"
	"net/http"

	webpush "github.com/SherClockHolmes/webpush-go"

	"github.com/BambooTuna/tmuxui/internal/autopilot"
	"github.com/BambooTuna/tmuxui/internal/push"
)

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(v); err != nil {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return false
	}
	return true
}

func (s *Server) handleAutopilotStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, s.autopilot.Status())
}

func (s *Server) handleAutopilotTexts(w http.ResponseWriter, r *http.Request) {
	var t autopilot.Texts
	if !decodeBody(w, r, &t) {
		return
	}
	if err := s.autopilot.SetTexts(t); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, s.autopilot.Status())
}

func (s *Server) handleAutopilotSettings(w http.ResponseWriter, r *http.Request) {
	var st autopilot.Settings
	if !decodeBody(w, r, &st) {
		return
	}
	s.autopilot.SaveSettings(st)
	writeJSON(w, s.autopilot.Status())
}

func (s *Server) handlePushInfo(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]any{"publicKey": s.push.PublicKey(), "devices": s.push.Count()})
}

func (s *Server) handlePushSubscribe(w http.ResponseWriter, r *http.Request) {
	var sub webpush.Subscription
	if !decodeBody(w, r, &sub) {
		return
	}
	if err := s.push.Subscribe(sub); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.handlePushInfo(w, r)
}

func (s *Server) handlePushUnsubscribe(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Endpoint string `json:"endpoint"`
	}
	if !decodeBody(w, r, &body) {
		return
	}
	if err := s.push.Unsubscribe(body.Endpoint); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.handlePushInfo(w, r)
}

func (s *Server) handlePushTest(w http.ResponseWriter, r *http.Request) {
	sent, err := s.push.Send(r.Context(), push.Message{Title: "tmuxui", Body: "テスト通知です", URL: "/", Tag: "test"})
	if err != nil && sent == 0 {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	writeJSON(w, map[string]any{"sent": sent})
}
