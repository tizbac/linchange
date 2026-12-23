import { HttpClient } from '@angular/common/http';
import { Injectable, inject } from '@angular/core';
import { firstValueFrom } from 'rxjs';

const API = '/api/v1';

export interface PollOption {
  id: number;
  label: string;
  position: number;
  votes: number;
}

export interface PollRun {
  id: number;
  pollId: number;
  title: string;
  options: PollOption[];
  voted: boolean;
  myVotes?: number[];
  totalVotes: number;
  createdAt: string;
}

export interface PollShare {
  id: number;
  subjectKind: 'user' | 'group';
  address?: string;
  groupId?: number;
  groupName?: string;
}

export interface Poll {
  id: number;
  owner: string;
  workgroupId: number;
  title: string;
  description: string;
  anonymous: boolean;
  allowMultiple: boolean;
  maxChoices: number;
  createdAt: string;
  updatedAt: string;
  accessLevel: 'owner' | 'shared';
  shares?: PollShare[];
  runs: PollRun[];
}

export interface RunInput {
  title: string;
  options: string[];
}

export interface CreatePollInput {
  title: string;
  description: string;
  anonymous: boolean;
  allowMultiple: boolean;
  maxChoices: number;
  runs: RunInput[];
}

export interface UpdatePollInput {
  title: string;
  description: string;
  anonymous?: boolean;
  allowMultiple?: boolean;
  maxChoices?: number;
}

@Injectable({ providedIn: 'root' })
export class PollsApi {
  private readonly http = inject(HttpClient);

  list(): Promise<{ own: Poll[]; shared: Poll[] }> {
    return this.getPath('/polls/');
  }

  get(id: number): Promise<Poll> {
    return this.getPath(`/polls/${id}`);
  }

  create(body: CreatePollInput): Promise<Poll> {
    return this.post('/polls/', body);
  }

  update(id: number, body: UpdatePollInput): Promise<Poll> {
    return firstValueFrom(this.http.put<Poll>(`${API}/polls/${id}`, body));
  }

  delete(id: number): Promise<void> {
    return firstValueFrom(this.http.delete<void>(`${API}/polls/${id}`));
  }

  addRun(id: number, body: RunInput): Promise<Poll> {
    return this.post(`/polls/${id}/runs`, body);
  }

  deleteRun(id: number, runID: number): Promise<Poll> {
    return firstValueFrom(this.http.delete<Poll>(`${API}/polls/${id}/runs/${runID}`));
  }

  addShare(
    id: number,
    body: { subjectKind: 'user' | 'group'; address?: string; groupId?: number },
  ): Promise<Poll> {
    return this.post(`/polls/${id}/shares`, body);
  }

  removeShare(id: number, shareID: number): Promise<Poll> {
    return firstValueFrom(this.http.delete<Poll>(`${API}/polls/${id}/shares/${shareID}`));
  }

  vote(id: number, runID: number, optionIds: number[]): Promise<Poll> {
    return this.post(`/polls/${id}/runs/${runID}/vote`, { optionIds });
  }

  private getPath<T>(path: string): Promise<T> {
    return firstValueFrom(this.http.get<T>(`${API}${path}`));
  }

  private post<T>(path: string, body: unknown): Promise<T> {
    return firstValueFrom(this.http.post<T>(`${API}${path}`, body));
  }
}
