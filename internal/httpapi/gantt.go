package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/linchange/linchange/internal/gantt"
	"github.com/linchange/linchange/internal/store"
)

const maxGanttBody = 5 << 20

func (s *Server) mountGantt(r chi.Router) {
	r.Route("/gantt", func(r chi.Router) {
		r.Use(s.requireAuth)
		r.Use(s.requirePasswordChanged)
		r.Get("/charts", s.handleListGanttCharts)
		r.Post("/charts", s.handleCreateGanttChart)
		r.Get("/charts/{id}", s.handleGetGanttChart)
		r.Put("/charts/{id}", s.handleUpdateGanttChart)
		r.Delete("/charts/{id}", s.handleDeleteGanttChart)
		r.Post("/charts/{id}/shares", s.handleAddGanttShare)
		r.Delete("/charts/{id}/shares/{shareID}", s.handleRemoveGanttShare)
	})
}

func (s *Server) writeGanttError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, gantt.ErrInvalid):
		s.writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, gantt.ErrDenied):
		s.writeError(w, http.StatusForbidden, "you do not have permission to do that")
	case errors.Is(err, gantt.ErrNotFound), errors.Is(err, store.ErrNotFound):
		s.writeError(w, http.StatusNotFound, "no such chart")
	case errors.Is(err, gantt.ErrConflict):
		s.writeError(w, http.StatusConflict, "a chart with that name already exists")
	default:
		s.log.Error("gantt request failed", "error", err)
		s.writeError(w, http.StatusInternalServerError, "the charts request failed")
	}
}

func decodeGanttBody(w http.ResponseWriter, r *http.Request, v any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxGanttBody)
	defer r.Body.Close()
	return strictJSON(r).Decode(v)
}

func (s *Server) handleListGanttCharts(w http.ResponseWriter, r *http.Request) {
	own, shared, err := s.gantt.ListFor(r.Context(), Principal(r.Context()).Address)
	if err != nil {
		s.writeGanttError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"own": own, "shared": shared})
}

func (s *Server) handleCreateGanttChart(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name string          `json:"name"`
		Data json.RawMessage `json:"data"`
	}
	if err := decodeGanttBody(w, r, &in); err != nil {
		s.writeError(w, http.StatusBadRequest, "malformed request")
		return
	}
	c, err := s.gantt.Create(r.Context(), Principal(r.Context()).Address, in.Name, in.Data)
	if err != nil {
		s.writeGanttError(w, err)
		return
	}
	s.writeJSON(w, http.StatusCreated, c)
}

func (s *Server) handleGetGanttChart(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		s.writeError(w, http.StatusBadRequest, "invalid chart id")
		return
	}
	c, err := s.gantt.GetFor(r.Context(), id, Principal(r.Context()).Address)
	if err != nil {
		s.writeGanttError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, c)
}

func parseGanttIfMatch(raw string) (*int64, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "*" {
		return nil, nil
	}
	raw = strings.TrimPrefix(raw, "W/")
	raw = strings.Trim(raw, `"`)
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n <= 0 {
		return nil, errors.New("the If-Match header is not a chart revision")
	}
	return &n, nil
}

func (s *Server) handleUpdateGanttChart(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		s.writeError(w, http.StatusBadRequest, "invalid chart id")
		return
	}
	expected, err := parseGanttIfMatch(r.Header.Get("If-Match"))
	if err != nil {
		s.writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var in struct {
		Name string          `json:"name"`
		Data json.RawMessage `json:"data"`
	}
	if err := decodeGanttBody(w, r, &in); err != nil {
		s.writeError(w, http.StatusBadRequest, "malformed request")
		return
	}
	c, err := s.gantt.Update(r.Context(), Principal(r.Context()).Address, id, in.Name, in.Data, expected)
	if errors.Is(err, gantt.ErrPrecondition) {
		current, cerr := s.gantt.GetFor(r.Context(), id, Principal(r.Context()).Address)
		if cerr != nil {
			s.writeGanttError(w, cerr)
			return
		}
		s.writeJSON(w, http.StatusPreconditionFailed, map[string]any{
			"error":    "the chart changed while you were editing it",
			"conflict": true,
			"current":  current,
		})
		return
	}
	if err != nil {
		s.writeGanttError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, c)
}

func (s *Server) handleDeleteGanttChart(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		s.writeError(w, http.StatusBadRequest, "invalid chart id")
		return
	}
	if err := s.gantt.Delete(r.Context(), Principal(r.Context()).Address, id); err != nil {
		s.writeGanttError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleAddGanttShare(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		s.writeError(w, http.StatusBadRequest, "invalid chart id")
		return
	}
	var in struct {
		SubjectKind string `json:"subjectKind"`
		Address     string `json:"address"`
		GroupID     int64  `json:"groupId"`
		Level       string `json:"level"`
	}
	if err := decodeGanttBody(w, r, &in); err != nil {
		s.writeError(w, http.StatusBadRequest, "malformed request")
		return
	}
	c, err := s.gantt.AddShare(r.Context(), Principal(r.Context()).Address, id,
		in.SubjectKind, in.Address, in.GroupID, in.Level)
	if err != nil {
		s.writeGanttError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, c)
}

func (s *Server) handleRemoveGanttShare(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		s.writeError(w, http.StatusBadRequest, "invalid chart id")
		return
	}
	shareID, ok := pathID(r, "shareID")
	if !ok {
		s.writeError(w, http.StatusBadRequest, "invalid share id")
		return
	}
	c, err := s.gantt.RemoveShare(r.Context(), Principal(r.Context()).Address, id, shareID)
	if err != nil {
		s.writeGanttError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, c)
}
