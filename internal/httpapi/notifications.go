package httpapi

import (
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/linchange/linchange/internal/store"
)

func (s *Server) mountNotifications(r chi.Router) {
	r.Route("/notifications", func(r chi.Router) {
		r.Use(s.requireAuth)
		r.Use(s.requirePasswordChanged)
		r.Get("/", s.handleListNotifications)
		r.Post("/read-all", s.handleReadAllNotifications)
		r.Post("/{id}/read", s.handleReadNotification)
		r.Delete("/{id}", s.handleDeleteNotification)
	})
}

func (s *Server) handleListNotifications(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconvQueryInt(r.URL.Query().Get("limit"))
	items, unread, err := s.notifications.List(r.Context(), Principal(r.Context()).Address, limit)
	if err != nil {
		s.log.Error("listing notifications failed", "error", err)
		s.writeError(w, http.StatusInternalServerError, "could not load notifications")
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{
		"notifications": items,
		"unread":        unread,
	})
}

func (s *Server) handleReadNotification(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		s.writeError(w, http.StatusBadRequest, "invalid notification id")
		return
	}
	err := s.notifications.MarkRead(r.Context(), Principal(r.Context()).Address, id)
	if errors.Is(err, store.ErrNotFound) {
		s.writeError(w, http.StatusNotFound, "no such notification")
		return
	}
	if err != nil {
		s.log.Error("marking notification read failed", "error", err)
		s.writeError(w, http.StatusInternalServerError, "could not update the notification")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleReadAllNotifications(w http.ResponseWriter, r *http.Request) {
	if err := s.notifications.MarkAllRead(r.Context(), Principal(r.Context()).Address); err != nil {
		s.log.Error("marking notifications read failed", "error", err)
		s.writeError(w, http.StatusInternalServerError, "could not update notifications")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleDeleteNotification(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		s.writeError(w, http.StatusBadRequest, "invalid notification id")
		return
	}
	err := s.notifications.Delete(r.Context(), Principal(r.Context()).Address, id)
	if errors.Is(err, store.ErrNotFound) {
		s.writeError(w, http.StatusNotFound, "no such notification")
		return
	}
	if err != nil {
		s.log.Error("deleting notification failed", "error", err)
		s.writeError(w, http.StatusInternalServerError, "could not delete the notification")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func strconvQueryInt(raw string) (int, int) {
	n := 0
	for _, ch := range raw {
		if ch < '0' || ch > '9' {
			return 0, 0
		}
		n = n*10 + int(ch-'0')
		if n > 100000 {
			return 0, 0
		}
	}
	return n, n
}
