package httpapi

import (
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/linchange/linchange/internal/files"
	"github.com/linchange/linchange/internal/store"
)

// mountFiles adds the signed-in user's document drive.
func (s *Server) mountFiles(r chi.Router) {
	r.Route("/files", func(r chi.Router) {
		r.Use(s.requireAuth)
		r.Use(s.requirePasswordChanged)
		r.Get("/", s.handleDriveHome)
		r.Get("/folders/{id}", s.handleBrowseFolder)
		r.Post("/folders", s.handleCreateDriveFolder)
		r.Patch("/folders/{id}", s.handleUpdateDriveFolder)
		r.Delete("/folders/{id}", s.handleDeleteDriveFolder)
		r.Post("/folders/{id}/files", s.handleUploadDriveFile)
		r.Get("/search", s.handleSearchDrive)
		r.Get("/folders/{id}/zip", s.handleZipFolder)
		r.Get("/folders/{id}/shares", s.handleListDriveShares)
		r.Post("/folders/{id}/shares", s.handleShareDriveFolder)
		r.Post("/folders/{id}/link", s.handleCreateDriveLink)
		r.Delete("/folders/{id}/shares/{shareID}", s.handleDeleteDriveShare)
		r.Put("/folders/{id}/favorite", s.handleFavoriteFolder)
		r.Delete("/folders/{id}/favorite", s.handleUnfavoriteFolder)
		r.Put("/files/{id}/favorite", s.handleFavoriteFile)
		r.Delete("/files/{id}/favorite", s.handleUnfavoriteFile)
		r.Get("/files/{id}/download", s.handleDownloadDriveFile)
		r.Post("/files/{id}/craft-link", s.handleCraftDriveLink)
		r.Get("/craft/{app}/available", s.handleCraftAvailable)
		r.Put("/files/{id}/content", s.handleReplaceDriveFile)
		r.Patch("/files/{id}", s.handleUpdateDriveFile)
		r.Delete("/files/{id}", s.handleDeleteDriveFile)
	})
}

// mountPublicFiles adds the link-addressable API: anonymous browsing and
// downloads through a public link token.
func (s *Server) mountPublicFiles(r chi.Router) {
	r.Get("/public/files/{token}", s.handlePublicDrive)
	r.Get("/public/files/{token}/folders/{folderID}", s.handlePublicDriveFolder)
	r.Get("/public/files/{token}/files/{fileID}", s.handlePublicDriveDownload)
	r.Get("/public/files/{token}/folders/{folderID}/zip", s.handlePublicZipFolder)
	// Craft apps without a host bridge (SolidCraft) fetch an ?open URL
	// themselves, so this route is unauthenticated and capability-token based.
	r.Get("/craft/open/{token}", s.handleCraftOpen)
}

// mountSharePages serves the plain HTML landing page a public link points a
// browser at, without the SPA.
func (s *Server) mountSharePages(r chi.Router) {
	r.Get("/share/{token}", s.handleSharePage)
	r.Get("/share/{token}/{folderID}", s.handleSharePage)
}

type driveFileView struct {
	ID          int64  `json:"id"`
	FolderID    int64  `json:"folder_id"`
	Name        string `json:"name"`
	MIME        string `json:"mime"`
	Size        int64  `json:"size"`
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
	DownloadURL string `json:"download_url"`
	// CraftApp names the StoryTold app that edits this file, and CraftURL its
	// configured base address. Both are empty when the file is not a craft
	// document or the app is not configured.
	CraftApp string `json:"craft_app,omitempty"`
	CraftURL string `json:"craft_url,omitempty"`
	// CraftAvailable is false when the optional linchange-craft package is not
	// installed under the web root; the UI warns instead of opening a 404.
	CraftAvailable bool `json:"craft_available"`
	// Favorite marks a file the caller has starred.
	Favorite bool `json:"favorite"`
}

type driveFolderView struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	ParentID  *int64 `json:"parent_id,omitempty"`
	Owner     string `json:"owner"`
	Level     string `json:"level,omitempty"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
	// Favorite marks a folder the caller has starred. It is set on the folder
	// lists a browse returns, not by the repository.
	Favorite bool `json:"favorite"`
}

type driveShareView struct {
	ID          int64  `json:"id"`
	SubjectKind string `json:"subject_kind"`
	Subject     string `json:"subject,omitempty"`
	GroupID     *int64 `json:"group_id,omitempty"`
	Level       string `json:"level"`
	URL         string `json:"url,omitempty"`
}

type driveView struct {
	Folder     driveFolderView   `json:"folder"`
	Breadcrumb []driveFolderView `json:"breadcrumb"`
	Folders    []driveFolderView `json:"folders"`
	Files      []driveFileView   `json:"files"`
	Shares     []driveShareView  `json:"shares,omitempty"`
	// Shared lists folders other accounts opened to the caller; Favourites are
	// the caller's starred folders and files. Both feed the sidebar and travel
	// with every browse, so one load keeps the panel in step.
	Shared          []driveFolderView `json:"shared"`
	FavoriteFolders []driveFolderView `json:"favorite_folders"`
	FavoriteFiles   []driveFileView   `json:"favorite_files"`
	Level           string            `json:"level"`
	Owner           string            `json:"owner"`
	Quota           driveQuotaView    `json:"quota"`
}

type driveQuotaView struct {
	UsedBytes  int64 `json:"used_bytes"`
	LimitBytes int64 `json:"limit_bytes"`
}

func viewDriveFolder(f store.DriveFolder, level string) driveFolderView {
	return driveFolderView{
		ID: f.ID, Name: f.Name, ParentID: f.ParentID, Owner: f.Owner, Level: level,
		CreatedAt: f.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt: f.UpdatedAt.UTC().Format(time.RFC3339),
	}
}

func (s *Server) viewDriveFile(r *http.Request, f store.DriveFile) driveFileView {
	app, url := s.drive.CraftAppFor(f.Name)
	return driveFileView{
		ID: f.ID, FolderID: f.FolderID, Name: f.Name, MIME: f.MIME, Size: f.Size,
		CreatedAt:   f.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt:   f.UpdatedAt.UTC().Format(time.RFC3339),
		DownloadURL: "/api/v1/files/files/" + strconv.FormatInt(f.ID, 10) + "/download",
		CraftApp:    app, CraftURL: url,
		CraftAvailable: s.craftAvailable(app),
	}
}

func viewDriveShare(sh store.DriveShare, tokenURL string) driveShareView {
	v := driveShareView{
		ID: sh.ID, SubjectKind: sh.SubjectKind, Level: sh.Level,
		GroupID: sh.SubjectGroupID, URL: tokenURL,
	}
	if sh.SubjectAddress != nil {
		v.Subject = *sh.SubjectAddress
	}
	return v
}

func (s *Server) craftAvailable(app string) bool {
	if app == "" || s.staticDir == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(s.staticDir, "craft", app, "index.html"))
	return err == nil
}

// driveQuota reads the shared mailbox quota for the view's owner.
func (s *Server) driveQuota(r *http.Request, owner string) driveQuotaView {
	used, limit, err := s.drive.Quota(r.Context(), owner)
	if err != nil {
		return driveQuotaView{}
	}
	return driveQuotaView{UsedBytes: used, LimitBytes: limit}
}

// driveSidebar is the data behind the Files panel: folders shared with the
// caller and the caller's favourites, plus the id sets used to star rows.
type driveSidebar struct {
	Shared          []driveFolderView
	FavoriteFolders []driveFolderView
	FavoriteFiles   []driveFileView
	folders         map[int64]bool
	files           map[int64]bool
}

func (s *Server) loadSidebar(r *http.Request) driveSidebar {
	owner := Principal(r.Context()).Address
	sb := driveSidebar{
		Shared:          []driveFolderView{},
		FavoriteFolders: []driveFolderView{},
		FavoriteFiles:   []driveFileView{},
		folders:         map[int64]bool{},
		files:           map[int64]bool{},
	}
	if shared, err := s.drive.SharedFolders(r.Context(), owner); err == nil {
		for _, sf := range shared {
			sb.Shared = append(sb.Shared, viewDriveFolder(sf.Folder, sf.Level))
		}
	}
	if favorites, err := s.drive.Favorites(r.Context(), owner); err == nil {
		for _, f := range favorites.Folders {
			sb.FavoriteFolders = append(sb.FavoriteFolders, viewDriveFolder(f, ""))
			sb.folders[f.ID] = true
		}
		for _, f := range favorites.Files {
			sb.FavoriteFiles = append(sb.FavoriteFiles, s.viewDriveFile(r, f))
			sb.files[f.ID] = true
		}
	}
	return sb
}

// applySidebar puts the panel data on the view and stars the rows that are
// favourites. It keeps the JSON small and the UI free of a second request.
func (s *Server) applySidebar(out *driveView, sb driveSidebar) {
	out.Shared = sb.Shared
	out.FavoriteFolders = sb.FavoriteFolders
	out.FavoriteFiles = sb.FavoriteFiles
	for i := range out.Folders {
		out.Folders[i].Favorite = sb.folders[out.Folders[i].ID]
	}
	for i := range out.Files {
		out.Files[i].Favorite = sb.files[out.Files[i].ID]
	}
	for i := range out.Shared {
		out.Shared[i].Favorite = sb.folders[out.Shared[i].ID]
	}
	for i := range out.FavoriteFolders {
		out.FavoriteFolders[i].Favorite = true
	}
	for i := range out.FavoriteFiles {
		out.FavoriteFiles[i].Favorite = true
	}
}

func (s *Server) driveView(r *http.Request, result files.BrowseResult) driveView {
	out := driveView{
		Folder:     viewDriveFolder(result.Folder, result.Level),
		Breadcrumb: make([]driveFolderView, 0, len(result.Breadcrumb)),
		Folders:    make([]driveFolderView, 0, len(result.Folders)),
		Files:      make([]driveFileView, 0, len(result.Files)),
		Level:      result.Level,
		Owner:      result.Owner,
	}
	for _, f := range result.Breadcrumb {
		out.Breadcrumb = append(out.Breadcrumb, viewDriveFolder(f, ""))
	}
	for _, f := range result.Folders {
		out.Folders = append(out.Folders, viewDriveFolder(f, ""))
	}
	for _, f := range result.Files {
		out.Files = append(out.Files, s.viewDriveFile(r, f))
	}
	for _, sh := range result.Shares {
		tokenURL := ""
		if sh.Token != "" {
			tokenURL = "/share/" + sh.Token
		}
		out.Shares = append(out.Shares, viewDriveShare(sh, tokenURL))
	}
	out.Quota = s.driveQuota(r, result.Owner)
	s.applySidebar(&out, s.loadSidebar(r))
	return out
}

func (s *Server) handleSearchDrive(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		s.writeJSON(w, http.StatusOK, driveView{Folders: []driveFolderView{}, Files: []driveFileView{}})
		return
	}
	result, err := s.drive.Search(r.Context(), Principal(r.Context()).Address, q, 100)
	if err != nil {
		s.writeFileError(w, err)
		return
	}
	out := driveView{
		Folder:     driveFolderView{},
		Breadcrumb: []driveFolderView{},
		Folders:    make([]driveFolderView, 0, len(result.Folders)),
		Files:      make([]driveFileView, 0, len(result.Files)),
		Level:      store.DriveShareRead,
		Owner:      Principal(r.Context()).Address,
	}
	seenFolders := map[int64]bool{}
	for _, f := range result.Folders {
		// A search result folder may be a shared root; include its owner.
		if seenFolders[f.ID] {
			continue
		}
		seenFolders[f.ID] = true
		out.Folders = append(out.Folders, viewDriveFolder(f, ""))
	}
	for _, f := range result.Files {
		out.Files = append(out.Files, s.viewDriveFile(r, f))
	}
	out.Quota = s.driveQuota(r, Principal(r.Context()).Address)
	s.applySidebar(&out, s.loadSidebar(r))
	s.writeJSON(w, http.StatusOK, out)
}

// handleZipFolder streams one folder tree as a ZIP. The size is checked before
// the archive starts, so an oversized folder is a JSON error rather than a
// half-written archive; the archive itself is streamed in this request's
// goroutine and takes no server-wide lock.
func (s *Server) handleZipFolder(w http.ResponseWriter, r *http.Request) {
	id, ok := driveID(w, r, "id")
	if !ok {
		return
	}
	name, err := s.drive.ZipName(r.Context(), Principal(r.Context()).Address, id)
	if err != nil {
		s.writeFileError(w, err)
		return
	}
	r = r.WithContext(r.Context())
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", contentDisposition("attachment", name))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	if err := s.drive.WriteZip(r.Context(), Principal(r.Context()).Address, id, w); err != nil {
		// The headers are already sent; the connection is the only signal
		// left. Log the failure instead of pretending the archive is whole.
		s.log.Error("folder zip failed", "folder", id, "error", err)
	}
}

func (s *Server) handlePublicZipFolder(w http.ResponseWriter, r *http.Request) {
	folderID, ok := driveID(w, r, "folderID")
	if !ok {
		return
	}
	token := chi.URLParam(r, "token")
	name, err := s.drive.ZipNameLink(r.Context(), token, folderID)
	if err != nil {
		s.writeFileError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", contentDisposition("attachment", name))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	if err := s.drive.WriteZipLink(r.Context(), token, folderID, w); err != nil {
		s.log.Error("public folder zip failed", "folder", folderID, "error", err)
	}
}

func (s *Server) handleDriveHome(w http.ResponseWriter, r *http.Request) {
	root, err := s.drive.Root(r.Context(), Principal(r.Context()).Address)
	if err != nil {
		s.writeFileError(w, err)
		return
	}
	result, err := s.drive.Browse(r.Context(), Principal(r.Context()).Address, root.ID)
	if err != nil {
		s.writeFileError(w, err)
		return
	}
	out := s.driveView(r, result)
	out.Folder.Name = "My files"
	s.writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleBrowseFolder(w http.ResponseWriter, r *http.Request) {
	id, ok := driveID(w, r, "id")
	if !ok {
		return
	}
	result, err := s.drive.Browse(r.Context(), Principal(r.Context()).Address, id)
	if err != nil {
		s.writeFileError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, s.driveView(r, result))
}

func (s *Server) handleCreateDriveFolder(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ParentID int64  `json:"parent_id"`
		Name     string `json:"name"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		s.writeError(w, http.StatusBadRequest, "malformed request")
		return
	}
	parent := in.ParentID
	if parent == 0 {
		root, err := s.drive.Root(r.Context(), Principal(r.Context()).Address)
		if err != nil {
			s.writeFileError(w, err)
			return
		}
		parent = root.ID
	}
	folder, err := s.drive.CreateFolder(r.Context(), Principal(r.Context()).Address, parent, in.Name)
	if err != nil {
		s.writeFileError(w, err)
		return
	}
	s.writeJSON(w, http.StatusCreated, viewDriveFolder(folder, store.DriveShareWrite))
}

func (s *Server) handleUpdateDriveFolder(w http.ResponseWriter, r *http.Request) {
	id, ok := driveID(w, r, "id")
	if !ok {
		return
	}
	var in struct {
		Name     string `json:"name"`
		ParentID *int64 `json:"parent_id"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		s.writeError(w, http.StatusBadRequest, "malformed request")
		return
	}
	folder, err := s.drive.UpdateFolder(r.Context(), Principal(r.Context()).Address, id, in.Name, in.ParentID)
	if err != nil {
		s.writeFileError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, viewDriveFolder(folder, store.DriveShareWrite))
}

func (s *Server) handleDeleteDriveFolder(w http.ResponseWriter, r *http.Request) {
	id, ok := driveID(w, r, "id")
	if !ok {
		return
	}
	if err := s.drive.DeleteFolder(r.Context(), Principal(r.Context()).Address, id); err != nil {
		s.writeFileError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleUploadDriveFile reads one multipart file and stores it in the folder.
func (s *Server) handleUploadDriveFile(w http.ResponseWriter, r *http.Request) {
	folderID, ok := driveID(w, r, "id")
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, s.drive.MaxUploadBytes()+1<<20)
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		s.writeError(w, http.StatusBadRequest, "expected a multipart file upload")
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		s.writeError(w, http.StatusBadRequest, "a file field is required")
		return
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, s.drive.MaxUploadBytes()+1))
	if err != nil {
		s.writeError(w, http.StatusBadRequest, "could not read the file")
		return
	}
	if int64(len(data)) > s.drive.MaxUploadBytes() {
		s.writeError(w, http.StatusRequestEntityTooLarge, "the file is too large")
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		name = header.Filename
	}
	stored, err := s.drive.Upload(r.Context(), Principal(r.Context()).Address, folderID,
		name, header.Header.Get("Content-Type"), data)
	if err != nil {
		s.writeFileError(w, err)
		return
	}
	s.writeJSON(w, http.StatusCreated, s.viewDriveFile(r, stored))
}

// handleCraftDriveLink returns a short-lived URL the SolidCraft web app can
// fetch directly, because it cannot use the SPA's bearer token.
func (s *Server) handleCraftDriveLink(w http.ResponseWriter, r *http.Request) {
	id, ok := driveID(w, r, "id")
	if !ok {
		return
	}
	token, err := s.drive.CraftOpenToken(r.Context(), Principal(r.Context()).Address, id)
	if err != nil {
		s.writeFileError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	s.writeJSON(w, http.StatusCreated, map[string]string{
		"url": "/api/v1/craft/open/" + token,
	})
}

// handleCraftAvailable reports whether a craft app is installed and its URL,
// so the New menu can refuse to create a document for an absent app.
func (s *Server) handleCraftAvailable(w http.ResponseWriter, r *http.Request) {
	app := chi.URLParam(r, "app")
	url := s.drive.CraftAppURL(app)
	w.Header().Set("Cache-Control", "no-store")
	s.writeJSON(w, http.StatusOK, map[string]any{
		"available": url != "" && s.craftAvailable(app),
		"url":       url,
	})
}

func (s *Server) handleCraftOpen(w http.ResponseWriter, r *http.Request) {
	token := chi.URLParam(r, "token")
	file, data, err := s.drive.CraftOpenData(r.Context(), token)
	if err != nil {
		s.writeFileError(w, err)
		return
	}
	serveDownload(w, file.MIME, file.Name, data)
}

func (s *Server) handleDownloadDriveFile(w http.ResponseWriter, r *http.Request) {
	id, ok := driveID(w, r, "id")
	if !ok {
		return
	}
	file, data, err := s.drive.Get(r.Context(), Principal(r.Context()).Address, id)
	if err != nil {
		s.writeFileError(w, err)
		return
	}
	serveDownload(w, file.MIME, file.Name, data)
}

func (s *Server) handleReplaceDriveFile(w http.ResponseWriter, r *http.Request) {
	id, ok := driveID(w, r, "id")
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, s.drive.MaxUploadBytes()+1<<20)
	data, err := io.ReadAll(io.LimitReader(r.Body, s.drive.MaxUploadBytes()+1))
	if err != nil {
		s.writeError(w, http.StatusBadRequest, "could not read the file")
		return
	}
	if int64(len(data)) > s.drive.MaxUploadBytes() {
		s.writeError(w, http.StatusRequestEntityTooLarge, "the file is too large")
		return
	}
	file, err := s.drive.Replace(r.Context(), Principal(r.Context()).Address, id,
		r.Header.Get("Content-Type"), data)
	if err != nil {
		s.writeFileError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, s.viewDriveFile(r, file))
}

func (s *Server) handleUpdateDriveFile(w http.ResponseWriter, r *http.Request) {
	id, ok := driveID(w, r, "id")
	if !ok {
		return
	}
	var in struct {
		Name     string `json:"name"`
		FolderID *int64 `json:"folder_id"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		s.writeError(w, http.StatusBadRequest, "malformed request")
		return
	}
	file, err := s.drive.UpdateFile(r.Context(), Principal(r.Context()).Address, id, in.Name, in.FolderID)
	if err != nil {
		s.writeFileError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, s.viewDriveFile(r, file))
}

func (s *Server) handleDeleteDriveFile(w http.ResponseWriter, r *http.Request) {
	id, ok := driveID(w, r, "id")
	if !ok {
		return
	}
	if err := s.drive.Delete(r.Context(), Principal(r.Context()).Address, id); err != nil {
		s.writeFileError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleFavoriteFolder stars a folder (PUT) or unstars it (DELETE). The UI
// sends the folder id; the account is always the signed-in caller.
func (s *Server) handleFavoriteFolder(w http.ResponseWriter, r *http.Request) {
	id, ok := driveID(w, r, "id")
	if !ok {
		return
	}
	err := s.drive.SetFavorite(r.Context(), Principal(r.Context()).Address,
		files.FavoriteFolder, id, r.Method == http.MethodPut)
	if err != nil {
		s.writeFileError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleUnfavoriteFolder(w http.ResponseWriter, r *http.Request) {
	id, ok := driveID(w, r, "id")
	if !ok {
		return
	}
	if err := s.drive.SetFavorite(r.Context(), Principal(r.Context()).Address,
		files.FavoriteFolder, id, false); err != nil {
		s.writeFileError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleFavoriteFile stars a file (PUT) or unstars it (DELETE).
func (s *Server) handleFavoriteFile(w http.ResponseWriter, r *http.Request) {
	id, ok := driveID(w, r, "id")
	if !ok {
		return
	}
	err := s.drive.SetFavorite(r.Context(), Principal(r.Context()).Address,
		files.FavoriteFile, id, r.Method == http.MethodPut)
	if err != nil {
		s.writeFileError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleUnfavoriteFile(w http.ResponseWriter, r *http.Request) {
	id, ok := driveID(w, r, "id")
	if !ok {
		return
	}
	if err := s.drive.SetFavorite(r.Context(), Principal(r.Context()).Address,
		files.FavoriteFile, id, false); err != nil {
		s.writeFileError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleListDriveShares(w http.ResponseWriter, r *http.Request) {
	id, ok := driveID(w, r, "id")
	if !ok {
		return
	}
	shares, err := s.drive.ListShares(r.Context(), Principal(r.Context()).Address, id)
	if err != nil {
		s.writeFileError(w, err)
		return
	}
	out := make([]driveShareView, 0, len(shares))
	for _, sh := range shares {
		tokenURL := ""
		if sh.Token != "" {
			tokenURL = "/share/" + sh.Token
		}
		out = append(out, viewDriveShare(sh, tokenURL))
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"shares": out})
}

func (s *Server) handleShareDriveFolder(w http.ResponseWriter, r *http.Request) {
	id, ok := driveID(w, r, "id")
	if !ok {
		return
	}
	var in struct {
		SubjectKind    string `json:"subject_kind"`
		SubjectAddress string `json:"subject_address"`
		SubjectGroupID int64  `json:"subject_group_id"`
		Level          string `json:"level"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		s.writeError(w, http.StatusBadRequest, "malformed request")
		return
	}
	switch in.SubjectKind {
	case "user":
		share, err := s.drive.ShareUser(r.Context(), Principal(r.Context()).Address, id,
			in.SubjectAddress, in.Level)
		if err != nil {
			s.writeFileError(w, err)
			return
		}
		s.writeJSON(w, http.StatusCreated, viewDriveShare(share, ""))
	case "group":
		share, err := s.drive.ShareGroup(r.Context(), Principal(r.Context()).Address, id,
			in.SubjectGroupID, in.Level)
		if err != nil {
			s.writeFileError(w, err)
			return
		}
		s.writeJSON(w, http.StatusCreated, viewDriveShare(share, ""))
	default:
		s.writeError(w, http.StatusBadRequest, "subject kind must be user or group")
	}
}

func (s *Server) handleCreateDriveLink(w http.ResponseWriter, r *http.Request) {
	id, ok := driveID(w, r, "id")
	if !ok {
		return
	}
	share, err := s.drive.ShareLink(r.Context(), Principal(r.Context()).Address, id)
	if err != nil {
		s.writeFileError(w, err)
		return
	}
	s.writeJSON(w, http.StatusCreated, viewDriveShare(share, "/share/"+share.Token))
}

func (s *Server) handleDeleteDriveShare(w http.ResponseWriter, r *http.Request) {
	id, ok := driveID(w, r, "id")
	if !ok {
		return
	}
	shareID, ok := driveID(w, r, "shareID")
	if !ok {
		return
	}
	if err := s.drive.DeleteShare(r.Context(), Principal(r.Context()).Address, id, shareID); err != nil {
		s.writeFileError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- public links ----------------------------------------------------------

func (s *Server) handlePublicDrive(w http.ResponseWriter, r *http.Request) {
	result, err := s.drive.BrowseLink(r.Context(), chi.URLParam(r, "token"), 0)
	if err != nil {
		s.writeFileError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, s.publicView(r, result))
}

func (s *Server) handlePublicDriveFolder(w http.ResponseWriter, r *http.Request) {
	folderID, ok := driveID(w, r, "folderID")
	if !ok {
		return
	}
	result, err := s.drive.BrowseLink(r.Context(), chi.URLParam(r, "token"), folderID)
	if err != nil {
		s.writeFileError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, s.publicView(r, result))
}

func (s *Server) handlePublicDriveDownload(w http.ResponseWriter, r *http.Request) {
	fileID, ok := driveID(w, r, "fileID")
	if !ok {
		return
	}
	file, data, err := s.drive.DownloadLink(r.Context(), chi.URLParam(r, "token"), fileID)
	if err != nil {
		s.writeFileError(w, err)
		return
	}
	serveDownload(w, file.MIME, file.Name, data)
}

func (s *Server) publicView(r *http.Request, result files.BrowseResult) driveView {
	out := driveView{
		Folder:     viewDriveFolder(result.Folder, store.DriveShareRead),
		Breadcrumb: make([]driveFolderView, 0),
		Folders:    make([]driveFolderView, 0, len(result.Folders)),
		Files:      make([]driveFileView, 0, len(result.Files)),
		Level:      store.DriveShareRead,
		Owner:      result.Owner,
	}
	token := chi.URLParam(r, "token")
	for _, f := range result.Breadcrumb {
		v := viewDriveFolder(f, store.DriveShareRead)
		out.Breadcrumb = append(out.Breadcrumb, v)
	}
	for _, f := range result.Folders {
		out.Folders = append(out.Folders, viewDriveFolder(f, store.DriveShareRead))
	}
	for _, f := range result.Files {
		v := s.viewDriveFile(r, f)
		v.DownloadURL = "/api/v1/public/files/" + token + "/files/" + strconv.FormatInt(f.ID, 10)
		out.Files = append(out.Files, v)
	}
	return out
}

// handleSharePage renders the link as plain HTML so a recipient without the
// app can browse and download without signing in.
func (s *Server) handleSharePage(w http.ResponseWriter, r *http.Request) {
	var folderID int64
	if raw := chi.URLParam(r, "folderID"); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			http.Error(w, "invalid folder", http.StatusBadRequest)
			return
		}
		folderID = n
	}
	result, err := s.drive.BrowseLink(r.Context(), chi.URLParam(r, "token"), folderID)
	if err != nil {
		writeSharePageError(w, err)
		return
	}
	token := chi.URLParam(r, "token")
	var b strings.Builder
	b.WriteString("<!doctype html><html><head><meta charset=\"utf-8\"><meta name=\"viewport\" content=\"width=device-width,initial-scale=1\"><title>Shared files</title><style>body{font-family:sans-serif;max-width:44rem;margin:3rem auto;padding:0 1rem;color:#1f2937}ul{list-style:none;padding:0}li{padding:.5rem 0;border-bottom:1px solid #e5e7eb}a{color:#2563eb;text-decoration:none}.muted{color:#6b7280;font-size:.9rem}.crumb{color:#6b7280;font-size:.9rem}</style></head><body>")
	fmt.Fprintf(&b, "<h1>%s</h1>", html.EscapeString(result.Folder.Name))
	// Breadcrumb, starting at the shared folder.
	names := make([]string, 0, len(result.Breadcrumb))
	for _, f := range result.Breadcrumb {
		names = append(names, html.EscapeString(f.Name))
	}
	if len(names) > 0 {
		fmt.Fprintf(&b, "<p class=\"crumb\">%s</p>", strings.Join(names, " / "))
	}
	if len(result.Folders) > 0 {
		b.WriteString("<h2>Folders</h2><ul>")
		for _, f := range result.Folders {
			fmt.Fprintf(&b, "<li><a href=\"/share/%s/%d\">&#128193; %s</a></li>",
				token, f.ID, html.EscapeString(f.Name))
		}
		b.WriteString("</ul>")
	}
	b.WriteString("<h2>Files</h2><ul>")
	for _, f := range result.Files {
		fmt.Fprintf(&b, "<li><a href=\"/api/v1/public/files/%s/files/%d\">&#128196; %s</a> <span class=\"muted\">%s</span></li>",
			token, f.ID, html.EscapeString(f.Name), humanSize(f.Size))
	}
	b.WriteString("</ul></body></html>")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(b.String()))
}

func writeSharePageError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	message := "The shared folder could not be opened."
	switch {
	case errors.Is(err, files.ErrNotFound):
		status = http.StatusNotFound
		message = "This shared link does not exist or has expired."
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write([]byte("<!doctype html><html><body><p>" + html.EscapeString(message) + "</p></body></html>"))
}

func humanSize(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d bytes", n)
	}
	if n < 1<<20 {
		return fmt.Sprintf("%.1f KiB", float64(n)/1024)
	}
	return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
}

// --- helpers ---------------------------------------------------------------

func driveID(w http.ResponseWriter, r *http.Request, name string) (int64, bool) {
	raw := chi.URLParam(r, name)
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		writeErrorTo(w, http.StatusBadRequest, "invalid id")
		return 0, false
	}
	return id, true
}

func writeErrorTo(w http.ResponseWriter, code int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_, _ = w.Write([]byte(`{"error":` + strconv.Quote(message) + `"}`))
}

func (s *Server) writeFileError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, files.ErrInvalid):
		s.writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, files.ErrDenied):
		s.writeError(w, http.StatusForbidden, "this folder does not grant that")
	case errors.Is(err, files.ErrNotFound):
		s.writeError(w, http.StatusNotFound, "no such file")
	case errors.Is(err, files.ErrConflict):
		s.writeError(w, http.StatusConflict, "a file or folder of that name already exists")
	case errors.Is(err, files.ErrQuota):
		s.writeError(w, http.StatusInsufficientStorage, err.Error())
	default:
		s.log.Error("drive request failed", "error", err)
		s.writeError(w, http.StatusInternalServerError, "the drive request failed")
	}
}
