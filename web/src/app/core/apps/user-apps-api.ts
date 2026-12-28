import { HttpClient } from '@angular/common/http';
import { Injectable, inject } from '@angular/core';
import { firstValueFrom } from 'rxjs';

const API = '/api/v1';

// UserApp is one administrator-added Apps screen entry: a name, a URL and an
// icon, shown as a card beside the built-in tools.
export interface UserApp {
  id: number;
  scope: 'global' | 'org';
  domain: string;
  name: string;
  url: string;
  icon: string;
  created_by: string;
  position: number;
}

@Injectable({ providedIn: 'root' })
export class UserAppsApi {
  private readonly http = inject(HttpClient);

  list(): Promise<{ apps: UserApp[] }> {
    return firstValueFrom(this.http.get<{ apps: UserApp[] }>(`${API}/user-apps`));
  }

  create(app: { scope: string; domain?: string; name: string; url: string; icon?: string }): Promise<UserApp> {
    return firstValueFrom(this.http.post<UserApp>(`${API}/user-apps`, app));
  }

  remove(id: number): Promise<void> {
    return firstValueFrom(this.http.delete<void>(`${API}/user-apps/${id}`));
  }
}