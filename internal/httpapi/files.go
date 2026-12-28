package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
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

	"github.com/linchange/linchange/internal/embeddings"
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
		r.Get("/folders/{id}/sort", s.handleGetFolderSort)
		r.Put("/folders/{id}/sort", s.handleSetFolderSort)
		r.Post("/folders", s.handleCreateDriveFolder)
		r.Patch("/folders/{id}", s.handleUpdateDriveFolder)
		r.Delete("/folders/{id}", s.handleDeleteDriveFolder)
		r.Post("/folders/{id}/files", s.handleUploadDriveFile)
		r.Get("/search", s.handleSearchDrive)
		// AI search: text by meaning, or an image — the same vector space
		// answers both, so a picture is found by picture and by the words on
		// it. The image arrives as a multipart field because a query string
		// cannot carry one.
		r.Post("/search-ai", s.handleSearchDriveAI)
		r.Get("/folders/{id}/zip", s.handleZipFolder)
		r.Get("/folders/{id}/shares", s.handleListDriveShares)
		r.Post("/folders/{id}/shares", s.handleShareDriveFolder)
		r.Post("/folders/{id}/link", s.handleCreateDriveLink)
		r.Delete("/folders/{id}/shares/{shareID}", s.handleDeleteDriveShare)
		r.Put("/folders/{id}/favorite", s.handleFavoriteFolder)
		r.Delete("/folders/{id}/favorite", s.handleUnfavoriteFolder)
		r.Put("/files/{id}/favorite", s.handleFavoriteFile)
		r.Delete("/files/{id}/favorite", s.handleUnfavoriteFile)
		r.Get("/files/{id}", s.handleGetDriveFile)
		r.Get("/files/{id}/download", s.handleDownloadDriveFile)
		r.Post("/files/{id}/craft-link", s.handleCraftDriveLink)
		r.Post("/files/{id}/stream-link", s.handleMediaStreamLink)
		r.Post("/files/{id}/duplicate", s.handleDuplicateDriveFile)
		r.Get("/craft/{app}/available", s.handleCraftAvailable)
		r.Get("/writable-folders", s.handleDriveWritableFolders)
		r.Post("/files/{id}/webdav-token", s.handleCraftWebDAVToken)
		r.Put("/files/{id}/content", s.handleReplaceDriveFile)
		r.Patch("/files/{id}", s.handleUpdateDriveFile)
		r.Delete("/files/{id}", s.handleDeleteDriveFile)
		r.Post("/mail-attachments", s.handleUploadMailAttachment)
		r.Post("/files/{id}/link", s.handleDriveFileLink)
		r.Get("/files/{id}/versions", s.handleDriveFileVersions)
		r.Get("/files/{id}/versions/{versionID}/download", s.handleDriveVersionDownload)
		r.Post("/files/{id}/versions/{versionID}/restore", s.handleRestoreDriveVersion)
		r.Get("/trash", s.handleDriveTrash)
		r.Post("/trash/folders/{id}/restore", s.handleRestoreDriveFolderTrash)
		r.Post("/trash/files/{id}/restore", s.handleRestoreDriveFileTrash)
		r.Delete("/trash/folders/{id}", s.handlePurgeDriveFolder)
		r.Delete("/trash/files/{id}", s.handlePurgeDriveFile)
		r.Post("/zip", s.handleZipSelection)
		r.Get("/craft-settings/{app}", s.handleGetCraftSettings)
		r.Put("/craft-settings/{app}", s.handleSetCraftSettings)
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
	r.Get("/public/file/{token}", s.handlePublicFileLink)
	// A <video> element streams media through this capability URL; it cannot
	// attach the SPA's bearer token, so playback rides on the short-lived token.
	r.Get("/media/{token}", s.handleMediaStream)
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
	TrashedAt   string `json:"trashed_at,omitempty"`
	DownloadURL string `json:"download_url"`
	// SHA256 is the file's revision: the hex digest of its bytes. An editor
	// carries it back as If-Match on save, and the server refuses a save whose
	// revision has gone stale with 412 instead of overwriting silently.
	SHA256 string `json:"sha256"`
	// CraftApp names the StoryTold app that edits this file, and CraftURL its
	// configured base address. Both are empty when the file is not a craft
	// document or the app is not configured.
	CraftApp string `json:"craft_app,omitempty"`
	CraftURL string `json:"craft_url,omitempty"`
	// CraftAvailable is false when the optional linchange-craft package is not
	// installed under the web root; the UI warns instead of opening a 404.
	CraftAvailable bool `json:"craft_available"`
	// GanttFile marks a .lingantt chart document editable in the built-in
	// Gantt Charts app.
	GanttFile bool `json:"gantt_file,omitempty"`
	// CanWrite is set on a single-file lookup so an editor opened from Files
	// knows whether the folder allows saving.
	CanWrite bool `json:"can_write,omitempty"`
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
	TrashedAt string `json:"trashed_at,omitempty"`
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
	// AICoverage rides along on AI search answers: how much of the drive the
	// index holds, and whether the search can be called complete. It is absent
	// on every answer that did not come from the index.
	AICoverage *embeddings.Coverage `json:"ai_coverage,omitempty"`
	Folder     driveFolderView      `json:"folder"`
	Breadcrumb []driveFolderView    `json:"breadcrumb"`
	Folders    []driveFolderView    `json:"folders"`
	Files      []driveFileView      `json:"files"`
	Shares     []driveShareView     `json:"shares,omitempty"`
	// Shared lists folders other accounts opened to the caller; Favourites are
	// the caller's starred folders and files. Both feed the sidebar and travel
	// with every browse, so one load keeps the panel in step.
	Shared          []driveFolderView `json:"shared"`
	FavoriteFolders []driveFolderView `json:"favorite_folders"`
	FavoriteFiles   []driveFileView   `json:"favorite_files"`
	Level           string            `json:"level"`
	Owner           string            `json:"owner"`
	Quota           driveQuotaView    `json:"quota"`
	// FilesTotal is the live file count, so the UI loads the next page while
	// scrolling a large folder.
	FilesTotal int64 `json:"files_total"`
}

type driveQuotaView struct {
	UsedBytes  int64 `json:"used_bytes"`
	LimitBytes int64 `json:"limit_bytes"`
}

func viewDriveFolder(f store.DriveFolder, level string) driveFolderView {
	v := driveFolderView{
		ID: f.ID, Name: f.Name, ParentID: f.ParentID, Owner: f.Owner, Level: level,
		CreatedAt: f.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt: f.UpdatedAt.UTC().Format(time.RFC3339),
	}
	if f.TrashedAt != nil {
		v.TrashedAt = f.TrashedAt.UTC().Format(time.RFC3339)
	}
	return v
}

func (s *Server) viewDriveFile(r *http.Request, f store.DriveFile) driveFileView {
	app, url := s.drive.CraftAppFor(f.Name)
	v := driveFileView{
		ID: f.ID, FolderID: f.FolderID, Name: f.Name, MIME: f.MIME, Size: f.Size,
		CreatedAt:   f.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt:   f.UpdatedAt.UTC().Format(time.RFC3339),
		DownloadURL: "/api/v1/files/files/" + strconv.FormatInt(f.ID, 10) + "/download",
		SHA256:      hex.EncodeToString(f.BlobSHA256),
		CraftApp:    app, CraftURL: url,
		CraftAvailable: s.craftAvailable(app),
		GanttFile:      strings.HasSuffix(strings.ToLower(strings.TrimSpace(f.Name)), ".lingantt"),
	}
	if f.TrashedAt != nil {
		v.TrashedAt = f.TrashedAt.UTC().Format(time.RFC3339)
	}
	return v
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
	// OpenPCB is not a static bundle under /craft: the optional sidecar service it
	// is configured with is what makes it available.
	if app == "openpcb" {
		return s.drive.CraftAppURL("openpcb") != ""
	}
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
		FilesTotal: result.FilesTotal,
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

	// AI search retrieves by meaning. Like the mail toggle, it answers with the
	// word search — flagged — when the index is not there: a search the user
	// asked for must not dead-end.
	if r.URL.Query().Get("ai") == "1" && s.embeddings != nil && s.embeddings.Available() {
		s.searchDriveAI(w, r, q, "")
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
// handleSearchDriveAI is the drive's AI search with an image: the query is a
// picture, uploaded as a multipart field, and the search answers with the
// pictures closest to it — and, because the embedding model sees what is on
// them, the files whose words match the description too. Text alone goes
// through the same handler when the image field is absent.
func (s *Server) handleSearchDriveAI(w http.ResponseWriter, r *http.Request) {
	if s.embeddings == nil || !s.embeddings.Available() {
		s.writeError(w, http.StatusServiceUnavailable, "AI search is not available on this server")
		return
	}
	q := strings.TrimSpace(r.FormValue("query"))
	imageData := ""
	file, header, err := r.FormFile("image")
	if err == nil {
		defer file.Close()
		// The bound matches the index's own: a picture above it is refused
		// rather than carried to the endpoint.
		data, rerr := io.ReadAll(io.LimitReader(file, (8<<20)+1))
		if rerr != nil {
			s.writeFileError(w, rerr)
			return
		}
		if len(data) > 8<<20 {
			s.writeError(w, http.StatusRequestEntityTooLarge, "the image is above the 8 MiB limit for AI search")
			return
		}
		mime := header.Header.Get("Content-Type")
		if !strings.HasPrefix(mime, "image/") {
			mime = http.DetectContentType(data)
		}
		imageData = "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)
	}
	if q == "" && imageData == "" {
		s.writeError(w, http.StatusBadRequest, "AI search needs words or an image")
		return
	}
	s.searchDriveAI(w, r, q, imageData)
}

// searchDriveAI runs the semantic search over the owner's files and answers
// with the drive view the interface already renders, the coverage riding along
// so the interface can warn when the index is still catching up.
func (s *Server) searchDriveAI(w http.ResponseWriter, r *http.Request, q, imageData string) {
	owner := Principal(r.Context()).Address
	ids, err := s.embeddings.SearchFiles(r.Context(), owner, q, imageData, 100)
	if err != nil {
		// The endpoint is down or refused the query: say so, rather than
		// answer with an empty list the user would read as "no matches".
		s.writeError(w, http.StatusServiceUnavailable, "AI search could not run: "+err.Error())
		return
	}
	files, err := s.drive.FilesByIDs(r.Context(), owner, ids)
	if err != nil {
		s.writeFileError(w, err)
		return
	}
	out := driveView{
		Folder:     driveFolderView{},
		Breadcrumb: []driveFolderView{},
		Folders:    []driveFolderView{},
		Files:      make([]driveFileView, 0, len(files)),
		Level:      store.DriveShareRead,
		Owner:      owner,
	}
	coverage := s.embeddings.Coverage(r.Context(), owner, "file")
	out.AICoverage = &coverage
	for _, f := range files {
		out.Files = append(out.Files, s.viewDriveFile(r, f))
	}
	s.writeJSON(w, http.StatusOK, out)
}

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
	offset, limit := drivePage(r)
	result, err := s.drive.BrowsePage(r.Context(), Principal(r.Context()).Address, root.ID, offset, limit)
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
	offset, limit := drivePage(r)
	result, err := s.drive.BrowsePage(r.Context(), Principal(r.Context()).Address, id, offset, limit)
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

func (s *Server) handleDriveWritableFolders(w http.ResponseWriter, r *http.Request) {
	folders, err := s.drive.WritableFolders(r.Context(), Principal(r.Context()).Address)
	if err != nil {
		s.writeFileError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"folders": folders})
}

func (s *Server) handleCraftWebDAVToken(w http.ResponseWriter, r *http.Request) {
	id, ok := driveID(w, r, "id")
	if !ok {
		return
	}
	token, err := s.drive.CraftWebDAVToken(r.Context(), Principal(r.Context()).Address, id)
	if err != nil {
		s.writeFileError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	s.writeJSON(w, http.StatusOK, map[string]any{"url": "/webdav/", "token": token})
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

// handleMediaStreamLink returns a short-lived URL a <video> element can stream
// and seek through. Media elements cannot attach the SPA's bearer token, so
// playback rides on a capability URL, the same way SolidCraft fetches an ?open
// URL. The token grants read access to this one file until it expires.
func (s *Server) handleMediaStreamLink(w http.ResponseWriter, r *http.Request) {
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
		"url": "/api/v1/media/" + token,
	})
}

// handleDuplicateDriveFile creates a copy of a file in the same folder.
func (s *Server) handleDuplicateDriveFile(w http.ResponseWriter, r *http.Request) {
	id, ok := driveID(w, r, "id")
	if !ok {
		return
	}
	file, err := s.drive.Duplicate(r.Context(), Principal(r.Context()).Address, id)
	if err != nil {
		s.writeFileError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	s.writeJSON(w, http.StatusCreated, s.viewDriveFile(r, file))
}

// handleMediaStream serves a file's bytes with HTTP range support so a video
// player can buffer and seek without downloading the whole file first. The
// token is a short-lived capability, so this route is unauthenticated.
func (s *Server) handleMediaStream(w http.ResponseWriter, r *http.Request) {
	token := chi.URLParam(r, "token")
	file, f, _, err := s.drive.CraftOpenStream(r.Context(), token)
	if err != nil {
		s.writeFileError(w, err)
		return
	}
	defer f.Close()
	mime := file.MIME
	if mime == "" {
		mime = "application/octet-stream"
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	// ServeContent answers range requests with 206 Partial Content and streams
	// from the seekable handle, setting Content-Length and Accept-Ranges itself.
	http.ServeContent(w, r, file.Name, file.UpdatedAt, f)
}

// handleGetDriveFile answers with one file's view — its revision included —
// without its bytes. An editor polls it to notice a change underneath a clean
// document and refresh silently, before a save would ever collide.
func (s *Server) handleGetDriveFile(w http.ResponseWriter, r *http.Request) {
	id, ok := driveID(w, r, "id")
	if !ok {
		return
	}
	file, err := s.drive.Meta(r.Context(), Principal(r.Context()).Address, id)
	if err != nil {
		s.writeFileError(w, err)
		return
	}
	w.Header().Set("ETag", `"`+hex.EncodeToString(file.BlobSHA256)+`"`)
	view := s.viewDriveFile(r, file)
	view.CanWrite = s.drive.RequireWrite(r.Context(), Principal(r.Context()).Address, file.FolderID) == nil
	s.writeJSON(w, http.StatusOK, view)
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
	// The download carries the revision it serves, so a client can hold on to
	// it and send it back as If-Match when it saves.
	w.Header().Set("ETag", `"`+hex.EncodeToString(file.BlobSHA256)+`"`)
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
	// The standard conditional write: If-Match names the revision the caller
	// started from, and a save against a file that has moved on is refused
	// with 412 rather than overwriting somebody else's answer. An absent
	// header asks nothing — the save proceeds, as before.
	expected, serr := parseIfMatch(r.Header.Get("If-Match"))
	if serr != nil {
		s.writeError(w, http.StatusBadRequest, serr.Error())
		return
	}
	file, err := s.drive.Replace(r.Context(), Principal(r.Context()).Address, id,
		r.Header.Get("Content-Type"), data, expected)
	if err != nil {
		if errors.Is(err, files.ErrPrecondition) {
			s.writeConflict(w, r, id)
			return
		}
		s.writeFileError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, s.viewDriveFile(r, file))
}

// parseIfMatch reads an If-Match header into the digest it names. The value is
// a quoted or bare entity tag — the hex sha256 the file view carries — or "*"
// for "any revision". An empty header is no precondition at all.
func parseIfMatch(header string) ([]byte, error) {
	h := strings.TrimSpace(header)
	if h == "" || h == "*" {
		return nil, nil
	}
	// A comma-separated list of tags is allowed by the RFC; a client that
	// sends one has not said which revision it means, so judge the first.
	if i := strings.Index(h, ","); i >= 0 {
		h = strings.TrimSpace(h[:i])
	}
	h = strings.TrimPrefix(h, "W/")
	h = strings.Trim(h, `"`)
	digest, err := hex.DecodeString(h)
	if err != nil || len(digest) != 32 {
		return nil, errors.New("the If-Match header is not an entity tag of this server")
	}
	return digest, nil
}

// writeConflict answers a refused conditional save: 412 with the file's
// current state, so the editor can offer the user the choice — save under
// another name, overwrite, or discard — instead of guessing.
func (s *Server) writeConflict(w http.ResponseWriter, r *http.Request, id int64) {
	file, _, err := s.drive.Get(r.Context(), Principal(r.Context()).Address, id)
	if err != nil {
		s.writeError(w, http.StatusConflict, "the file changed while you were editing it")
		return
	}
	w.Header().Set("ETag", `"`+hex.EncodeToString(file.BlobSHA256)+`"`)
	s.writeJSON(w, http.StatusPreconditionFailed, map[string]any{
		"error":    "the file changed while you were editing it",
		"conflict": true,
		"current":  s.viewDriveFile(r, file),
	})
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
		address := strings.TrimSpace(in.SubjectAddress)
		if address == "" {
			s.writeError(w, http.StatusBadRequest, "an address is required")
			return
		}
		owner := Principal(r.Context()).Address
		internal, err := s.drive.IsLocalAddress(r.Context(), address)
		if err != nil {
			s.writeFileError(w, err)
			return
		}
		if internal {
			share, err := s.drive.ShareUser(r.Context(), owner, id, address, in.Level)
			if err != nil {
				s.writeFileError(w, err)
				return
			}
			s.writeJSON(w, http.StatusCreated, map[string]any{
				"kind":  "user",
				"share": viewDriveShare(share, ""),
			})
			return
		}
		// An external address has no account to grant, so create a link and mail
		// it to them instead of a grant they could never use.
		link, err := s.drive.ShareLink(r.Context(), owner, id)
		if err != nil {
			s.writeFileError(w, err)
			return
		}
		linkURL := s.publicURL + "/share/" + link.Token
		mailed := true
		if err := s.mailShareLink(r.Context(), owner, address, linkURL); err != nil {
			s.log.Error("mailing a share link failed", "to", address, "error", err)
			mailed = false
		}
		s.writeJSON(w, http.StatusCreated, map[string]any{
			"kind":   "link",
			"url":    "/share/" + link.Token,
			"mailed": mailed,
		})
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

// mailShareLink mails an external person the public link to a shared folder.
func (s *Server) mailShareLink(ctx context.Context, owner, to, linkURL string) error {
	subject := fmt.Sprintf("%s shared a folder with you", owner)
	body := fmt.Sprintf(
		"%s shared a folder with you.\n\nOpen it here: %s\n\nIf you were not expecting this, you can ignore this message.\n",
		owner, linkURL)
	_, err := s.mail.SendExternal(ctx, owner, to, subject, body)
	return err
}

// handleGetFolderSort returns the sort the user last used in a folder, or an
// empty key when they never sorted it.
func (s *Server) handleGetFolderSort(w http.ResponseWriter, r *http.Request) {
	id, ok := driveID(w, r, "id")
	if !ok {
		return
	}
	pref, err := store.GetSortPref(r.Context(), s.db, Principal(r.Context()).Address, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.writeJSON(w, http.StatusOK, map[string]string{"key": "", "dir": ""})
			return
		}
		s.writeError(w, http.StatusInternalServerError, "could not read the sort preference")
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]string{"key": pref.SortKey, "dir": pref.SortDir})
}

// handleSetFolderSort remembers the sort the user picked for a folder.
func (s *Server) handleSetFolderSort(w http.ResponseWriter, r *http.Request) {
	id, ok := driveID(w, r, "id")
	if !ok {
		return
	}
	var in struct {
		Key string `json:"key"`
		Dir string `json:"dir"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		s.writeError(w, http.StatusBadRequest, "malformed request")
		return
	}
	if !validSortKey(in.Key) || (in.Dir != "asc" && in.Dir != "desc") {
		s.writeError(w, http.StatusBadRequest, "unknown sort column or direction")
		return
	}
	if err := store.SetSortPref(r.Context(), s.db, Principal(r.Context()).Address, id, in.Key, in.Dir); err != nil {
		s.writeError(w, http.StatusInternalServerError, "could not save the sort preference")
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]string{"key": in.Key, "dir": in.Dir})
}

func validSortKey(key string) bool {
	switch key {
	case "name", "type", "size", "modified":
		return true
	}
	return false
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
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox allow-downloads")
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

// drivePage reads the file page a browse should return. The Files UI asks for
// 200 files first and then loads pages as the user scrolls; WebDAV and the
// server-side list still see every file through the service.
func drivePage(r *http.Request) (offset, limit int) {
	limit = 200
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			if n > 1000 {
				n = 1000
			}
			limit = n
		}
	}
	if raw := strings.TrimSpace(r.URL.Query().Get("offset")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 0 {
			offset = n
		}
	}
	return offset, limit
}

type driveVersionView struct {
	ID          int64  `json:"id"`
	FileID      int64  `json:"file_id"`
	MIME        string `json:"mime"`
	Size        int64  `json:"size"`
	CreatedAt   string `json:"created_at"`
	DownloadURL string `json:"download_url"`
}

type driveVersionsView struct {
	File     driveFileView      `json:"file"`
	Versions []driveVersionView `json:"versions"`
}

func (s *Server) handleDriveFileVersions(w http.ResponseWriter, r *http.Request) {
	id, ok := driveID(w, r, "id")
	if !ok {
		return
	}
	file, versions, err := s.drive.Versions(r.Context(), Principal(r.Context()).Address, id)
	if err != nil {
		s.writeFileError(w, err)
		return
	}
	out := driveVersionsView{File: s.viewDriveFile(r, file)}
	for _, v := range versions {
		out.Versions = append(out.Versions, driveVersionView{
			ID: v.ID, FileID: v.FileID, MIME: v.MIME, Size: v.Size,
			CreatedAt: v.CreatedAt.UTC().Format(time.RFC3339),
			DownloadURL: "/api/v1/files/files/" + strconv.FormatInt(v.FileID, 10) +
				"/versions/" + strconv.FormatInt(v.ID, 10) + "/download",
		})
	}
	s.writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleDriveVersionDownload(w http.ResponseWriter, r *http.Request) {
	id, ok := driveID(w, r, "id")
	if !ok {
		return
	}
	versionID, ok := driveID(w, r, "versionID")
	if !ok {
		return
	}
	_, data, err := s.drive.VersionData(r.Context(), Principal(r.Context()).Address, id, versionID)
	if err != nil {
		s.writeFileError(w, err)
		return
	}
	// The version keeps the file it belonged to; the name is the file's current
	// name, with the version's timestamp in the archive-friendly suffix.
	name := "version-" + strconv.FormatInt(versionID, 10)
	serveDownload(w, "application/octet-stream", name, data)
}

func (s *Server) handleRestoreDriveVersion(w http.ResponseWriter, r *http.Request) {
	id, ok := driveID(w, r, "id")
	if !ok {
		return
	}
	versionID, ok := driveID(w, r, "versionID")
	if !ok {
		return
	}
	file, err := s.drive.RestoreVersion(r.Context(), Principal(r.Context()).Address, id, versionID)
	if err != nil {
		s.writeFileError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, s.viewDriveFile(r, file))
}

func (s *Server) handleDriveFileLink(w http.ResponseWriter, r *http.Request) {
	id, ok := driveID(w, r, "id")
	if !ok {
		return
	}
	link, err := s.drive.FileLink(r.Context(), Principal(r.Context()).Address, id)
	if err != nil {
		s.writeFileError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	s.writeJSON(w, http.StatusCreated, map[string]any{
		"token":   link.Token,
		"file_id": link.FileID,
		"url":     "/api/v1/public/file/" + link.Token,
	})
}

// handleDriveTrash lists the signed-in owner's trash. There is no separate
// per-share trash: a folder shared with another drive belongs to its owner.
func (s *Server) handleDriveTrash(w http.ResponseWriter, r *http.Request) {
	result, err := s.drive.Trash(r.Context(), Principal(r.Context()).Address)
	if err != nil {
		s.writeFileError(w, err)
		return
	}
	folders := make([]driveFolderView, 0, len(result.Folders))
	files := make([]driveFileView, 0, len(result.Files))
	for _, f := range result.Folders {
		folders = append(folders, viewDriveFolder(f, ""))
	}
	for _, f := range result.Files {
		files = append(files, s.viewDriveFile(r, f))
	}
	s.writeJSON(w, http.StatusOK, map[string]any{
		"folders":     folders,
		"files":       files,
		"retain_days": result.RetainDays,
	})
}

func (s *Server) handleRestoreDriveFolderTrash(w http.ResponseWriter, r *http.Request) {
	id, ok := driveID(w, r, "id")
	if !ok {
		return
	}
	folder, err := s.drive.RestoreFolder(r.Context(), Principal(r.Context()).Address, id)
	if err != nil {
		s.writeFileError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, viewDriveFolder(folder, store.DriveShareWrite))
}

func (s *Server) handleRestoreDriveFileTrash(w http.ResponseWriter, r *http.Request) {
	id, ok := driveID(w, r, "id")
	if !ok {
		return
	}
	file, err := s.drive.RestoreFile(r.Context(), Principal(r.Context()).Address, id)
	if err != nil {
		s.writeFileError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, s.viewDriveFile(r, file))
}

func (s *Server) handlePurgeDriveFolder(w http.ResponseWriter, r *http.Request) {
	id, ok := driveID(w, r, "id")
	if !ok {
		return
	}
	if err := s.drive.PurgeFolder(r.Context(), Principal(r.Context()).Address, id); err != nil {
		s.writeFileError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handlePurgeDriveFile(w http.ResponseWriter, r *http.Request) {
	id, ok := driveID(w, r, "id")
	if !ok {
		return
	}
	if err := s.drive.PurgeFile(r.Context(), Principal(r.Context()).Address, id); err != nil {
		s.writeFileError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleZipSelection streams the files and folders selected in the Files view
// as one archive. The request names ids rather than a folder, so the archive
// can mix a folder's whole tree with individual files from elsewhere.
func (s *Server) handleZipSelection(w http.ResponseWriter, r *http.Request) {
	var in struct {
		FolderIDs []int64 `json:"folder_ids"`
		FileIDs   []int64 `json:"file_ids"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		s.writeError(w, http.StatusBadRequest, "malformed request")
		return
	}
	if len(in.FolderIDs) == 0 && len(in.FileIDs) == 0 {
		s.writeError(w, http.StatusBadRequest, "select at least one file or folder")
		return
	}
	owner := Principal(r.Context()).Address
	name := "selection.zip"
	if len(in.FolderIDs) == 1 && len(in.FileIDs) == 0 {
		if folder, err := s.drive.Folder(r.Context(), owner, in.FolderIDs[0]); err == nil {
			name = s.drive.ZipSelectionName([]string{folder.Name})
		}
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", contentDisposition("attachment", name))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if err := s.drive.WriteZipSelection(r.Context(), owner, in.FolderIDs, in.FileIDs, w); err != nil {
		// The archive has already started, so an error can only end the stream;
		// the client reports a truncated download.
		s.driveLogError(r, err)
		return
	}
}

func (s *Server) driveLogError(r *http.Request, err error) {
	// Keep the response from pretending a failed stream succeeded. The logger
	// is in Server.log; a nil logger is not possible after New.
	if s.log != nil {
		s.log.Warn("drive stream failed", "path", r.URL.Path, "error", err)
	}
}

func (s *Server) handleGetCraftSettings(w http.ResponseWriter, r *http.Request) {
	app := strings.TrimSpace(chi.URLParam(r, "app"))
	raw, err := s.drive.CraftSettings(r.Context(), Principal(r.Context()).Address, app)
	if err != nil {
		s.writeFileError(w, err)
		return
	}
	if raw == nil {
		raw = []byte("{}")
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

func (s *Server) handleSetCraftSettings(w http.ResponseWriter, r *http.Request) {
	app := strings.TrimSpace(chi.URLParam(r, "app"))
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var in map[string]json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		s.writeError(w, http.StatusBadRequest, "malformed settings")
		return
	}
	raw, err := json.Marshal(in)
	if err != nil {
		s.writeError(w, http.StatusBadRequest, "malformed settings")
		return
	}
	if err := s.drive.SetCraftSettings(r.Context(), Principal(r.Context()).Address, app, raw); err != nil {
		s.writeFileError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handlePublicFileLink(w http.ResponseWriter, r *http.Request) {
	file, data, err := s.drive.FileLinkData(r.Context(), chi.URLParam(r, "token"))
	if err != nil {
		s.writeFileError(w, err)
		return
	}
	serveDownload(w, file.MIME, file.Name, data)
}

// handleUploadMailAttachment stores one composer attachment in the drive's
// Mail attachments folder and returns the public file link the message will
// carry instead of the bytes.
func (s *Server) handleUploadMailAttachment(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, s.drive.MaxUploadBytes()+1<<20)
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		s.writeError(w, http.StatusBadRequest, "expected a multipart file upload")
		return
	}
	part, header, err := r.FormFile("file")
	if err != nil {
		s.writeError(w, http.StatusBadRequest, "a file field is required")
		return
	}
	defer part.Close()
	data, err := io.ReadAll(io.LimitReader(part, s.drive.MaxUploadBytes()+1))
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
	file, link, err := s.drive.UploadMailAttachment(r.Context(), Principal(r.Context()).Address,
		name, header.Header.Get("Content-Type"), data)
	if err != nil {
		s.writeFileError(w, err)
		return
	}
	s.writeJSON(w, http.StatusCreated, map[string]any{
		"file":  s.viewDriveFile(r, file),
		"url":   "/api/v1/public/file/" + link.Token,
		"token": link.Token,
	})
}
