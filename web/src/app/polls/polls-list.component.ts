import { ChangeDetectionStrategy, Component, OnInit, inject, signal } from '@angular/core';
import { RouterLink } from '@angular/router';
import { Poll, PollsApi } from '../core/polls/polls-api';
import { errorMessage } from '../core/http-error';

@Component({
  selector: 'app-polls-list',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [RouterLink],
  template: `
    <main class="mx-auto max-w-5xl px-4 py-8 sm:px-6">
      <header class="flex flex-wrap items-center justify-between gap-3">
        <div>
          <a routerLink="/apps" class="text-sm font-medium text-brand-700 hover:underline">← Apps</a>
          <h1 class="mt-1 text-2xl font-semibold tracking-tight text-slate-900">Polls</h1>
          <p class="mt-1 text-sm text-slate-500">
            Organization polls with runs, single or multiple choice, and regular or anonymous voting.
          </p>
        </div>
        <a routerLink="/apps/polls/new" class="rounded-lg bg-brand-600 px-4 py-2 text-sm font-semibold text-white hover:bg-brand-700">New poll</a>
      </header>

      @if (error()) { <p class="mt-4 rounded-lg bg-rose-50 px-3 py-2 text-sm text-rose-700">{{ error() }}</p> }

      <section class="mt-6">
        <h2 class="text-sm font-semibold uppercase tracking-wide text-slate-500">Your polls</h2>
        @if (loading()) {
          <p class="mt-3 text-sm text-slate-500">Loading polls…</p>
        } @else if (own().length === 0) {
          <div class="mt-3 rounded-2xl border border-dashed border-slate-300 bg-white p-8 text-center">
            <p class="text-sm text-slate-500">No polls yet.</p>
            <a routerLink="/apps/polls/new" class="mt-3 inline-block text-sm font-medium text-brand-700 hover:underline">Create a poll</a>
          </div>
        } @else {
          <div class="mt-3 grid gap-3">
            @for (p of own(); track p.id) {
              <article class="rounded-2xl border border-slate-200 bg-white p-4 shadow-sm">
                <div class="flex flex-wrap items-start justify-between gap-3">
                  <div class="min-w-0">
                    <h3 class="truncate text-base font-semibold text-slate-900">{{ p.title }}</h3>
                    <p class="mt-0.5 text-xs text-slate-500">
                      {{ p.runs.length }} run{{ p.runs.length === 1 ? '' : 's' }} ·
                      {{ p.anonymous ? 'Anonymous' : 'Regular' }} ·
                      {{ p.allowMultiple ? 'Multiple choice' : 'Single choice' }}
                    </p>
                    @if (p.shares && p.shares.length > 0) {
                      <p class="mt-1 text-xs text-slate-400">Shared with {{ p.shares.length }} subject{{ p.shares.length === 1 ? '' : 's' }}</p>
                    }
                  </div>
                  <div class="flex flex-wrap gap-2">
                    <a [routerLink]="['/apps/polls', p.id]" class="rounded-lg border border-slate-300 px-3 py-1.5 text-xs font-medium text-slate-700 hover:bg-slate-50">Open</a>
                    <button type="button" (click)="remove(p)" class="rounded-lg border border-rose-200 px-3 py-1.5 text-xs font-medium text-rose-600 hover:bg-rose-50">Delete</button>
                  </div>
                </div>
              </article>
            }
          </div>
        }
      </section>

      <section class="mt-8">
        <h2 class="text-sm font-semibold uppercase tracking-wide text-slate-500">Shared with me</h2>
        @if (!loading() && shared().length === 0) {
          <p class="mt-3 text-sm text-slate-500">No polls shared with you yet.</p>
        } @else {
          <div class="mt-3 grid gap-3">
            @for (p of shared(); track p.id) {
              <article class="flex flex-wrap items-center justify-between gap-3 rounded-2xl border border-slate-200 bg-white p-4 shadow-sm">
                <div class="min-w-0">
                  <h3 class="truncate text-base font-semibold text-slate-900">{{ p.title }}</h3>
                  <p class="mt-0.5 text-xs text-slate-500">
                    Shared by {{ p.owner }} · {{ p.runs.length }} run{{ p.runs.length === 1 ? '' : 's' }} ·
                    {{ p.anonymous ? 'Anonymous' : 'Regular' }}
                  </p>
                </div>
                <a [routerLink]="['/apps/polls', p.id]" class="rounded-lg bg-brand-600 px-3 py-1.5 text-xs font-semibold text-white hover:bg-brand-700">Open</a>
              </article>
            }
          </div>
        }
      </section>
    </main>
  `,
})
export class PollsListComponent implements OnInit {
  private readonly api = inject(PollsApi);
  protected readonly own = signal<Poll[]>([]);
  protected readonly shared = signal<Poll[]>([]);
  protected readonly loading = signal(true);
  protected readonly error = signal('');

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

  protected async remove(p: Poll): Promise<void> {
    if (!confirm(`Delete poll "${p.title}"?`)) return;
    try {
      await this.api.delete(p.id);
      await this.load();
    } catch (err) {
      this.error.set(errorMessage(err));
    }
  }
}
