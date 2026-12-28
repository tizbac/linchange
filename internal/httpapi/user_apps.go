package httpapi

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/linchange/linchange/internal/store"
)

// mountUserApps mounts the Apps screen's administrator-added entries: the list
// every signed-in member sees, and the create and delete routes the
// administrators manage them with.
func (s *Server) mountUserApps(r chi.Router) {
	r.Route("/user-apps", func(r chi.Router) {
		r.Use(s.requireAuth)
		r.Get("/", s.handleListUserApps)
		r.Post("/", s.handleCreateUserApp)
		r.Delete("/{id}", s.handleDeleteUserApp)
	})
}

func (s *Server) handleListUserApps(w http.ResponseWriter, r *http.Request) {
	domain := s.userOrgDomain(r)
	apps, err := s.userApps.ListFor(r.Context(), s.db, domain)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "the apps could not be listed")
		return
	}
	if apps == nil {
		apps = []store.UserApp{}
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"apps": apps})
}

func (s *Server) handleCreateUserApp(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Scope string `json:"scope"`
		Domain string `json:"domain"`
		Name  string `json:"name"`
		URL   string `json:"url"`
		Icon  string `json:"icon"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		s.writeError(w, http.StatusBadRequest, "the app could not be parsed")
		return
	}
	body.Name = strings.TrimSpace(body.Name)
	body.URL = strings.TrimSpace(body.URL)
	if body.Name == "" || body.URL == "" {
		s.writeError(w, http.StatusBadRequest, "an app needs a name and a URL")
		return
	}
	if !strings.HasPrefix(body.URL, "http://") && !strings.HasPrefix(body.URL, "https://") {
		s.writeError(w, http.StatusBadRequest, "the app's URL must be absolute")
		return
	}
	address := Principal(r.Context()).Address
	// A global administrator adds installation-wide apps; an organization
	// administrator adds apps for the organizations they administer.
	global := Principal(r.Context()).DomainAdmin()
	if !global {
		domains, err := s.workgroups.AdministeredDomains(r.Context(), s.db, address)
		if err != nil || len(domains) == 0 {
			s.writeError(w, http.StatusForbidden, "only administrators may add apps")
			return
		}
	}
	scope := body.Scope
	if scope == "" {
		scope = store.UserAppScopeOrg
	}
	domain := strings.ToLower(strings.TrimSpace(body.Domain))
	if global && scope == store.UserAppScopeGlobal {
		domain = ""
	} else if !global {
		// An organization administrator may only add to their own domains.
		domains, _ := s.workgroups.AdministeredDomains(r.Context(), s.db, address)
		allowed := false
		for _, d := range domains {
			if strings.EqualFold(d, domain) {
				allowed = true
				break
			}
		}
		if !allowed {
			s.writeError(w, http.StatusForbidden, "this organization is not yours to manage")
			return
		}
		scope = store.UserAppScopeOrg
	}
	app, err := s.userApps.Create(r.Context(), s.db, store.UserApp{
		Scope:     scope,
		Domain:    domain,
		Name:      body.Name,
		URL:       body.URL,
		Icon:      strings.TrimSpace(body.Icon),
		CreatedBy: address,
	})
	if err != nil {
		s.writeError(w, http.StatusBadRequest, "the app could not be created")
		return
	}
	s.writeJSON(w, http.StatusCreated, app)
}

func (s *Server) handleDeleteUserApp(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		s.writeError(w, http.StatusBadRequest, "unknown app")
		return
	}
	app, err := s.userApps.Get(r.Context(), s.db, id)
	if err != nil {
		s.writeError(w, http.StatusNotFound, "no such app")
		return
	}
	address := Principal(r.Context()).Address
	if !Principal(r.Context()).DomainAdmin() {
		domains, derr := s.workgroups.AdministeredDomains(r.Context(), s.db, address)
		allowed := derr == nil && app.Scope == store.UserAppScopeOrg
		if allowed {
			for _, d := range domains {
				if strings.EqualFold(d, app.Domain) {
					break
				}
				allowed = false
			}
		}
		if !allowed {
			s.writeError(w, http.StatusForbidden, "this app is not yours to remove")
			return
		}
	}
	if err := s.userApps.Delete(r.Context(), s.db, id); err != nil {
		s.writeError(w, http.StatusInternalServerError, "the app could not be removed")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// userOrgDomain is the organization domain of the signed-in address, empty when
// it belongs to no organization.
func (s *Server) userOrgDomain(r *http.Request) string {
	wg, err := s.workgroups.ForMember(r.Context(), s.db, Principal(r.Context()).Address)
	if err != nil {
		return ""
	}
	return wg.Domain
}