import { HttpClient, HttpErrorResponse } from '@angular/common/http';
import { Injectable, inject } from '@angular/core';
import { firstValueFrom } from 'rxjs';
import type { AiCoverage } from '../ai/ai.models';
import type { CraftApp } from './craft-apps';

export type { CraftApp } from './craft-apps';

const API = '/api/v1';

export interface DriveFolder {
  id: number;
  name: string;
  parent_id?: number | null;
  owner: string;
  level?: string;
  created_at: string;
  updated_at: string;
  // Set while the folder sits in the trash.
  trashed_at?: string;
  // True when the account has starred this folder.
  favorite?: boolean;
}

export interface DriveFile {
  id: number;
  folder_id: number;
  name: string;
  mime: string;
  size: number;
  created_at: string;
  updated_at: string;
  // The file's revision: the hex digest of its bytes. An editor carries it
  // back as If-Match on save, so a write whose revision has gone stale is
  // refused instead of overwriting somebody else's answer silently.
  sha256: string;
  // Set while the file sits in the trash.
  trashed_at?: string;
  download_url: string;
  craft_app?: CraftApp;
  craft_url?: string;
  // False when the optional linchange-craft package is not installed.
  craft_available?: boolean;
  // True for a .lingantt chart document editable in Gantt Charts.
  gantt_file?: boolean;
  // Set on a single-file lookup: whether the folder allows saving.
  can_write?: boolean;
  // True when the account has starred this file.
  favorite?: boolean;
}

export interface WritableFolder {
  id: number;
  name: string;
  path: string;
  owner: string;
}

// FileConflictError is the server's refusal of a conditional save: the file
// changed since the editor read it, so the save would have overwritten an
// answer the user never saw. The editor offers the user the choice — save
// under another name (the default), overwrite, or discard — and `current` is
// the stored file the choice is made against.
export class FileConflictError extends Error {
  constructor(readonly current: DriveFile) {
    super('the file changed while you were editing it');
    this.name = 'FileConflictError';
  }
}

export interface DriveQuota {
  used_bytes: number;
  limit_bytes: number;
}

// ShareResult is what a person-share returns: an internal address becomes a
// real grant (share), an external one becomes a mailed link (url).
export interface ShareResult {
  kind: 'user' | 'link';
  share?: DriveShare;
  url?: string;
  mailed?: boolean;
}

export interface DriveShare {
  id: number;
  subject_kind: 'user' | 'group' | 'link';
  subject?: string;
  group_id?: number;
  level: 'read' | 'write';
  url?: string;
}

export interface DriveView {
  folder: DriveFolder;
  breadcrumb: DriveFolder[];
  folders: DriveFolder[];
  files: DriveFile[];
  shares?: DriveShare[];
  // Folders other accounts opened to the signed-in user, and the user's
  // starred folders and files. They feed the Files side panel.
  shared?: DriveFolder[];
  favorite_folders?: DriveFolder[];
  favorite_files?: DriveFile[];
  level: 'read' | 'write';
  owner: string;
  quota?: DriveQuota;
  // The live file count in the folder, for infinite scroll.
  files_total?: number;
  // The index's coverage over the user's files, when the search ran with AI
  // search on: below full coverage the interface warns that the results may
  // not be complete.
  ai_coverage?: AiCoverage;
}

export interface DriveVersion {
  id: number;
  file_id: number;
  mime: string;
  size: number;
  created_at: string;
  download_url: string;
}

export interface DriveVersions {
  file: DriveFile;
  versions: DriveVersion[];
}

export interface DriveTrash {
  folders: DriveFolder[];
  files: DriveFile[];
  retain_days: number;
}

function pageQuery(offset: number, limit: number): string {
  if (offset === 0 && limit === 0) return '';
  const params = new URLSearchParams();
  if (offset > 0) params.set('offset', String(offset));
  if (limit > 0) params.set('limit', String(limit));
  const q = params.toString();
  return q ? `?${q}` : '';
}

// FilesApi is the document drive: the signed-in account's own folders and
// files, shares to organization members or groups, and public links. Reading
// and writing are both allowed on a folder the caller owns or was given a
// write share on; a read share can download but not change anything.
@Injectable({ providedIn: 'root' })
export class FilesApi {
  private readonly http = inject(HttpClient);

  home(offset = 0, limit = 200): Promise<DriveView> {
    return this.get(`/files/${pageQuery(offset, limit)}`);
  }

  browse(folderID: number): Promise<DriveView> {
    return this.get(`/files/folders/${folderID}${pageQuery(0, 0)}`);
  }

  // browsePage asks for one page of a folder's files; the UI starts with 200
  // and appends the next pages while scrolling.
  browsePage(folderID: number, offset: number, limit = 200): Promise<DriveView> {
    return this.get(`/files/folders/${folderID}${pageQuery(offset, limit)}`);
  }

  search(query: string, ai = false): Promise<DriveView> {
    const params = `?q=${encodeURIComponent(query)}${ai ? '&ai=1' : ''}`;
    return this.get(`/files/search${params}`);
  }

  // searchAI searches by meaning, and — with an image — by the picture
  // itself: the same vector space answers both, so a picture is found by
  // picture and by the words on it. The image rides as a multipart field
  // because a query string cannot carry one.
  searchAI(query: string, image?: File): Promise<DriveView> {
    const form = new FormData();
    form.set('query', query);
    if (image) form.set('image', image, image.name);
    return firstValueFrom(this.http.post<DriveView>(`${API}/files/search-ai`, form));
  }

  folderZip(folderID: number): Promise<Blob> {
    return firstValueFrom(
      this.http.get(`${API}/files/folders/${folderID}/zip`, { responseType: 'blob' }),
    );
  }

  createFolder(parentID: number, name: string): Promise<DriveFolder> {
    return this.post('/files/folders', { parent_id: parentID, name });
  }

  renameFolder(id: number, name: string): Promise<DriveFolder> {
    return this.patch(`/files/folders/${id}`, { name });
  }

  moveFolder(id: number, parentID: number): Promise<DriveFolder> {
    return this.patch(`/files/folders/${id}`, { parent_id: parentID });
  }

  deleteFolder(id: number): Promise<void> {
    return this.request('delete', `/files/folders/${id}`);
  }

  upload(folderID: number, file: File): Promise<DriveFile> {
    const form = new FormData();
    form.append('file', file, file.name);
    return firstValueFrom(
      this.http.post<DriveFile>(`${API}/files/folders/${folderID}/files`, form),
    );
  }

  download(fileID: number): Promise<Blob> {
    return firstValueFrom(
      this.http.get(`${API}/files/files/${fileID}/download`, { responseType: 'blob' }),
    );
  }

  // fileMeta answers with one file's current view — revision included — and
  // none of its bytes. An open editor polls it to notice that a clean
  // document changed on the server, so it can refresh silently instead of
  // colliding at save time.
  fileMeta(fileID: number): Promise<DriveFile> {
    return this.get(`/files/files/${fileID}`);
  }

  renameFile(id: number, name: string): Promise<DriveFile> {
    return this.patch(`/files/files/${id}`, { name });
  }

  moveFile(id: number, folderID: number): Promise<DriveFile> {
    return this.patch(`/files/files/${id}`, { folder_id: folderID });
  }

  // replace writes the file's new bytes. The expected revision — the sha256
  // the editor opened the file at — rides as If-Match: when the stored file
  // has moved on since, the server refuses with 412 and the editor is handed
  // the stored file to offer the user a choice. An absent expected revision
  // writes unconditionally, the old last-writer-wins behaviour.
  replace(id: number, data: Blob, expectedSha?: string): Promise<DriveFile> {
    const headers: Record<string, string> = {
      'Content-Type': data.type || 'application/octet-stream',
    };
    if (expectedSha) headers['If-Match'] = `"${expectedSha}"`;
    return firstValueFrom(
      this.http.put<DriveFile>(`${API}/files/files/${id}/content`, data, { headers }),
    ).catch((err: unknown) => {
      if (
        err instanceof HttpErrorResponse &&
        err.status === 412 &&
        (err.error as { conflict?: boolean } | null)?.conflict === true
      ) {
        throw new FileConflictError((err.error as { current: DriveFile }).current);
      }
      throw err;
    });
  }

  deleteFile(id: number): Promise<void> {
    return this.request('delete', `/files/files/${id}`);
  }

  shares(folderID: number): Promise<{ shares: DriveShare[] }> {
    return this.get(`/files/folders/${folderID}/shares`);
  }

  // getSort returns the column this folder was last sorted by (empty when the
  // user never sorted it); the server applies it when listing the folder.
  getSort(folderID: number): Promise<{ key: string; dir: string }> {
    return this.get(`/files/folders/${folderID}/sort`);
  }

  // setSort remembers the sort for this folder; the server re-lists ordered by it.
  setSort(folderID: number, key: string, dir: string): Promise<void> {
    return this.put(`/files/folders/${folderID}/sort`, { key, dir });
  }

  shareUser(folderID: number, address: string, level: 'read' | 'write'): Promise<ShareResult> {
    return this.post(`/files/folders/${folderID}/shares`, {
      subject_kind: 'user',
      subject_address: address,
      level,
    });
  }

  shareGroup(folderID: number, groupID: number, level: 'read' | 'write'): Promise<DriveShare> {
    return this.post(`/files/folders/${folderID}/shares`, {
      subject_kind: 'group',
      subject_group_id: groupID,
      level,
    });
  }

  createLink(folderID: number): Promise<DriveShare> {
    return this.post(`/files/folders/${folderID}/link`, {});
  }

  removeShare(folderID: number, shareID: number): Promise<void> {
    return this.request('delete', `/files/folders/${folderID}/shares/${shareID}`);
  }

  favoriteFolder(folderID: number, favorite: boolean): Promise<void> {
    return favorite
      ? this.put(`/files/folders/${folderID}/favorite`)
      : this.request('delete', `/files/folders/${folderID}/favorite`);
  }

  // craftLink gives a short-lived URL a craft app without a host bridge
  // (SolidCraft) can fetch directly with ?open=<url>.
  craftLink(fileID: number): Promise<{ url: string }> {
    return this.post(`/files/files/${fileID}/craft-link`, {});
  }

  // streamLink gives a short-lived URL a <video> element can stream and seek
  // through. Media elements cannot send the SPA's bearer token, so playback
  // rides on this capability URL instead of a downloaded blob.
  streamLink(fileID: number): Promise<{ url: string }> {
    return this.post(`/files/files/${fileID}/stream-link`, {});
  }

  // duplicate makes a copy of a file in the same folder, named "… (copy)".
  duplicate(fileID: number): Promise<DriveFile> {
    return this.post(`/files/files/${fileID}/duplicate`, {});
  }

  // webdavToken issues a short-lived, read-only WebDAV capability scoped to
  // the folder of a drive file. Craft editors use it to load referenced files.
  webdavToken(fileID: number): Promise<{ url: string; token: string }> {
    return firstValueFrom(
      this.http.post<{ url: string; token: string }>(`${API}/files/files/${fileID}/webdav-token`, {}),
    );
  }

  craftAvailable(app: string): Promise<{ available: boolean; url: string }> {
    return this.get(`/files/craft/${encodeURIComponent(app)}/available`);
  }

  writableFolders(): Promise<{ folders: WritableFolder[] }> {
    return this.get('/files/writable-folders');
  }

  getFile(id: number): Promise<DriveFile> {
    return this.get(`/files/files/${id}`);
  }

  template(path: string): Promise<Blob> {
    return firstValueFrom(this.http.get(path, { responseType: 'blob' }));
  }

  favoriteFile(fileID: number, favorite: boolean): Promise<void> {
    return favorite
      ? this.put(`/files/files/${fileID}/favorite`)
      : this.request('delete', `/files/files/${fileID}/favorite`);
  }

  // --- trash ---------------------------------------------------------------

  trash(): Promise<DriveTrash> {
    return this.get('/files/trash');
  }

  restoreFolder(id: number): Promise<DriveFolder> {
    return this.post(`/files/trash/folders/${id}/restore`, {});
  }

  restoreFile(id: number): Promise<DriveFile> {
    return this.post(`/files/trash/files/${id}/restore`, {});
  }

  purgeFolder(id: number): Promise<void> {
    return this.request('delete', `/files/trash/folders/${id}`);
  }

  purgeFile(id: number): Promise<void> {
    return this.request('delete', `/files/trash/files/${id}`);
  }

  // --- versions ------------------------------------------------------------

  fileVersions(id: number): Promise<DriveVersions> {
    return this.get(`/files/files/${id}/versions`);
  }

  restoreVersion(fileID: number, versionID: number): Promise<DriveFile> {
    return this.post(`/files/files/${fileID}/versions/${versionID}/restore`, {});
  }

  // blob downloads a path that the server returns in a URL field, keeping the
  // bearer token on the request through the auth interceptor.
  blob(path: string): Promise<Blob> {
    return firstValueFrom(this.http.get(path, { responseType: 'blob' }));
  }

  // --- public file links and selected ZIPs ---------------------------------

  fileLink(id: number): Promise<{ url: string; token: string; file_id: number }> {
    return this.post(`/files/files/${id}/link`, {});
  }

  zipSelection(folderIDs: number[], fileIDs: number[]): Promise<Blob> {
    return firstValueFrom(
      this.http.post(`${API}/files/zip`, { folder_ids: folderIDs, file_ids: fileIDs }, {
        responseType: 'blob',
      }),
    );
  }

  // uploadMailAttachment stores one attachment in the drive's Mail attachments
  // folder and returns its public file link. The composer uses it when the
  // total attachment size crosses the configured threshold.
  uploadMailAttachment(file: File): Promise<{ file: DriveFile; url: string; token: string }> {
    const form = new FormData();
    form.append('file', file, file.name);
    return firstValueFrom(
      this.http.post<{ file: DriveFile; url: string; token: string }>(
        `${API}/files/mail-attachments`, form,
      ),
    );
  }

  // --- craft settings ------------------------------------------------------

  craftSettings(app: string): Promise<Record<string, unknown>> {
    return this.get(`/files/craft-settings/${encodeURIComponent(app)}`);
  }

  saveCraftSettings(app: string, settings: Record<string, unknown>): Promise<void> {
    return firstValueFrom(
      this.http.put<void>(`${API}/files/craft-settings/${encodeURIComponent(app)}`, settings),
    );
  }

  private get<T>(path: string): Promise<T> {
    return firstValueFrom(this.http.get<T>(`${API}${path}`));
  }

  private post<T>(path: string, body: unknown): Promise<T> {
    return firstValueFrom(this.http.post<T>(`${API}${path}`, body));
  }

  private patch<T>(path: string, body: unknown): Promise<T> {
    return firstValueFrom(this.http.patch<T>(`${API}${path}`, body));
  }

  private put(path: string, body?: unknown): Promise<void> {
    return firstValueFrom(this.http.put<void>(`${API}${path}`, body ?? {}));
  }

  private request(method: 'delete', path: string): Promise<void> {
    return firstValueFrom(this.http.request<void>(method, `${API}${path}`));
  }
}
