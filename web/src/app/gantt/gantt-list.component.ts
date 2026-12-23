import { ChangeDetectionStrategy, Component, OnInit, inject, signal } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { Router, RouterLink } from '@angular/router';
import { GanttApi, GanttChart } from '../core/gantt/gantt-api';
import { errorMessage } from '../core/http-error';

@Component({
  selector: 'app-gantt-list',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [RouterLink, FormsModule],
  template: `
    <main class="mx-auto max-w-5xl px-4 py-8 sm:px-6">
      <header class="flex flex-wrap items-center justify-between gap-3">
        <div>
          <a routerLink="/apps" class="text-sm font-medium text-brand-700 hover:underline" i18n="@@ganttList.back">← Apps</a>
          <h1 class="mt-1 text-2xl font-semibold tracking-tight text-slate-900" i18n="@@ganttList.title">Gantt Charts</h1>
          <p class="mt-1 text-sm text-slate-500" i18n="@@ganttList.subtitle">
            Interactive project timelines with organization sharing and conflict-safe saves.
          </p>
        </div>
      </header>

      @if (error()) { <p class="mt-4 rounded-lg bg-rose-50 px-3 py-2 text-sm text-rose-700">{{ error() }}</p> }

      <section class="mt-5 rounded-2xl border border-slate-200 bg-white p-4 shadow-sm">
        <form class="flex flex-wrap items-end gap-2" (ngSubmit)="create()">
          <label class="block min-w-60 flex-1 text-xs font-medium text-slate-500">
            <span i18n="@@ganttList.newName">New chart name</span>
            <input type="text" [value]="newName()" (input)="newName.set($any($event.target).value)" placeholder="Project plan" i18n-placeholder="@@ganttList.newNamePlaceholder" class="mt-1 block w-full rounded-lg border border-slate-300 px-3 py-2 text-sm" />
          </label>
          <button type="submit" [disabled]="busy() || !newName().trim()" class="rounded-lg bg-brand-600 px-4 py-2 text-sm font-semibold text-white hover:bg-brand-700 disabled:opacity-40" i18n="@@ganttList.create">Create chart</button>
        </form>
      </section>

      <section class="mt-6">
        <h2 class="text-sm font-semibold uppercase tracking-wide text-slate-500" i18n="@@ganttList.yourCharts">Your charts</h2>
        @if (loading()) {
          <p class="mt-3 text-sm text-slate-500" i18n="@@ganttList.loading">Loading charts…</p>
        } @else if (own().length === 0) {
          <p class="mt-3 text-sm text-slate-500" i18n="@@ganttList.empty">No charts yet. Create one above.</p>
        } @else {
          <div class="mt-3 grid gap-3">
            @for (c of own(); track c.id) {
              <article class="flex flex-wrap items-center justify-between gap-3 rounded-2xl border border-slate-200 bg-white p-4 shadow-sm">
                <div class="min-w-0">
                  <h3 class="truncate text-base font-semibold text-slate-900">{{ c.name }}</h3>
                  <p class="mt-0.5 text-xs text-slate-500">
                    <span i18n="@@ganttList.updated">Updated {{ when(c.updatedAt) }}</span> · rev {{ c.revision }}
                    @if (c.shares && c.shares.length > 0) { · <span i18n="@@ganttList.sharedCount">shared with {{ c.shares.length }}</span> }
                  </p>
                </div>
                <div class="flex gap-2">
                  <a [routerLink]="['/apps/gantt', c.id]" class="rounded-lg border border-slate-300 px-3 py-1.5 text-xs font-medium text-slate-700 hover:bg-slate-50" i18n="@@ganttList.open" i18n="@@ganttList.openShared">Open</a>
                  <button type="button" (click)="remove(c)" class="rounded-lg border border-rose-200 px-3 py-1.5 text-xs font-medium text-rose-600 hover:bg-rose-50" i18n="@@ganttList.delete">Delete</button>
                </div>
              </article>
            }
          </div>
        }
      </section>

      <section class="mt-8">
        <h2 class="text-sm font-semibold uppercase tracking-wide text-slate-500" i18n="@@ganttList.sharedWithMe">Shared with me</h2>
        @if (!loading() && shared().length === 0) {
          <p class="mt-3 text-sm text-slate-500" i18n="@@ganttList.sharedEmpty">No charts shared with you yet.</p>
        } @else {
          <div class="mt-3 grid gap-3">
            @for (c of shared(); track c.id) {
              <article class="flex flex-wrap items-center justify-between gap-3 rounded-2xl border border-slate-200 bg-white p-4 shadow-sm">
                <div class="min-w-0">
                  <h3 class="truncate text-base font-semibold text-slate-900">{{ c.name }}</h3>
                  <p class="mt-0.5 text-xs text-slate-500"><span i18n="@@ganttList.sharedBy">Shared by {{ c.owner }}</span> · {{ accessLabel(c.canWrite) }}</p>
                </div>
                <a [routerLink]="['/apps/gantt', c.id]" class="rounded-lg bg-brand-600 px-3 py-1.5 text-xs font-semibold text-white hover:bg-brand-700">Open</a>
              </article>
            }
          </div>
        }
      </section>
    </main>
  `,
})
export class GanttListComponent implements OnInit {
  private readonly api = inject(GanttApi);
  private readonly router = inject(Router);
  protected readonly own = signal<GanttChart[]>([]);
  protected readonly shared = signal<GanttChart[]>([]);
  protected readonly loading = signal(true);
  protected readonly busy = signal(false);
  protected readonly error = signal('');
  protected readonly newName = signal('');

  ngOnInit(): void { void this.load(); }

  private async load(): Promise<void> {
    try {
      const res = await this.api.list();
      this.own.set(res.own ?? []);
      this.shared.set(res.shared ?? []);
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

  protected accessLabel(canWrite: boolean): string {
    return canWrite ? $localize`:@@gantt.accessEdit:edit` : $localize`:@@gantt.accessView:view only`;
  }

  protected async create(): Promise<void> {
    if (this.busy() || !this.newName().trim()) return;
    this.busy.set(true);
    this.error.set('');
    try {
      const chart = await this.api.create(this.newName().trim(), { data: [], links: [] });
      await this.router.navigate(['/apps/gantt', chart.id]);
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  protected async remove(c: GanttChart): Promise<void> {
    if (!confirm($localize`:@@ganttList.deleteConfirm:Delete chart "${c.name}"?`)) return;
    try {
      await this.api.delete(c.id);
      await this.load();
    } catch (err) {
      this.error.set(errorMessage(err));
    }
  }
}
