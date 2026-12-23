// Package webdavfiles exposes a linchange drive over WebDAV (RFC 4918).
//
// A client authenticates with an application password (or its account
// password when the deployment allows it) over HTTP Basic, exactly like the
// CalDAV and CardDAV services. The paths are the caller's own drive:
//
//	/webdav/                          the drive root
//	/webdav/notes/                    a folder
//	/webdav/notes/plan.docx           a file

package webdavfiles

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path"
	"strings"

	"github.com/emersion/go-webdav"

	"github.com/linchange/linchange/internal/auth/mailauth"
	"github.com/linchange/linchange/internal/auth/policy"
	"github.com/linchange/linchange/internal/files"
	"github.com/linchange/linchange/internal/store"
)

type principalKey struct{}

// rootFolderKey scopes a capability-token request to the document's folder.
type rootFolderKey struct{}

// Server is the WebDAV drive service.
type Server struct {
	prefix string
	files  *files.Service
	auth   *mailauth.Verifier
	fs     *fileSystem
}

// NewServer builds the service.
func NewServer(prefix string, svc *files.Service, auth *mailauth.Verifier) *Server {
	if prefix == "" {
		prefix = "/webdav"
	}
	if !strings.HasPrefix(prefix, "/") {
		prefix = "/" + prefix
	}
	prefix = strings.TrimSuffix(prefix, "/")
	return &Server{
		prefix: prefix,
		files:  svc,
		auth:   auth,
		fs:     &fileSystem{svc: svc},
	}
}

// Handler returns the WebDAV handler. OPTIONS is answered before the login,
// because a client must be able to discover whether a drive is here; every
// other method is authenticated.
//
// The handler is deliberately not wrapped in http.StripPrefix: the library
// writes PROPFIND hrefs from the request path, and desktop clients require
// them to start at the DAV root ("/webdav/..."). The FileSystem below strips
// the mount itself, so it still sees drive paths rooted at "/".
func (s *Server) Handler() http.Handler {
	handler := &webdav.Handler{FileSystem: prefixed{s.prefix, s.fs}}
	// PROPFIND is answered here so collections carry an ETag too; go-webdav only
	// publishes one for files, and desktop clients watch the folder ETag to know
	// when to re-read a directory.
	combined := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "PROPFIND" {
			s.fs.propfind(w, r, s.prefix)
			return
		}
		handler.ServeHTTP(w, r)
	})
	authed := s.authenticate(headAsExistence(combined))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodOptions {
			w.Header().Set("DAV", "1, 2")
			w.Header().Set("Allow", "OPTIONS, GET, HEAD, PUT, DELETE, PROPFIND, MKCOL, MOVE, COPY")
			w.WriteHeader(http.StatusOK)
			return
		}
		authed.ServeHTTP(w, r)
	})
}

// prefixed strips the mount prefix from WebDAV paths before the drive
// FileSystem reads them. The handler keeps the full paths so the hrefs it
// writes name the public URL, as the desktop client expects.
type prefixed struct {
	prefix string
	fs     webdav.FileSystem
}

// public is the inverse of strip: FileInfo paths become hrefs, and the
// desktop client requires them to name the public DAV root.
func (p prefixed) public(name string) string {
	if name == "" || name == "/" {
		return p.prefix + "/"
	}
	return p.prefix + "/" + strings.TrimPrefix(name, "/")
}

func (p prefixed) strip(name string) string {
	if name == p.prefix || name == p.prefix+"/" {
		return "/"
	}
	if strings.HasPrefix(name, p.prefix+"/") {
		return strings.TrimPrefix(name, p.prefix)
	}
	return name
}

func (p prefixed) Open(ctx context.Context, name string) (io.ReadCloser, error) {
	return p.fs.Open(ctx, p.strip(name))
}

func (p prefixed) Stat(ctx context.Context, name string) (*webdav.FileInfo, error) {
	info, err := p.fs.Stat(ctx, p.strip(name))
	if err == nil && info != nil {
		info.Path = p.public(info.Path)
	}
	return info, err
}

func (p prefixed) ReadDir(ctx context.Context, name string, recursive bool) ([]webdav.FileInfo, error) {
	list, err := p.fs.ReadDir(ctx, p.strip(name), recursive)
	if err != nil {
		return list, err
	}
	for i := range list {
		list[i].Path = p.public(list[i].Path)
	}
	return list, nil
}

func (p prefixed) Create(ctx context.Context, name string, body io.ReadCloser, opts *webdav.CreateOptions) (*webdav.FileInfo, bool, error) {
	info, created, err := p.fs.Create(ctx, p.strip(name), body, opts)
	if err == nil && info != nil {
		info.Path = p.public(info.Path)
	}
	return info, created, err
}

func (p prefixed) RemoveAll(ctx context.Context, name string, opts *webdav.RemoveAllOptions) error {
	return p.fs.RemoveAll(ctx, p.strip(name), opts)
}

func (p prefixed) Mkdir(ctx context.Context, name string) error {
	return p.fs.Mkdir(ctx, p.strip(name))
}

func (p prefixed) Copy(ctx context.Context, name, dest string, options *webdav.CopyOptions) (bool, error) {
	return p.fs.Copy(ctx, p.strip(name), p.strip(dest), options)
}

func (p prefixed) Move(ctx context.Context, name, dest string, options *webdav.MoveOptions) (bool, error) {
	return p.fs.Move(ctx, p.strip(name), p.strip(dest), options)
}

// headAsExistence answers HEAD on a collection with 200. RFC 4918 only defines
// HEAD for resources, but desktop and mobile clients use HEAD on the drive root
// as an existence check, and linchange's WebDAV handler would answer 405. A
// PROPFIND at depth 0 is the same check without a body.
func headAsExistence(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodHead {
			next.ServeHTTP(w, r)
			return
		}
		probe := r.Clone(r.Context())
		probe.Method = "PROPFIND"
		probe.Body = http.NoBody
		probe.Header = r.Header.Clone()
		probe.Header.Del("Content-Type")
		probe.Header.Set("Depth", "0")
		recorder := httptest.NewRecorder()
		next.ServeHTTP(recorder, probe)
		if recorder.Code == http.StatusMultiStatus || recorder.Code == http.StatusOK || recorder.Code == http.StatusMethodNotAllowed {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(recorder.Code)
	})
}

// authenticate resolves the caller's identity from HTTP Basic credentials and
// puts it on the request context the FileSystem reads.
func (s *Server) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := strings.TrimSpace(r.Header.Get("X-Linchange-WebDAV-Token"))
		if token == "" {
			token = strings.TrimSpace(r.URL.Query().Get("token"))
		}
		if token != "" {
			owner, folderID, ok := s.files.ResolveCraftWebDAVToken(token)
			if !ok {
				w.Header().Set("WWW-Authenticate", `Bearer realm="linchange Drive"`)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			switch r.Method {
			case http.MethodGet, http.MethodHead, "PROPFIND":
			default:
				http.Error(w, "this WebDAV token is read-only", http.StatusForbidden)
				return
			}
			ctx := context.WithValue(r.Context(), principalKey{}, owner)
			ctx = context.WithValue(ctx, rootFolderKey{}, folderID)
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}
		if s.auth == nil {
			w.Header().Set("WWW-Authenticate", `Basic realm="linchange Drive", charset="UTF-8"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		login, password, ok := r.BasicAuth()
		if !ok {
			w.Header().Set("WWW-Authenticate", `Basic realm="linchange Drive", charset="UTF-8"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		who, err := s.auth.Authenticate(r.Context(), login, password, policy.ActionWebDAV)
		if err != nil || !who.Authenticated {
			w.Header().Set("WWW-Authenticate", `Basic realm="linchange Drive", charset="UTF-8"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		r = r.WithContext(context.WithValue(r.Context(), principalKey{}, who.Address))
		next.ServeHTTP(w, r)
	})
}

func caller(ctx context.Context) (string, error) {
	address, _ := ctx.Value(principalKey{}).(string)
	if address == "" {
		return "", errors.New("files: authentication required")
	}
	return address, nil
}

// ---------------------------------------------------------------------------
// FileSystem
// ---------------------------------------------------------------------------

// node is a resolved WebDAV path: exactly one of folder or file is set.
type node struct {
	folder *store.DriveFolder
	file   *store.DriveFile
}

type fileSystem struct {
	svc *files.Service
}

// resolve walks a cleaned absolute path from the caller's drive root. A
// missing leaf is ErrNotFound when lookup is required; for writing, the caller
// resolves the parent.
func (fs *fileSystem) resolve(ctx context.Context, owner, raw string) (node, error) {
	baseFolder, scoped := ctx.Value(rootFolderKey{}).(int64)
	start := func() (store.DriveFolder, error) {
		if scoped && baseFolder > 0 {
			return fs.svc.Folder(ctx, owner, baseFolder)
		}
		return fs.svc.Root(ctx, owner)
	}
	if raw == "" || raw == "/" {
		root, err := start()
		if err != nil {
			return node{}, err
		}
		return node{folder: &root}, nil
	}
	if !path.IsAbs(raw) {
		return node{}, webdav.NewHTTPError(http.StatusBadRequest, errors.New("path must be absolute"))
	}
	segments := strings.Split(strings.Trim(path.Clean(raw), "/"), "/")
	if len(segments) == 0 || segments[0] == "" {
		return node{}, webdav.NewHTTPError(http.StatusNotFound, errors.New("no such file"))
	}
	cur, err := start()
	if err != nil {
		return node{}, err
	}
	for i, seg := range segments {
		folder, err := fs.svc.FolderByName(ctx, cur.ID, seg)
		if err == nil {
			if i == len(segments)-1 {
				return node{folder: &folder}, nil
			}
			cur = folder
			continue
		}
		if !errors.Is(err, files.ErrNotFound) {
			return node{}, err
		}
		file, err := fs.svc.FileByName(ctx, cur.ID, seg)
		if err == nil && i == len(segments)-1 {
			return node{file: &file}, nil
		}
		if err != nil && !errors.Is(err, files.ErrNotFound) {
			return node{}, err
		}
		return node{}, webdav.NewHTTPError(http.StatusNotFound, errors.New("no such file"))
	}
	return node{folder: &cur}, nil
}

// parentOf resolves the parent folder of a path, creating nothing.
func (fs *fileSystem) parentOf(ctx context.Context, owner, raw string) (store.DriveFolder, string, error) {
	clean := path.Clean(raw)
	name := path.Base(clean)
	parent := path.Dir(clean)
	n, err := fs.resolve(ctx, owner, parent)
	if err != nil {
		return store.DriveFolder{}, "", err
	}
	if n.folder == nil {
		return store.DriveFolder{}, "", webdav.NewHTTPError(http.StatusConflict, errors.New("parent is not a folder"))
	}
	return *n.folder, name, nil
}

func (fs *fileSystem) Open(ctx context.Context, name string) (io.ReadCloser, error) {
	owner, err := caller(ctx)
	if err != nil {
		return nil, err
	}
	n, err := fs.resolve(ctx, owner, name)
	if err != nil {
		return nil, err
	}
	if n.file == nil {
		return nil, webdav.NewHTTPError(http.StatusMethodNotAllowed, errors.New("a folder cannot be read"))
	}
	file, data, err := fs.svc.Get(ctx, owner, n.file.ID)
	if err != nil {
		return nil, err
	}
	_ = file
	return &readCloser{Reader: bytes.NewReader(data)}, nil
}

type readCloser struct{ *bytes.Reader }

func (r *readCloser) Close() error { return nil }

// folderETag gives a collection a stable ETag. RFC 4918 only defines ETags
// for resources that can be updated as a whole, but desktop clients use the
// collection ETag to detect changes in the folder itself.
func folderETag(f store.DriveFolder) string {
	return fmt.Sprintf("folder-%d-%d", f.ID, f.UpdatedAt.UnixNano())
}

func (fs *fileSystem) Stat(ctx context.Context, name string) (*webdav.FileInfo, error) {
	owner, err := caller(ctx)
	if err != nil {
		return nil, err
	}
	n, err := fs.resolve(ctx, owner, name)
	if err != nil {
		return nil, err
	}
	if n.folder != nil {
		return &webdav.FileInfo{
			Path: path.Clean(name), ModTime: n.folder.UpdatedAt, IsDir: true,
			ETag: folderETag(*n.folder),
		}, nil
	}
	return &webdav.FileInfo{
		Path:     path.Clean(name),
		Size:     n.file.Size,
		ModTime:  n.file.UpdatedAt,
		MIMEType: n.file.MIME,
		ETag:     digestETag(n.file.BlobSHA256),
	}, nil
}

func (fs *fileSystem) ReadDir(ctx context.Context, name string, recursive bool) ([]webdav.FileInfo, error) {
	owner, err := caller(ctx)
	if err != nil {
		return nil, err
	}
	n, err := fs.resolve(ctx, owner, name)
	if err != nil {
		return nil, err
	}
	if n.folder == nil {
		return nil, webdav.NewHTTPError(http.StatusMethodNotAllowed, errors.New("not a folder"))
	}
	folders, list, err := fs.svc.List(ctx, n.folder.ID, recursive)
	if err != nil {
		return nil, err
	}
	out := make([]webdav.FileInfo, 0, len(folders)+len(list))
	base := strings.TrimSuffix(path.Clean(name), "/")
	for _, f := range folders {
		out = append(out, webdav.FileInfo{
			Path: base + "/" + f.Name + "/", ModTime: f.UpdatedAt, IsDir: true,
			ETag: folderETag(f),
		})
	}
	for _, f := range list {
		out = append(out, webdav.FileInfo{
			Path: base + "/" + f.Name, Size: f.Size, ModTime: f.UpdatedAt,
			MIMEType: f.MIME, ETag: digestETag(f.BlobSHA256),
		})
	}
	return out, nil
}

func digestETag(b []byte) string {
	return fmt.Sprintf("%x", b)
}

func (fs *fileSystem) Create(ctx context.Context, name string, body io.ReadCloser, opts *webdav.CreateOptions) (*webdav.FileInfo, bool, error) {
	owner, err := caller(ctx)
	if err != nil {
		return nil, false, err
	}
	defer body.Close()
	data, err := io.ReadAll(body)
	if err != nil {
		return nil, false, err
	}
	parent, leaf, err := fs.parentOf(ctx, owner, name)
	if err != nil {
		return nil, false, err
	}
	overwrite := true
	if opts != nil && opts.IfNoneMatch.IsSet() && opts.IfNoneMatch.IsWildcard() {
		overwrite = false
	}
	// If-Match is the standard conditional PUT: proceed only while the stored
	// file still carries the revision the client read. The digest is judged
	// again inside the save transaction, so the answer cannot go stale between
	// the check here and the write there.
	var expected []byte
	if opts != nil && opts.IfMatch.IsSet() {
		existing, gerr := fs.svc.LookupByName(ctx, parent.ID, leaf)
		if gerr != nil {
			return nil, false, webdav.NewHTTPError(http.StatusPreconditionFailed,
				errors.New("webdav: If-Match names a revision, and there is no file here to have one"))
		}
		if !opts.IfMatch.IsWildcard() {
			ok, merr := opts.IfMatch.MatchETag(digestETag(existing.BlobSHA256))
			if merr != nil {
				return nil, false, webdav.NewHTTPError(http.StatusBadRequest, merr)
			}
			if !ok {
				return nil, false, webdav.NewHTTPError(http.StatusPreconditionFailed,
					errors.New("webdav: the file has changed since it was read"))
			}
		}
		expected = existing.BlobSHA256
	}
	file, created, err := fs.svc.UploadPath(ctx, owner, parent.ID, leaf, data, overwrite, expected)
	if err != nil {
		return nil, false, createError(err)
	}
	return &webdav.FileInfo{
		Path: path.Clean(name), Size: file.Size, ModTime: file.UpdatedAt,
		MIMEType: file.MIME, ETag: digestETag(file.BlobSHA256),
	}, created, nil
}

// createError maps a files-service error onto the WebDAV status a client
// expects: a request the caller can fix is a 400, a clash with If-None-Match
// or a stale If-Match is a 412. Answering either with 500 tells a syncing
// client the server broke when the request was the problem.
func createError(err error) error {
	switch {
	case errors.Is(err, files.ErrInvalid):
		return webdav.NewHTTPError(http.StatusBadRequest, err)
	case errors.Is(err, files.ErrPrecondition), errors.Is(err, files.ErrConflict):
		return webdav.NewHTTPError(http.StatusPreconditionFailed, err)
	default:
		return err
	}
}

func (fs *fileSystem) RemoveAll(ctx context.Context, name string, opts *webdav.RemoveAllOptions) error {
	owner, err := caller(ctx)
	if err != nil {
		return err
	}
	n, err := fs.resolve(ctx, owner, name)
	if err != nil {
		return err
	}
	if n.folder != nil {
		if n.folder.ParentID == nil {
			return webdav.NewHTTPError(http.StatusForbidden, errors.New("the drive root cannot be deleted"))
		}
		return fs.svc.DeleteFolder(ctx, owner, n.folder.ID)
	}
	return fs.svc.Delete(ctx, owner, n.file.ID)
}

func (fs *fileSystem) Mkdir(ctx context.Context, name string) error {
	owner, err := caller(ctx)
	if err != nil {
		return err
	}
	parent, leaf, err := fs.parentOf(ctx, owner, name)
	if err != nil {
		return err
	}
	if _, err := fs.svc.Mkdir(ctx, owner, parent.ID, leaf); err != nil {
		if errors.Is(err, files.ErrConflict) {
			return webdav.NewHTTPError(http.StatusMethodNotAllowed, err)
		}
		return err
	}
	return nil
}

func (fs *fileSystem) Copy(ctx context.Context, name, dest string, opts *webdav.CopyOptions) (bool, error) {
	owner, err := caller(ctx)
	if err != nil {
		return false, err
	}
	src, err := fs.resolve(ctx, owner, name)
	if err != nil {
		return false, err
	}
	destParent, destName, err := fs.parentOf(ctx, owner, dest)
	if err != nil {
		return false, err
	}
	if src.file != nil {
		file, data, err := fs.svc.Get(ctx, owner, src.file.ID)
		if err != nil {
			return false, err
		}
		if _, _, err := fs.svc.UploadPath(ctx, owner, destParent.ID, destName, data, false, nil); err != nil {
			return false, err
		}
		_ = file
		return true, nil
	}
	return fs.copyTree(ctx, owner, src.folder.ID, destParent.ID, destName)
}

// copyTree copies a folder and every descendant into destParentID/name. An
// existing destination folder is copied into rather than refused, which is what
// COPY onto an existing collection means.
func (fs *fileSystem) copyTree(ctx context.Context, owner string, folderID, destParentID int64, name string) (bool, error) {
	dest, err := fs.svc.FolderByName(ctx, destParentID, name)
	if err != nil && !errors.Is(err, files.ErrNotFound) {
		return false, err
	}
	if err != nil {
		dest, err = fs.svc.Mkdir(ctx, owner, destParentID, name)
		if err != nil {
			return false, err
		}
	}
	folders, list, err := fs.svc.List(ctx, folderID, false)
	if err != nil {
		return false, err
	}
	for _, child := range folders {
		if _, err := fs.copyTree(ctx, owner, child.ID, dest.ID, child.Name); err != nil {
			return false, err
		}
	}
	for _, f := range list {
		_, data, err := fs.svc.Get(ctx, owner, f.ID)
		if err != nil {
			return false, err
		}
		if _, _, err := fs.svc.UploadPath(ctx, owner, dest.ID, f.Name, data, false, nil); err != nil {
			return false, err
		}
	}
	return true, nil
}

func (fs *fileSystem) Move(ctx context.Context, name, dest string, opts *webdav.MoveOptions) (bool, error) {
	owner, err := caller(ctx)
	if err != nil {
		return false, err
	}
	src, err := fs.resolve(ctx, owner, name)
	if err != nil {
		return false, err
	}
	destParent, destName, err := fs.parentOf(ctx, owner, dest)
	if err != nil {
		return false, err
	}
	if src.file != nil {
		_, err := fs.svc.UpdateFile(ctx, owner, src.file.ID, destName, &destParent.ID)
		if err != nil {
			return false, err
		}
		return false, nil
	}
	if src.folder.ParentID == nil {
		return false, webdav.NewHTTPError(http.StatusForbidden, errors.New("the drive root cannot be moved"))
	}
	if _, err := fs.svc.UpdateFolder(ctx, owner, src.folder.ID, destName, &destParent.ID); err != nil {
		return false, err
	}
	return false, nil
}

// Ensure the FileSystem interface is implemented.
var _ webdav.FileSystem = (*fileSystem)(nil)

// propfind writes a multi-status body for one resource and, unless Depth is 0,
// its children. Every entry carries an ETag, including collections, so desktop
// clients can track a folder by its ETag instead of by name.
func (fs *fileSystem) propfind(w http.ResponseWriter, r *http.Request, prefix string) {
	ctx := r.Context()
	owner, err := caller(ctx)
	if err != nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	name := strings.TrimPrefix(r.URL.Path, prefix)
	if name == "" {
		name = "/"
	}
	depth := strings.ToLower(strings.TrimSpace(r.Header.Get("Depth")))
	if depth == "" {
		depth = "infinity"
	}
	root, err := fs.resolve(ctx, owner, name)
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}

	type info = webdav.FileInfo
	infos := []info{}
	if root.folder != nil {
		infos = append(infos, info{Path: path.Clean(name), ModTime: root.folder.UpdatedAt, IsDir: true, ETag: folderETag(*root.folder)})
	} else {
		infos = append(infos, info{Path: path.Clean(name), Size: root.file.Size, ModTime: root.file.UpdatedAt, MIMEType: root.file.MIME, ETag: digestETag(root.file.BlobSHA256)})
	}
	if depth != "0" && root.folder != nil {
		folders, files, err := fs.svc.List(ctx, root.folder.ID, depth == "infinity")
		if err == nil {
			base := strings.TrimSuffix(path.Clean(name), "/")
			for _, f := range folders {
				infos = append(infos, info{Path: base + "/" + f.Name + "/", ModTime: f.UpdatedAt, IsDir: true, ETag: folderETag(f)})
			}
			for _, f := range files {
				infos = append(infos, info{Path: base + "/" + f.Name, Size: f.Size, ModTime: f.UpdatedAt, MIMEType: f.MIME, ETag: digestETag(f.BlobSHA256)})
			}
		}
	}

	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="utf-8"?><multistatus xmlns="DAV:">`)
	for _, fi := range infos {
		href := davHref(prefix, fi.Path)
		// A collection href must end in a slash: desktop clients match the
		// self-href of a listing against the path they requested, which they
		// send with a trailing slash.
		if fi.IsDir && !strings.HasSuffix(href, "/") {
			href += "/"
		}
		b.WriteString("<response><href>")
		b.WriteString(href)
		b.WriteString("</href><propstat><prop>")
		if fi.IsDir {
			b.WriteString("<resourcetype><collection/></resourcetype>")
		} else {
			b.WriteString("<resourcetype/>")
			fmt.Fprintf(&b, "<getcontentlength>%d</getcontentlength>", fi.Size)
			if fi.MIMEType != "" {
				b.WriteString("<getcontenttype>")
				b.WriteString(xmlEscape(fi.MIMEType))
				b.WriteString("</getcontenttype>")
			}
		}
		if !fi.ModTime.IsZero() {
			b.WriteString("<getlastmodified>")
			b.WriteString(fi.ModTime.UTC().Format(http.TimeFormat))
			b.WriteString("</getlastmodified>")
		}
		if fi.ETag != "" {
			b.WriteString("<getetag>\"")
			b.WriteString(xmlEscape(fi.ETag))
			b.WriteString("\"</getetag>")
		}
		b.WriteString("</prop><status>HTTP/1.1 200 OK</status></propstat></response>")
	}
	b.WriteString("</multistatus>")

	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.WriteHeader(http.StatusMultiStatus)
	_, _ = w.Write([]byte(b.String()))
}

// davHref writes a collection or file href with each path segment percent
// encoded, the way a WebDAV client expects: a literal space in "/webdav/Mail
// attachments/" would not match the request the client sends back.
func davHref(prefix, path string) string {
	segments := strings.Split(strings.Trim(path, "/"), "/")
	encoded := make([]string, 0, len(segments))
	for _, seg := range segments {
		if seg == "" {
			continue
		}
		encoded = append(encoded, url.PathEscape(seg))
	}
	return prefix + "/" + strings.Join(encoded, "/")
}

func xmlEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "\"", "&quot;").Replace(s)
}
