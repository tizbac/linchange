import { HttpClient, HttpErrorResponse, HttpHeaders } from '@angular/common/http';
import { Injectable, inject } from '@angular/core';
import { firstValueFrom } from 'rxjs';

const API = '/api/v1';

export interface GanttShare {
  id: number;
  subjectKind: 'user' | 'group';
  address?: string;
  groupId?: number;
  groupName?: string;
  level: 'read' | 'write';
}

export interface GanttChart {
  id: number;
  owner: string;
  name: string;
  data?: Record<string, unknown>;
  revision: number;
  createdAt: string;
  updatedAt: string;
  accessLevel: string;
  canWrite: boolean;
  shares?: GanttShare[];
}

export class GanttConflictError extends Error {
  constructor(readonly current: GanttChart) {
    super('the chart changed while you were editing it');
    this.name = 'GanttConflictError';
  }
}

@Injectable({ providedIn: 'root' })
export class GanttApi {
  private readonly http = inject(HttpClient);

  list(): Promise<{ own: GanttChart[]; shared: GanttChart[] }> {
    return this.getPath('/gantt/charts');
  }

  get(id: number): Promise<GanttChart> {
    return this.getPath(`/gantt/charts/${id}`);
  }

  create(name: string, data: Record<string, unknown>): Promise<GanttChart> {
    return firstValueFrom(this.http.post<GanttChart>(`${API}/gantt/charts`, { name, data }));
  }

  update(
    id: number,
    name: string,
    data: Record<string, unknown>,
    expectedRevision?: number,
  ): Promise<GanttChart> {
    const headers = new HttpHeaders();
    if (expectedRevision !== undefined) headers.set('If-Match', `"${expectedRevision}"`);
    return firstValueFrom(
      this.http.put<GanttChart>(`${API}/gantt/charts/${id}`, { name, data }, { headers }),
    ).catch((err: unknown) => {
      if (
        err instanceof HttpErrorResponse &&
        err.status === 412 &&
        (err.error as { conflict?: boolean } | null)?.conflict === true
      ) {
        throw new GanttConflictError((err.error as { current: GanttChart }).current);
      }
      throw err;
    });
  }

  delete(id: number): Promise<void> {
    return firstValueFrom(this.http.delete<void>(`${API}/gantt/charts/${id}`));
  }

  addShare(
    id: number,
    body: { subjectKind: 'user' | 'group'; address?: string; groupId?: number; level: 'read' | 'write' },
  ): Promise<GanttChart> {
    return firstValueFrom(this.http.post<GanttChart>(`${API}/gantt/charts/${id}/shares`, body));
  }

  removeShare(id: number, shareID: number): Promise<GanttChart> {
    return firstValueFrom(
      this.http.delete<GanttChart>(`${API}/gantt/charts/${id}/shares/${shareID}`),
    );
  }

  private getPath<T>(path: string): Promise<T> {
    return firstValueFrom(this.http.get<T>(`${API}${path}`));
  }
}
