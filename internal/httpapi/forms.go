package httpapi

import (
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/linchange/linchange/internal/files"
	"github.com/linchange/linchange/internal/forms"
)

const maxFormBody = 1 << 20

func (s *Server) mountForms(r chi.Router) {
	r.Route("/forms", func(r chi.Router) {
		// Public link routes are deliberately outside requireAuth: an external
		// respondent has no account. The capability token, captcha and per-IP
		// limit are the gate.
		r.Get("/public/{token}", s.handlePublicForm)
		r.Get("/public/{token}/captcha", s.handlePublicFormCaptcha)
		r.Post("/public/{token}/submit", s.handlePublicFormSubmit)

		r.Group(func(r chi.Router) {
			r.Use(s.requireAuth)
			r.Use(s.requirePasswordChanged)
			r.Get("/", s.handleListForms)
			r.Post("/", s.handleCreateForm)
			r.Get("/folders", s.handleFormFolders)
			r.Get("/{id}", s.handleGetForm)
			r.Put("/{id}", s.handleUpdateForm)
			r.Delete("/{id}", s.handleDeleteForm)
			r.Post("/{id}/shares", s.handleAddFormShare)
			r.Delete("/{id}/shares/{shareID}", s.handleRemoveFormShare)
			r.Get("/{id}/submissions", s.handleFormSubmissions)
			r.Post("/{id}/submit", s.handleFormSubmitAuth)
		})
	})
}

func decodeFormBody(w http.ResponseWriter, r *http.Request, v any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBody)
	defer r.Body.Close()
	return strictJSON(r).Decode(v)
}

func (s *Server) writeFormError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, forms.ErrInvalid):
		s.writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, forms.ErrDenied):
		s.writeError(w, http.StatusForbidden, "you do not have permission to do that")
	case errors.Is(err, forms.ErrNotFound):
		s.writeError(w, http.StatusNotFound, "no such form")
	case errors.Is(err, forms.ErrConflict):
		s.writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, forms.ErrLimit):
		s.writeError(w, http.StatusTooManyRequests, err.Error())
	case errors.Is(err, files.ErrInvalid):
		s.writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, files.ErrDenied):
		s.writeError(w, http.StatusForbidden, "the output folder does not grant write access")
	case errors.Is(err, files.ErrNotFound):
		s.writeError(w, http.StatusNotFound, "no such file or folder")
	case errors.Is(err, files.ErrConflict):
		s.writeError(w, http.StatusConflict, "an output file with that name already exists")
	case errors.Is(err, files.ErrQuota):
		s.writeError(w, http.StatusInsufficientStorage, err.Error())
	default:
		s.log.Error("forms request failed", "error", err)
		s.writeError(w, http.StatusInternalServerError, "the forms request failed")
	}
}

func (s *Server) handleListForms(w http.ResponseWriter, r *http.Request) {
	own, shared, err := s.forms.ListFor(r.Context(), Principal(r.Context()).Address)
	if err != nil {
		s.writeFormError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"own": own, "shared": shared})
}

func (s *Server) handleFormFolders(w http.ResponseWriter, r *http.Request) {
	folders, err := s.drive.WritableFolders(r.Context(), Principal(r.Context()).Address)
	if err != nil {
		s.writeFileError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"folders": folders})
}

func (s *Server) handleCreateForm(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Title          string             `json:"title"`
		Description    string             `json:"description"`
		TargetFolderID int64              `json:"targetFolderId"`
		OutputName     string             `json:"outputName"`
		Format         string             `json:"format"`
		PublicEnabled  *bool              `json:"publicEnabled"`
		LimitOneUser   *bool              `json:"limitOnePerUser"`
		IPLimit        *int               `json:"ipLimit"`
		Fields         []forms.FieldInput `json:"fields"`
	}
	if err := decodeFormBody(w, r, &in); err != nil {
		s.writeError(w, http.StatusBadRequest, "malformed request")
		return
	}
	publicEnabled := true
	if in.PublicEnabled != nil {
		publicEnabled = *in.PublicEnabled
	}
	limitOne := true
	if in.LimitOneUser != nil {
		limitOne = *in.LimitOneUser
	}
	ipLimit := 1
	if in.IPLimit != nil {
		ipLimit = *in.IPLimit
	}
	f, err := s.forms.Create(r.Context(), Principal(r.Context()).Address, forms.CreateInput{
		Title: in.Title, Description: in.Description,
		TargetFolderID: in.TargetFolderID, OutputName: in.OutputName, Format: in.Format,
		PublicEnabled: publicEnabled, LimitOneUser: limitOne, IPLimit: ipLimit,
		Fields: in.Fields,
	})
	if err != nil {
		s.writeFormError(w, err)
		return
	}
	s.writeJSON(w, http.StatusCreated, f)
}

func (s *Server) handleGetForm(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		s.writeError(w, http.StatusBadRequest, "invalid form id")
		return
	}
	f, err := s.forms.GetFor(r.Context(), id, Principal(r.Context()).Address)
	if err != nil {
		s.writeFormError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, f)
}

func (s *Server) handleUpdateForm(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		s.writeError(w, http.StatusBadRequest, "invalid form id")
		return
	}
	var in struct {
		Title         string             `json:"title"`
		Description   string             `json:"description"`
		PublicEnabled *bool              `json:"publicEnabled"`
		LimitOneUser  *bool              `json:"limitOnePerUser"`
		IPLimit       *int               `json:"ipLimit"`
		Fields        []forms.FieldInput `json:"fields"`
	}
	if err := decodeFormBody(w, r, &in); err != nil {
		s.writeError(w, http.StatusBadRequest, "malformed request")
		return
	}
	f, err := s.forms.Update(r.Context(), Principal(r.Context()).Address, id, forms.UpdateInput{
		Title: in.Title, Description: in.Description,
		PublicEnabled: in.PublicEnabled, LimitOneUser: in.LimitOneUser, IPLimit: in.IPLimit,
		Fields: in.Fields,
	})
	if err != nil {
		s.writeFormError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, f)
}

func (s *Server) handleDeleteForm(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		s.writeError(w, http.StatusBadRequest, "invalid form id")
		return
	}
	if err := s.forms.Delete(r.Context(), Principal(r.Context()).Address, id); err != nil {
		s.writeFormError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleAddFormShare(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		s.writeError(w, http.StatusBadRequest, "invalid form id")
		return
	}
	var in struct {
		SubjectKind string `json:"subjectKind"`
		Address     string `json:"address"`
		GroupID     int64  `json:"groupId"`
		Level       string `json:"level"`
	}
	if err := decodeFormBody(w, r, &in); err != nil {
		s.writeError(w, http.StatusBadRequest, "malformed request")
		return
	}
	f, err := s.forms.AddShare(r.Context(), Principal(r.Context()).Address, id,
		in.SubjectKind, in.Address, in.GroupID, in.Level)
	if err != nil {
		s.writeFormError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, f)
}

func (s *Server) handleRemoveFormShare(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		s.writeError(w, http.StatusBadRequest, "invalid form id")
		return
	}
	shareID, ok := pathID(r, "shareID")
	if !ok {
		s.writeError(w, http.StatusBadRequest, "invalid share id")
		return
	}
	f, err := s.forms.RemoveShare(r.Context(), Principal(r.Context()).Address, id, shareID)
	if err != nil {
		s.writeFormError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, f)
}

func (s *Server) handleFormSubmissions(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		s.writeError(w, http.StatusBadRequest, "invalid form id")
		return
	}
	subs, err := s.forms.Submissions(r.Context(), Principal(r.Context()).Address, id)
	if err != nil {
		s.writeFormError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"submissions": subs})
}

func (s *Server) handleFormSubmitAuth(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		s.writeError(w, http.StatusBadRequest, "invalid form id")
		return
	}
	var in struct {
		Answers map[string]any `json:"answers"`
	}
	if err := decodeFormBody(w, r, &in); err != nil {
		s.writeError(w, http.StatusBadRequest, "malformed request")
		return
	}
	if in.Answers == nil {
		in.Answers = map[string]any{}
	}
	if err := s.forms.SubmitAuth(r.Context(), id, Principal(r.Context()).Address,
		clientIP(r).String(), in.Answers); err != nil {
		s.writeFormError(w, err)
		return
	}
	s.writeJSON(w, http.StatusCreated, map[string]bool{"ok": true})
}

func (s *Server) handlePublicForm(w http.ResponseWriter, r *http.Request) {
	f, err := s.forms.GetPublic(r.Context(), chi.URLParam(r, "token"))
	if err != nil {
		s.writeFormError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	s.writeJSON(w, http.StatusOK, f)
}

func (s *Server) handlePublicFormCaptcha(w http.ResponseWriter, r *http.Request) {
	if _, err := s.forms.GetPublic(r.Context(), chi.URLParam(r, "token")); err != nil {
		s.writeFormError(w, err)
		return
	}
	challenge, err := s.captcha.Issue()
	if err != nil {
		s.log.ErrorContext(r.Context(), "issuing a captcha failed", "error", err)
		s.writeError(w, http.StatusInternalServerError, "could not prepare the verification code")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	s.writeJSON(w, http.StatusOK, challenge)
}

func (s *Server) handlePublicFormSubmit(w http.ResponseWriter, r *http.Request) {
	token := chi.URLParam(r, "token")
	var in struct {
		Answers       map[string]any `json:"answers"`
		CaptchaToken  string         `json:"captcha_token"`
		CaptchaAnswer string         `json:"captcha_answer"`
	}
	if err := decodeFormBody(w, r, &in); err != nil {
		s.writeError(w, http.StatusBadRequest, "malformed request")
		return
	}
	if _, err := s.forms.GetPublic(r.Context(), token); err != nil {
		s.writeFormError(w, err)
		return
	}
	if !s.captcha.Verify(in.CaptchaToken, in.CaptchaAnswer) {
		s.writeError(w, http.StatusBadRequest, "the verification code was not correct")
		return
	}
	if in.Answers == nil {
		in.Answers = map[string]any{}
	}
	if err := s.forms.SubmitPublic(r.Context(), token, clientIP(r).String(), in.Answers); err != nil {
		s.writeFormError(w, err)
		return
	}
	s.writeJSON(w, http.StatusCreated, map[string]bool{"ok": true})
}
