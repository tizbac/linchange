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
          <a routerLink="/apps" class="text-sm font-medium text-brand-700 hover:underline" i18n="@@pollsList.back">← Apps</a>
          <h1 class="mt-1 text-2xl font-semibold tracking-tight text-slate-900" i18n="@@pollsList.title">Polls</h1>
          <p class="mt-1 text-sm text-slate-500" i18n="@@pollsList.subtitle">
            Organization polls with runs, single or multiple choice, and regular or anonymous voting.
          </p>
        </div>
        <a routerLink="/apps/polls/new" class="rounded-lg bg-brand-600 px-4 py-2 text-sm font-semibold text-white hover:bg-brand-700" i18n="@@pollsList.new">New poll</a>
      </header>

      @if (error()) { <p class="mt-4 rounded-lg bg-rose-50 px-3 py-2 text-sm text-rose-700">{{ error() }}</p> }

      <section class="mt-6">
        <h2 class="text-sm font-semibold uppercase tracking-wide text-slate-500" i18n="@@pollsList.yourPolls">Your polls</h2>
        @if (loading()) {
          <p class="mt-3 text-sm text-slate-500" i18n="@@pollsList.loading">Loading polls…</p>
        } @else if (own().length === 0) {
          <div class="mt-3 rounded-2xl border border-dashed border-slate-300 bg-white p-8 text-center">
            <p class="text-sm text-slate-500" i18n="@@pollsList.empty">No polls yet.</p>
            <a routerLink="/apps/polls/new" class="mt-3 inline-block text-sm font-medium text-brand-700 hover:underline" i18n="@@pollsList.create">Create a poll</a>
          </div>
        } @else {
          <div class="mt-3 grid gap-3">
            @for (p of own(); track p.id) {
              <article class="rounded-2xl border border-slate-200 bg-white p-4 shadow-sm">
                <div class="flex flex-wrap items-start justify-between gap-3">
                  <div class="min-w-0">
                    <h3 class="truncate text-base font-semibold text-slate-900">{{ p.title }}</h3>
                    <p class="mt-0.5 text-xs text-slate-500">
                      {{ runCount(p.runs.length) }} · {{ modeLabel(p) }} · {{ choiceLabel(p) }}
                    </p>
                    @if (p.shares && p.shares.length > 0) {
                      <p class="mt-1 text-xs text-slate-400" i18n="@@pollsList.sharedWith">Shared with {{ subjectCount(p.shares.length) }}</p>
                    }
                  </div>
                  <div class="flex flex-wrap gap-2">
                    <a [routerLink]="['/apps/polls', p.id]" class="rounded-lg border border-slate-300 px-3 py-1.5 text-xs font-medium text-slate-700 hover:bg-slate-50" i18n="@@pollsList.open" i18n="@@pollsList.openShared">Open</a>
                    <button type="button" (click)="remove(p)" class="rounded-lg border border-rose-200 px-3 py-1.5 text-xs font-medium text-rose-600 hover:bg-rose-50" i18n="@@pollsList.delete">Delete</button>
                  </div>
                </div>
              </article>
            }
          </div>
        }
      </section>

      <section class="mt-8">
        <h2 class="text-sm font-semibold uppercase tracking-wide text-slate-500" i18n="@@pollsList.sharedWithMe">Shared with me</h2>
        @if (!loading() && shared().length === 0) {
          <p class="mt-3 text-sm text-slate-500" i18n="@@pollsList.sharedEmpty">No polls shared with you yet.</p>
        } @else {
          <div class="mt-3 grid gap-3">
            @for (p of shared(); track p.id) {
              <article class="flex flex-wrap items-center justify-between gap-3 rounded-2xl border border-slate-200 bg-white p-4 shadow-sm">
                <div class="min-w-0">
                  <h3 class="truncate text-base font-semibold text-slate-900">{{ p.title }}</h3>
                  <p class="mt-0.5 text-xs text-slate-500">
                    <span i18n="@@pollsList.sharedBy">Shared by {{ p.owner }}</span> · {{ runCount(p.runs.length) }} · {{ modeLabel(p) }}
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

  protected runCount(n: number): string {
    return n === 1 ? $localize`:@@polls.oneRun:1 run` : $localize`:@@polls.nRuns:${n} runs`;
  }

  protected subjectCount(n: number): string {
    return n === 1 ? $localize`:@@polls.oneSubject:1 subject` : $localize`:@@polls.nSubjects:${n} subjects`;
  }

  protected modeLabel(p: Poll): string {
    return p.anonymous ? $localize`:@@polls.anonymous:Anonymous` : $localize`:@@polls.regular:Regular`;
  }

  protected choiceLabel(p: Poll): string {
    return p.allowMultiple
      ? $localize`:@@polls.multipleChoice:Multiple choice`
      : $localize`:@@polls.singleChoice:Single choice`;
  }

  protected async remove(p: Poll): Promise<void> {
    if (!confirm($localize`:@@pollsList.deleteConfirm:Delete poll "${p.title}"?`)) return;
    try {
      await this.api.delete(p.id);
      await this.load();
    } catch (err) {
      this.error.set(errorMessage(err));
    }
  }
}
