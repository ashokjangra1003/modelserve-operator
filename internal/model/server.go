package model

import (
	"encoding/json"
	"net/http"
	"sync/atomic"
	"time"
)

// Server serves one model over HTTP:
//
//	POST /predict  {"text": "..."} or {"texts": ["...", "..."]}
//	GET  /healthz  readiness probe used by the Deployment
//	GET  /metadata model name, version and request count
type Server struct {
	Model    *Model
	requests atomic.Int64
	started  time.Time
}

func NewServer(m *Model) *Server { return &Server{Model: m, started: time.Now()} }

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /predict", s.predict)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok")) })
	mux.HandleFunc("GET /metadata", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, map[string]any{
			"name": s.Model.Name, "version": s.Model.Version, "labels": s.Model.Labels,
			"vocabulary": len(s.Model.Weights), "requests": s.requests.Load(),
			"uptimeSeconds": int(time.Since(s.started).Seconds()),
		})
	})
	return mux
}

type predictRequest struct {
	Text  string   `json:"text"`
	Texts []string `json:"texts"`
}

const maxBatch = 256

func (s *Server) predict(w http.ResponseWriter, r *http.Request) {
	s.requests.Add(1)
	var req predictRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeJSON(w, 400, map[string]string{"error": "body must be JSON: {\"text\": \"...\"} or {\"texts\": [...]}"})
		return
	}
	switch {
	case req.Text != "" && len(req.Texts) == 0:
		writeJSON(w, 200, s.Model.Predict(req.Text))
	case len(req.Texts) > 0 && len(req.Texts) <= maxBatch && req.Text == "":
		out := make([]Prediction, len(req.Texts))
		for i, t := range req.Texts {
			out[i] = s.Model.Predict(t)
		}
		writeJSON(w, 200, map[string]any{"predictions": out})
	default:
		writeJSON(w, 400, map[string]string{"error": "send either text or texts (1 to 256 items)"})
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
