import { HttpClient } from '@angular/common/http';
import { Injectable, inject } from '@angular/core';
import { firstValueFrom } from 'rxjs';

const API = '/api/v1';

export interface AppNotification {
  id: number;
  kind: string;
  title: string;
  body: string;
  link: string;
  read: boolean;
  readAt?: string;
  createdAt: string;
}

@Injectable({ providedIn: 'root' })
export class NotificationsApi {
  private readonly http = inject(HttpClient);

  list(limit = 50): Promise<{ notifications: AppNotification[]; unread: number }> {
    return firstValueFrom(
      this.http.get<{ notifications: AppNotification[]; unread: number }>(
        `${API}/notifications/?limit=${limit}`,
      ),
    );
  }

  markRead(id: number): Promise<void> {
    return firstValueFrom(this.http.post<void>(`${API}/notifications/${id}/read`, {}));
  }

  markAllRead(): Promise<void> {
    return firstValueFrom(this.http.post<void>(`${API}/notifications/read-all`, {}));
  }

  remove(id: number): Promise<void> {
    return firstValueFrom(this.http.delete<void>(`${API}/notifications/${id}`));
  }
}
