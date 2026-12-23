package httpapi

import (
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/linchange/linchange/internal/polls"
	"github.com/linchange/linchange/internal/store"
)

const maxPollBody = 64 << 10

func (s *Server) mountPolls(r chi.Router) {
	r.Route("/polls", func(r chi.Router) {
		r.Use(s.requireAuth)
		r.Use(s.requirePasswordChanged)
		r.Get("/", s.handleListPolls)
		r.Post("/", s.handleCreatePoll)
		r.Get("/{id}", s.handleGetPoll)
		r.Put("/{id}", s.handleUpdatePoll)
		r.Delete("/{id}", s.handleDeletePoll)
		r.Post("/{id}/runs", s.handleAddPollRun)
		r.Delete("/{id}/runs/{runID}", s.handleDeletePollRun)
		r.Post("/{id}/shares", s.handleAddPollShare)
		r.Delete("/{id}/shares/{shareID}", s.handleRemovePollShare)
		r.Post("/{id}/runs/{runID}/vote", s.handleVotePoll)
	})
}

func decodePollBody(w http.ResponseWriter, r *http.Request, v any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxPollBody)
	defer r.Body.Close()
	return strictJSON(r).Decode(v)
}

func (s *Server) writePollError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, polls.ErrInvalid):
		s.writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, polls.ErrDenied):
		s.writeError(w, http.StatusForbidden, "you do not have permission to do that")
	case errors.Is(err, polls.ErrNotFound), errors.Is(err, store.ErrNotFound):
		s.writeError(w, http.StatusNotFound, "no such poll")
	case errors.Is(err, polls.ErrAlreadyVoted):
		s.writeError(w, http.StatusConflict, "you have already voted in this run")
	case errors.Is(err, polls.ErrLimit):
		s.writeError(w, http.StatusTooManyRequests, err.Error())
	default:
		s.log.Error("polls request failed", "error", err)
		s.writeError(w, http.StatusInternalServerError, "the polls request failed")
	}
}

func (s *Server) handleListPolls(w http.ResponseWriter, r *http.Request) {
	own, shared, err := s.polls.ListFor(r.Context(), Principal(r.Context()).Address)
	if err != nil {
		s.writePollError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"own": own, "shared": shared})
}

func (s *Server) handleCreatePoll(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Title         string           `json:"title"`
		Description   string           `json:"description"`
		Anonymous     bool             `json:"anonymous"`
		AllowMultiple bool             `json:"allowMultiple"`
		MaxChoices    int              `json:"maxChoices"`
		Runs          []polls.RunInput `json:"runs"`
	}
	if err := decodePollBody(w, r, &in); err != nil {
		s.writeError(w, http.StatusBadRequest, "malformed request")
		return
	}
	p, err := s.polls.Create(r.Context(), Principal(r.Context()).Address, polls.CreateInput{
		Title: in.Title, Description: in.Description,
		Anonymous: in.Anonymous, AllowMultiple: in.AllowMultiple,
		MaxChoices: in.MaxChoices, Runs: in.Runs,
	})
	if err != nil {
		s.writePollError(w, err)
		return
	}
	s.writeJSON(w, http.StatusCreated, p)
}

func (s *Server) handleGetPoll(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		s.writeError(w, http.StatusBadRequest, "invalid poll id")
		return
	}
	p, err := s.polls.GetFor(r.Context(), id, Principal(r.Context()).Address)
	if err != nil {
		s.writePollError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, p)
}

func (s *Server) handleUpdatePoll(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		s.writeError(w, http.StatusBadRequest, "invalid poll id")
		return
	}
	var in struct {
		Title         string `json:"title"`
		Description   string `json:"description"`
		Anonymous     *bool  `json:"anonymous"`
		AllowMultiple *bool  `json:"allowMultiple"`
		MaxChoices    *int   `json:"maxChoices"`
	}
	if err := decodePollBody(w, r, &in); err != nil {
		s.writeError(w, http.StatusBadRequest, "malformed request")
		return
	}
	p, err := s.polls.Update(r.Context(), Principal(r.Context()).Address, id, polls.UpdateInput{
		Title: in.Title, Description: in.Description,
		Anonymous: in.Anonymous, AllowMultiple: in.AllowMultiple, MaxChoices: in.MaxChoices,
	})
	if err != nil {
		s.writePollError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, p)
}

func (s *Server) handleDeletePoll(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		s.writeError(w, http.StatusBadRequest, "invalid poll id")
		return
	}
	if err := s.polls.Delete(r.Context(), Principal(r.Context()).Address, id); err != nil {
		s.writePollError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleAddPollRun(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		s.writeError(w, http.StatusBadRequest, "invalid poll id")
		return
	}
	var in polls.RunInput
	if err := decodePollBody(w, r, &in); err != nil {
		s.writeError(w, http.StatusBadRequest, "malformed request")
		return
	}
	p, err := s.polls.AddRun(r.Context(), Principal(r.Context()).Address, id, in)
	if err != nil {
		s.writePollError(w, err)
		return
	}
	s.writeJSON(w, http.StatusCreated, p)
}

func (s *Server) handleDeletePollRun(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		s.writeError(w, http.StatusBadRequest, "invalid poll id")
		return
	}
	runID, ok := pathID(r, "runID")
	if !ok {
		s.writeError(w, http.StatusBadRequest, "invalid run id")
		return
	}
	p, err := s.polls.DeleteRun(r.Context(), Principal(r.Context()).Address, id, runID)
	if err != nil {
		s.writePollError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, p)
}

func (s *Server) handleAddPollShare(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		s.writeError(w, http.StatusBadRequest, "invalid poll id")
		return
	}
	var in struct {
		SubjectKind string `json:"subjectKind"`
		Address     string `json:"address"`
		GroupID     int64  `json:"groupId"`
	}
	if err := decodePollBody(w, r, &in); err != nil {
		s.writeError(w, http.StatusBadRequest, "malformed request")
		return
	}
	p, err := s.polls.AddShare(r.Context(), Principal(r.Context()).Address, id,
		in.SubjectKind, in.Address, in.GroupID)
	if err != nil {
		s.writePollError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, p)
}

func (s *Server) handleRemovePollShare(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		s.writeError(w, http.StatusBadRequest, "invalid poll id")
		return
	}
	shareID, ok := pathID(r, "shareID")
	if !ok {
		s.writeError(w, http.StatusBadRequest, "invalid share id")
		return
	}
	p, err := s.polls.RemoveShare(r.Context(), Principal(r.Context()).Address, id, shareID)
	if err != nil {
		s.writePollError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, p)
}

func (s *Server) handleVotePoll(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		s.writeError(w, http.StatusBadRequest, "invalid poll id")
		return
	}
	runID, ok := pathID(r, "runID")
	if !ok {
		s.writeError(w, http.StatusBadRequest, "invalid run id")
		return
	}
	var in struct {
		OptionIDs []int64 `json:"optionIds"`
	}
	if err := decodePollBody(w, r, &in); err != nil {
		s.writeError(w, http.StatusBadRequest, "malformed request")
		return
	}
	p, err := s.polls.Vote(r.Context(), id, runID, Principal(r.Context()).Address, in.OptionIDs)
	if err != nil {
		s.writePollError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, p)
}
