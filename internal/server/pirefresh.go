package server

import (
	"context"
	"log"
	"os"
	"strings"

	"github.com/jhjaggars/comebye/internal/pimodels"
)

// PiRefreshEnv names the pi provider whose model list a worker keeps in
// step with its LLM gateway (internal/pimodels). Unset: no refresh at all.
const PiRefreshEnv = "COMEBYE_PI_REFRESH_PROVIDER"

// RunPiRefresh rebuilds ~/.pi/agent/models.json from the gateway once now
// and every 12 hours until ctx ends, when PiRefreshEnv is set; otherwise
// it returns at once. A rewrite drops the cached pi catalog so the app's
// model chip sees the new list.
func (s *Server) RunPiRefresh(ctx context.Context) {
	provider := strings.TrimSpace(os.Getenv(PiRefreshEnv))
	if provider == "" {
		return
	}
	home, err := os.UserHomeDir()
	if err != nil {
		log.Printf("pi models (%s): no home directory: %v", provider, err)
		return
	}
	r := &pimodels.Refresher{
		Home:     home,
		Provider: provider,
		Logf:     log.Printf,
		Changed:  func() { s.forgetModels("pi") },
	}
	r.Run(ctx)
}

// forgetModels drops kind's cached catalog: the next ask lists it afresh.
func (s *Server) forgetModels(kind string) {
	s.models.mu.Lock()
	defer s.models.mu.Unlock()
	delete(s.models.data, kind)
}
