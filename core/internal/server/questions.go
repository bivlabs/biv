package server

import (
	"net/http"

	"github.com/bivlabs/biv/core/internal/core"
)

func (s *Server) listQuestions(w http.ResponseWriter, r *http.Request) {
	questions, err := s.Engine.Questions(core.RunID(r.PathValue("id")))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, questions)
}

func (s *Server) answerQuestion(w http.ResponseWriter, r *http.Request) {
	var input core.QuestionAnswer
	if err := decodeBody(w, r, &input); err != nil {
		writeError(w, err)
		return
	}
	event, err := s.Engine.AnswerQuestion(r.Context(), core.RunID(r.PathValue("id")), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, event)
}
