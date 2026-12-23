import { ChangeDetectionStrategy, Component, OnInit, inject, signal } from '@angular/core';
import { RouterLink } from '@angular/router';
import { FormsApi, FormDefinition } from '../core/forms/forms-api';
import { errorMessage } from '../core/http-error';

@Component({
  selector: 'app-forms-list',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [RouterLink],
  template: `
    <main class="mx-auto max-w-6xl px-4 py-8 sm:px-6">
      <header class="flex flex-wrap items-center justify-between gap-3">
        <div>
          <a routerLink="/apps" class="text-sm font-medium text-brand-700 hover:underline" i18n="@@formsList.back">← Apps</a>
          <h1 class="mt-1 text-2xl font-semibold tracking-tight text-slate-900" i18n="@@formsList.title">Forms</h1>
          <p class="mt-1 text-sm text-slate-500" i18n="@@formsList.subtitle">
            Build a form, share it locally or by public link, and collect every answer in a
            CSV or XLSX file in Files.
          </p>
        </div>
        <a
          routerLink="/apps/forms/new"
          class="rounded-lg bg-brand-600 px-4 py-2 text-sm font-semibold text-white hover:bg-brand-700"
        >
          <span i18n="@@formsList.new">New form</span>
        </a>
      </header>

      @if (error()) {
        <p class="mt-4 rounded-lg bg-rose-50 px-3 py-2 text-sm text-rose-700">{{ error() }}</p>
      }

      <section class="mt-6">
        <h2 class="text-sm font-semibold uppercase tracking-wide text-slate-500" i18n="@@formsList.yourForms">Your forms</h2>
        @if (loading()) {
          <p class="mt-3 text-sm text-slate-500" i18n="@@formsList.loading">Loading forms…</p>
        } @else if (own().length === 0) {
          <div class="mt-3 rounded-2xl border border-dashed border-slate-300 bg-white p-8 text-center">
            <p class="text-sm text-slate-500" i18n="@@formsList.empty">No forms yet. Create one to start collecting answers.</p>
            <a routerLink="/apps/forms/new" class="mt-3 inline-block text-sm font-medium text-brand-700 hover:underline">
              <span i18n="@@formsList.createFirst">Create your first form</span>
            </a>
          </div>
        } @else {
          <div class="mt-3 grid gap-3">
            @for (f of own(); track f.id) {
              <article class="min-w-0 rounded-2xl border border-slate-200 bg-white p-4 shadow-sm">
                <div class="flex flex-wrap items-start justify-between gap-3">
                  <div class="min-w-0">
                    <h3 class="truncate text-base font-semibold text-slate-900">{{ f.title }}</h3>
                    <p class="mt-0.5 break-words text-xs text-slate-500">
                      {{ fieldCount(f.fields.length) }} ·
                      {{ responseCount(f.submissionCount ?? 0) }} ·
                      {{ (f.format ?? 'xlsx').toUpperCase() }} · {{ f.outputName }}
                    </p>
                  </div>
                  <div class="flex flex-wrap items-center gap-2">
                    <a
                      [routerLink]="['/apps/forms', f.id]"
                      class="rounded-lg border border-slate-300 px-3 py-1.5 text-xs font-medium text-slate-700 hover:bg-slate-50"
                    >
                      <span i18n="@@formsList.edit">Edit</span>
                    </a>
                    <a
                      [routerLink]="['/apps/forms', f.id, 'fill']"
                      class="rounded-lg border border-slate-300 px-3 py-1.5 text-xs font-medium text-slate-700 hover:bg-slate-50"
                    >
                      <span i18n="@@formsList.open">Open</span>
                    </a>
                    <a
                      routerLink="/files"
                      class="rounded-lg border border-slate-300 px-3 py-1.5 text-xs font-medium text-slate-700 hover:bg-slate-50"
                    >
                      <span i18n="@@formsList.outputFile">Output file</span>
                    </a>
                    <button
                      type="button"
                      (click)="remove(f)"
                      class="rounded-lg border border-rose-200 px-3 py-1.5 text-xs font-medium text-rose-600 hover:bg-rose-50"
                    >
                      <span i18n="@@formsList.delete">Delete</span>
                    </button>
                  </div>
                </div>
                @if (f.publicEnabled && f.publicUrl) {
                  <div class="mt-3 flex flex-wrap items-center gap-2 rounded-lg bg-slate-50 px-3 py-2">
                    <span class="text-xs font-medium text-slate-500" i18n="@@formsList.publicLink">Public link</span>
                    <code class="min-w-0 flex-1 truncate text-xs text-slate-700">{{ f.publicUrl }}</code>
                    <button
                      type="button"
                      (click)="copy(f.publicUrl)"
                      class="rounded border border-slate-300 bg-white px-2 py-1 text-xs font-medium text-slate-700 hover:bg-slate-50"
                    >
                      {{ copied() === f.publicUrl ? copiedLabel() : copyLabel() }}
                    </button>
                    <a [href]="f.publicUrl" target="_blank" rel="noopener" class="text-xs font-medium text-brand-700 hover:underline" i18n="@@formsList.openPublic">
                      Open
                    </a>
                  </div>
                }
              </article>
            }
          </div>
        }
      </section>

      <section class="mt-8">
        <h2 class="text-sm font-semibold uppercase tracking-wide text-slate-500" i18n="@@formsList.sharedWithMe">Shared with me</h2>
        @if (!loading() && shared().length === 0) {
          <p class="mt-3 text-sm text-slate-500" i18n="@@formsList.sharedEmpty">No forms have been shared with you yet.</p>
        } @else {
          <div class="mt-3 grid gap-3">
            @for (f of shared(); track f.id) {
              <article class="flex flex-wrap items-center justify-between gap-3 rounded-2xl border border-slate-200 bg-white p-4 shadow-sm">
                <div class="min-w-0">
                  <h3 class="truncate text-base font-semibold text-slate-900">{{ f.title }}</h3>
                  <p class="mt-0.5 text-xs text-slate-500">
                    <span i18n="@@formsList.sharedBy">Shared by {{ f.owner }}</span> · {{ fieldCount(f.fields.length) }}
                  </p>
                </div>
                <div class="flex flex-wrap items-center gap-2">
                  <span class="rounded-full bg-slate-100 px-2 py-0.5 text-[11px] font-medium uppercase text-slate-600">
                    {{ accessLabel(f.accessLevel) }}
                  </span>
                  <a
                    [routerLink]="['/apps/forms', f.id, 'fill']"
                    class="rounded-lg bg-brand-600 px-3 py-1.5 text-xs font-semibold text-white hover:bg-brand-700"
                  >
                    <span i18n="@@formsList.fillOut">Fill out</span>
                  </a>
                  @if (f.canEdit) {
                    <a
                      [routerLink]="['/apps/forms', f.id]"
                      class="rounded-lg border border-slate-300 px-3 py-1.5 text-xs font-medium text-slate-700 hover:bg-slate-50"
                    >
                      <span i18n="@@formsList.editShared">Edit</span>
                    </a>
                  }
                </div>
              </article>
            }
          </div>
        }
      </section>
    </main>
  `,
})
export class FormsListComponent implements OnInit {
  private readonly api = inject(FormsApi);
  protected readonly own = signal<FormDefinition[]>([]);
  protected readonly shared = signal<FormDefinition[]>([]);
  protected readonly loading = signal(true);
  protected readonly error = signal('');
  protected readonly copied = signal('');

  ngOnInit(): void {
    void this.load();
  }

  private async load(): Promise<void> {
    this.loading.set(true);
    this.error.set('');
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

  protected async remove(f: FormDefinition): Promise<void> {
    if (!confirm($localize`:@@formsList.deleteConfirm:Delete "${f.title}" and its submissions? The output file in Files stays.`)) return;
    try {
      await this.api.delete(f.id);
      await this.load();
    } catch (err) {
      this.error.set(errorMessage(err));
    }
  }

  protected fieldCount(n: number): string {
    return n === 1
      ? $localize`:@@forms.oneField:1 field`
      : $localize`:@@forms.nFields:${n} fields`;
  }

  protected responseCount(n: number): string {
    return n === 1
      ? $localize`:@@forms.oneResponse:1 response`
      : $localize`:@@forms.nResponses:${n} responses`;
  }

  protected accessLabel(level?: string): string {
    switch (level) {
      case 'owner': return $localize`:@@forms.accessOwner:Owner`;
      case 'manage': return $localize`:@@forms.accessManage:Manage`;
      case 'edit': return $localize`:@@forms.accessEdit:Edit`;
      default: return $localize`:@@forms.accessFill:Fill`;
    }
  }

  protected copyLabel(): string { return $localize`:@@formsList.copy:Copy`; }
  protected copiedLabel(): string { return $localize`:@@formsList.copied:Copied`; }

  protected async copy(text: string): Promise<void> {
    try {
      await navigator.clipboard.writeText(text);
      this.copied.set(text);
      setTimeout(() => this.copied.set(''), 1500);
    } catch {
      // ignore clipboard refusal
    }
  }
}
