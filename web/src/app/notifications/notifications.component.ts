import { ChangeDetectionStrategy, Component, OnInit, inject, signal } from '@angular/core';
import { Router } from '@angular/router';
import { AppNotification, NotificationsApi } from '../core/notifications/notifications-api';
import { errorMessage } from '../core/http-error';

@Component({
  selector: 'app-notifications',
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <main class="mx-auto max-w-3xl px-4 py-8 sm:px-6">
      <header class="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 class="text-2xl font-semibold tracking-tight text-slate-900" i18n="@@notifPage.title">Notifications</h1>
          <p class="mt-1 text-sm text-slate-500" i18n="@@notifPage.subtitle">New mail, poll invitations and other activity.</p>
        </div>
        <button
          type="button"
          (click)="markAllRead()"
          [disabled]="unread() === 0"
          class="rounded-lg border border-slate-300 px-3 py-1.5 text-sm font-medium text-slate-700 hover:bg-slate-50 disabled:opacity-40"
        i18n="@@notifPage.markAllRead"
        >Mark all read</button>
      </header>

      @if (error()) {
        <p class="mt-4 rounded-lg bg-rose-50 px-3 py-2 text-sm text-rose-700">{{ error() }}</p>
      }

      @if (loading()) {
        <p class="mt-4 text-sm text-slate-500" i18n="@@notifPage.loading">Loading notifications…</p>
      } @else if (items().length === 0) {
        <div class="mt-4 rounded-2xl border border-dashed border-slate-300 bg-white p-10 text-center">
          <p class="text-sm text-slate-500" i18n="@@notifPage.empty">You are all caught up.</p>
        </div>
      } @else {
        <ul class="mt-4 divide-y divide-slate-100 overflow-hidden rounded-2xl border border-slate-200 bg-white shadow-sm">
          @for (n of items(); track n.id) {
            <li class="flex items-start gap-3 px-4 py-3" [class.bg-brand-50/50]="!n.read">
              <span class="mt-1.5 h-2 w-2 shrink-0 rounded-full" [class.bg-brand-600]="!n.read" [class.bg-transparent]="n.read"></span>
              <button type="button" (click)="open(n)" class="min-w-0 flex-1 text-left">
                <span class="block truncate text-sm font-medium text-slate-900">{{ n.title }}</span>
                @if (n.body) { <span class="mt-0.5 block truncate text-xs text-slate-500">{{ n.body }}</span> }
                <span class="mt-1 block text-[11px] text-slate-400">{{ when(n.createdAt) }}</span>
              </button>
              <div class="flex shrink-0 items-center gap-2">
                @if (!n.read) {
                  <button type="button" (click)="markRead(n)" class="text-xs font-medium text-brand-700 hover:underline" i18n="@@notifPage.markRead">Mark read</button>
                }
                <button type="button" (click)="remove(n)" class="text-xs font-medium text-rose-600 hover:underline" i18n="@@notifPage.delete">Delete</button>
              </div>
            </li>
          }
        </ul>
      }
    </main>
  `,
})
export class NotificationsComponent implements OnInit {
  private readonly api = inject(NotificationsApi);
  private readonly router = inject(Router);
  protected readonly items = signal<AppNotification[]>([]);
  protected readonly unread = signal(0);
  protected readonly loading = signal(true);
  protected readonly error = signal('');

  ngOnInit(): void {
    void this.load();
  }

  private async load(): Promise<void> {
    try {
      const res = await this.api.list(100);
      this.items.set(res.notifications ?? []);
      this.unread.set(res.unread ?? 0);
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.loading.set(false);
    }
  }

  protected when(iso: string): string {
    const d = new Date(iso);
    return Number.isNaN(d.getTime()) ? iso : d.toLocaleString();
  }

  protected async open(n: AppNotification): Promise<void> {
    if (!n.read) await this.markRead(n);
    if (n.link) await this.router.navigateByUrl(n.link);
  }

  protected async markRead(n: AppNotification): Promise<void> {
    try {
      await this.api.markRead(n.id);
      this.items.update((list) => list.map((x) => x.id === n.id ? { ...x, read: true } : x));
      this.unread.update((u) => Math.max(0, u - 1));
    } catch (err) {
      this.error.set(errorMessage(err));
    }
  }

  protected async markAllRead(): Promise<void> {
    try {
      await this.api.markAllRead();
      this.items.update((list) => list.map((x) => ({ ...x, read: true })));
      this.unread.set(0);
    } catch (err) {
      this.error.set(errorMessage(err));
    }
  }

  protected async remove(n: AppNotification): Promise<void> {
    try {
      await this.api.remove(n.id);
      this.items.update((list) => list.filter((x) => x.id !== n.id));
      if (!n.read) this.unread.update((u) => Math.max(0, u - 1));
    } catch (err) {
      this.error.set(errorMessage(err));
    }
  }
}
