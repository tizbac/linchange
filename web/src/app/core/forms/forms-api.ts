import { HttpClient } from '@angular/common/http';
import { Injectable, inject } from '@angular/core';
import { firstValueFrom } from 'rxjs';

const API = '/api/v1';

export type FieldType =
  | 'short_text'
  | 'long_text'
  | 'email'
  | 'phone'
  | 'url'
  | 'number'
  | 'date'
  | 'time'
  | 'datetime'
  | 'checkbox'
  | 'radio'
  | 'checkboxes'
  | 'select'
  | 'rating'
  | 'scale'
  | 'section';

export interface FormCondition {
  fieldId: number;
  operator: 'checked' | 'unchecked' | 'equals' | 'not_equals' | 'includes' | 'not_includes';
  value?: string;
}

export const FIELD_TYPES: { value: FieldType; label: string }[] = [
  { value: 'short_text', label: $localize`:@@fieldType.shortText:Short answer` },
  { value: 'long_text', label: $localize`:@@fieldType.longText:Paragraph` },
  { value: 'email', label: $localize`:@@fieldType.email:Email address` },
  { value: 'phone', label: $localize`:@@fieldType.phone:Phone number` },
  { value: 'url', label: $localize`:@@fieldType.url:Website address` },
  { value: 'number', label: $localize`:@@fieldType.number:Number` },
  { value: 'date', label: $localize`:@@fieldType.date:Date` },
  { value: 'time', label: $localize`:@@fieldType.time:Time` },
  { value: 'datetime', label: $localize`:@@fieldType.datetime:Date and time` },
  { value: 'checkbox', label: $localize`:@@fieldType.checkbox:Checkbox` },
  { value: 'radio', label: $localize`:@@fieldType.radio:Multiple choice` },
  { value: 'checkboxes', label: $localize`:@@fieldType.checkboxes:Checkboxes` },
  { value: 'select', label: $localize`:@@fieldType.select:Dropdown` },
  { value: 'rating', label: $localize`:@@fieldType.rating:Rating` },
  { value: 'scale', label: $localize`:@@fieldType.scale:Linear scale` },
  { value: 'section', label: $localize`:@@fieldType.section:Section` },
];

export interface FormField {
  id: number;
  name: string;
  type: FieldType;
  required: boolean;
  placeholder: string;
  helpText: string;
  options: string[];
  settings: Record<string, unknown>;
  condition?: FormCondition;
  position: number;
}

export interface FormFieldInput {
  id?: number;
  name: string;
  type: FieldType;
  required: boolean;
  placeholder?: string;
  helpText?: string;
  options?: string[];
  settings?: Record<string, unknown>;
  condition?: FormCondition;
}

export interface FormShare {
  id: number;
  subjectKind: 'user' | 'group';
  address?: string;
  groupId?: number;
  groupName?: string;
  level: 'fill' | 'edit' | 'manage';
}

export interface FormDefinition {
  id: number;
  publicToken?: string;
  owner?: string;
  title: string;
  description: string;
  targetFolderId?: number;
  outputFileId?: number;
  outputName?: string;
  format?: string;
  publicEnabled?: boolean;
  limitOnePerUser?: boolean;
  ipLimit?: number;
  fields: FormField[];
  shares?: FormShare[];
  submissionCount?: number;
  publicUrl?: string;
  outputFileUrl?: string;
  accessLevel?: string;
  canEdit?: boolean;
  canManage?: boolean;
}

export interface PublicForm {
  id: number;
  title: string;
  description: string;
  fields: FormField[];
  captchaRequired: boolean;
}

export interface FolderChoice {
  id: number;
  name: string;
  path: string;
  owner: string;
}

export interface CaptchaChallenge {
  token: string;
  image: string;
  expires_at: string;
}

export interface CreateFormInput {
  title: string;
  description: string;
  targetFolderId: number;
  outputName: string;
  format: 'csv' | 'xlsx';
  publicEnabled: boolean;
  limitOnePerUser: boolean;
  ipLimit: number;
  fields: FormFieldInput[];
}

export interface UpdateFormInput {
  title: string;
  description: string;
  publicEnabled?: boolean;
  limitOnePerUser?: boolean;
  ipLimit?: number;
  fields: FormFieldInput[];
}

export interface FormSubmission {
  id: number;
  submittedBy: string;
  ip: string;
  data: Record<string, unknown>;
  createdAt: string;
}

@Injectable({ providedIn: 'root' })
export class FormsApi {
  private readonly http = inject(HttpClient);

  list(): Promise<{ own: FormDefinition[]; shared: FormDefinition[] }> {
    return this.getPath('/forms/');
  }

  get(id: number): Promise<FormDefinition> {
    return this.getPath(`/forms/${id}`);
  }

  folders(): Promise<{ folders: FolderChoice[] }> {
    return this.getPath('/forms/folders');
  }

  create(body: CreateFormInput): Promise<FormDefinition> {
    return this.post('/forms/', body);
  }

  update(id: number, body: UpdateFormInput): Promise<FormDefinition> {
    return this.put(`/forms/${id}`, body);
  }

  delete(id: number): Promise<void> {
    return firstValueFrom(this.http.delete<void>(`${API}/forms/${id}`));
  }

  addShare(
    id: number,
    body: { subjectKind: 'user' | 'group'; address?: string; groupId?: number; level: string },
  ): Promise<FormDefinition> {
    return this.post(`/forms/${id}/shares`, body);
  }

  removeShare(id: number, shareID: number): Promise<FormDefinition> {
    return firstValueFrom(
      this.http.delete<FormDefinition>(`${API}/forms/${id}/shares/${shareID}`),
    );
  }

  submissions(id: number): Promise<{ submissions: FormSubmission[] }> {
    return this.getPath(`/forms/${id}/submissions`);
  }

  submitAuth(id: number, answers: Record<string, unknown>): Promise<{ ok: boolean }> {
    return this.post(`/forms/${id}/submit`, { answers });
  }

  publicForm(token: string): Promise<PublicForm> {
    return firstValueFrom(
      this.http.get<PublicForm>(`${API}/forms/public/${encodeURIComponent(token)}`),
    );
  }

  publicCaptcha(token: string): Promise<CaptchaChallenge> {
    return firstValueFrom(
      this.http.get<CaptchaChallenge>(
        `${API}/forms/public/${encodeURIComponent(token)}/captcha`,
      ),
    );
  }

  submitPublic(
    token: string,
    answers: Record<string, unknown>,
    captchaToken: string,
    captchaAnswer: string,
  ): Promise<{ ok: boolean }> {
    return firstValueFrom(
      this.http.post<{ ok: boolean }>(
        `${API}/forms/public/${encodeURIComponent(token)}/submit`,
        {
          answers,
          captcha_token: captchaToken,
          captcha_answer: captchaAnswer,
        },
      ),
    );
  }

  private getPath<T>(path: string): Promise<T> {
    return firstValueFrom(this.http.get<T>(`${API}${path}`));
  }

  private post<T>(path: string, body: unknown): Promise<T> {
    return firstValueFrom(this.http.post<T>(`${API}${path}`, body));
  }

  private put<T>(path: string, body: unknown): Promise<T> {
    return firstValueFrom(this.http.put<T>(`${API}${path}`, body));
  }
}
