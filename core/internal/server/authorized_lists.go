package server

import (
	"net/http"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/processes"
)

func (s *Server) listRuns(w http.ResponseWriter, r *http.Request) {
	p := authority(r).principal
	runs := make([]core.Run, 0)
	for _, run := range s.Engine.List() {
		if s.runAllowed(p, run) {
			runs = append(runs, run)
		}
	}
	writeJSON(w, http.StatusOK, runs)
}

func (s *Server) listProcesses(w http.ResponseWriter, r *http.Request) {
	p := authority(r).principal
	records := make([]processes.Record, 0)
	for _, process := range s.Engine.Processes.List() {
		if s.processAllowed(p, process) {
			records = append(records, process)
		}
	}
	writeJSON(w, http.StatusOK, records)
}
