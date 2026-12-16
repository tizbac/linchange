import { HttpClient } from '@angular/common/http';
import { Injectable, inject } from '@angular/core';
import { firstValueFrom } from 'rxjs';

const API = '/api/v1';

export type CraftApp =
  | 'wordcraft'
  | 'gridcraft'
  | 'cadcraft'
  | 'deckcraft'
  | 'pdfcraft'
  | 'photocraft'
  | 'vectorcraft'
  | 'filmcraft'
  | 'lightcraft'
  | 'effectcraft'
  | 'designcraft'
  | 'figcraft'
  | 'texturecraft'
  | 'materialcraft'
  | 'soundcraft'
  | 'craft-anything'
  | 'solidcraft';

export interface DriveFolder {
  id: number;
  name: string;
  parent_id?: number | null;
  owner: string;
  level?: string;
  created_at: string;
  updated_at: string;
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
  download_url: string;
  craft_app?: CraftApp;
  craft_url?: string;
  // False when the optional linchange-craft package is not installed.
  craft_available?: boolean;
  // True when the account has starred this file.
  favorite?: boolean;
}

export interface DriveQuota {
  used_bytes: number;
  limit_bytes: number;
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
}

// FilesApi is the document drive: the signed-in account's own folders and
// files, shares to organization members or groups, and public links. Reading
// and writing are both allowed on a folder the caller owns or was given a
// write share on; a read share can download but not change anything.
@Injectable({ providedIn: 'root' })
export class FilesApi {
  private readonly http = inject(HttpClient);

  home(): Promise<DriveView> {
    return this.get('/files/');
  }

  browse(folderID: number): Promise<DriveView> {
    return this.get(`/files/folders/${folderID}`);
  }

  search(query: string): Promise<DriveView> {
    const params = `?q=${encodeURIComponent(query)}`;
    return this.get(`/files/search${params}`);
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

  renameFile(id: number, name: string): Promise<DriveFile> {
    return this.patch(`/files/files/${id}`, { name });
  }

  moveFile(id: number, folderID: number): Promise<DriveFile> {
    return this.patch(`/files/files/${id}`, { folder_id: folderID });
  }

  replace(id: number, data: Blob): Promise<DriveFile> {
    return firstValueFrom(
      this.http.put<DriveFile>(`${API}/files/files/${id}/content`, data, {
        headers: { 'Content-Type': data.type || 'application/octet-stream' },
      }),
    );
  }

  deleteFile(id: number): Promise<void> {
    return this.request('delete', `/files/files/${id}`);
  }

  shares(folderID: number): Promise<{ shares: DriveShare[] }> {
    return this.get(`/files/folders/${folderID}/shares`);
  }

  shareUser(folderID: number, address: string, level: 'read' | 'write'): Promise<DriveShare> {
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

  craftAvailable(app: string): Promise<{ available: boolean; url: string }> {
    return this.get(`/files/craft/${encodeURIComponent(app)}/available`);
  }

  template(path: string): Promise<Blob> {
    return firstValueFrom(this.http.get(path, { responseType: 'blob' }));
  }

  favoriteFile(fileID: number, favorite: boolean): Promise<void> {
    return favorite
      ? this.put(`/files/files/${fileID}/favorite`)
      : this.request('delete', `/files/files/${fileID}/favorite`);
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

  private put(path: string): Promise<void> {
    return firstValueFrom(this.http.put<void>(`${API}${path}`, {}));
  }

  private request(method: 'delete', path: string): Promise<void> {
    return firstValueFrom(this.http.request<void>(method, `${API}${path}`));
  }
}
