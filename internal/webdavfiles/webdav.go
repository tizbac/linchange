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
func (s *Server) Handler() http.Handler {
	inner := http.StripPrefix(s.prefix, &webdav.Handler{FileSystem: s.fs})
	authed := s.authenticate(inner)
	rewriteDest := func(r *http.Request) {
		// Destination carries the public path, but the FileSystem works on
		// paths below the mount. Rewrite the prefix away before the library
		// reads it, or a MOVE would look for a folder named "webdav".
		raw := r.Header.Get("Destination")
		if raw == "" || (r.Method != "MOVE" && r.Method != "COPY") {
			return
		}
		u, err := url.Parse(raw)
		if err != nil || !strings.HasPrefix(u.Path, s.prefix) {
			return
		}
		u.Path = strings.TrimPrefix(u.Path, s.prefix)
		r.Header.Set("Destination", u.String())
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodOptions {
			w.Header().Set("DAV", "1, 2")
			w.Header().Set("Allow", "OPTIONS, GET, HEAD, PUT, DELETE, PROPFIND, MKCOL, MOVE, COPY")
			w.WriteHeader(http.StatusOK)
			return
		}
		rewriteDest(r)
		authed.ServeHTTP(w, r)
	})
}

// authenticate resolves the caller's identity from HTTP Basic credentials and
// puts it on the request context the FileSystem reads.
func (s *Server) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
	if raw == "" || raw == "/" {
		root, err := fs.svc.Root(ctx, owner)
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
	root, err := fs.svc.Root(ctx, owner)
	if err != nil {
		return node{}, err
	}
	cur := root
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
	file, created, err := fs.svc.UploadPath(ctx, owner, parent.ID, leaf, data, overwrite)
	if err != nil {
		return nil, false, err
	}
	return &webdav.FileInfo{
		Path: path.Clean(name), Size: file.Size, ModTime: file.UpdatedAt,
		MIMEType: file.MIME, ETag: digestETag(file.BlobSHA256),
	}, created, nil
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
		if _, _, err := fs.svc.UploadPath(ctx, owner, destParent.ID, destName, data, false); err != nil {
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
		if _, _, err := fs.svc.UploadPath(ctx, owner, dest.ID, f.Name, data, false); err != nil {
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
