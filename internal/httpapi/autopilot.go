package httpapi

import (
	"encoding/json"
	"net/http"

	"github.com/BambooTuna/tmuxui/internal/autopilot"
)

func (s *Server) writeAutopilotStatus(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(s.autopilot.Status())
}

func (s *Server) handleAutopilotStatus(w http.ResponseWriter, r *http.Request) {
	s.writeAutopilotStatus(w)
}

func (s *Server) handleAutopilotTexts(w http.ResponseWriter, r *http.Request) {
	var t autopilot.Texts
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&t); err != nil {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}
	if err := s.autopilot.SetTexts(t); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.writeAutopilotStatus(w)
}

func (s *Server) handleAutopilotStart(w http.ResponseWriter, r *http.Request) {
	if err := s.autopilot.Start(); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.writeAutopilotStatus(w)
}

func (s *Server) handleAutopilotStop(w http.ResponseWriter, r *http.Request) {
	if err := s.autopilot.Stop(); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.writeAutopilotStatus(w)
}
