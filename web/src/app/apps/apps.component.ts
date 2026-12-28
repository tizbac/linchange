import { ChangeDetectionStrategy, Component, OnInit, inject, signal } from '@angular/core';
import { RouterLink } from '@angular/router';
import { CRAFT_APPS } from '../core/files/craft-apps';
import { FilesApi } from '../core/files/files-api';

@Component({
  selector: 'app-apps',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [RouterLink],
  template: `
    <main class="mx-auto max-w-5xl px-4 py-8 sm:px-6">
      <header>
        <h1 class="text-2xl font-semibold tracking-tight text-slate-900" i18n="@@apps.title">Apps</h1>
        <p class="mt-1 text-sm text-slate-500" i18n="@@apps.subtitle">
          Extra tools that work with your mail, files and organization.
        </p>
      </header>

      <!-- One unified list: the built-in tools and the craft editors share the
           same card grid, so "Apps" is the single place everything lives. -->
      <div class="mt-6 grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
        <a
          routerLink="/apps/chat"
          class="group rounded-2xl border border-slate-200 bg-white p-5 shadow-sm transition hover:border-brand-300 hover:shadow-md"
          data-testid="chat-app"
        >
          <div class="flex h-11 w-11 items-center justify-center rounded-xl bg-brand-50 text-brand-700">
            <svg viewBox="0 0 24 24" class="h-6 w-6" fill="none" stroke="currentColor" stroke-width="1.8">
              <path d="M21 11.5a8.38 8.38 0 0 1-.9 3.8 8.5 8.5 0 0 1-7.6 4.7 8.38 8.38 0 0 1-3.8-.9L3 21l1.9-5.7a8.38 8.38 0 0 1-.9-3.8 8.5 8.5 0 0 1 4.7-7.6 8.38 8.38 0 0 1 3.8-.9h.5a8.48 8.48 0 0 1 8 8v.5z" />
            </svg>
          </div>
          <h2 class="mt-4 text-base font-semibold text-slate-900 group-hover:text-brand-700" i18n="@@apps.chat">Chat</h2>
          <p class="mt-1 text-sm text-slate-500" i18n="@@apps.chatDesc">
            Organization messaging and rooms over XMPP, with full history and attachments.
          </p>
        </a>

        <a
          routerLink="/apps/forms"
          class="group rounded-2xl border border-slate-200 bg-white p-5 shadow-sm transition hover:border-brand-300 hover:shadow-md"
        >
          <div class="flex h-11 w-11 items-center justify-center rounded-xl bg-brand-50 text-brand-700">
            <svg viewBox="0 0 24 24" class="h-6 w-6" fill="none" stroke="currentColor" stroke-width="1.8">
              <path d="M7 3h10a2 2 0 0 1 2 2v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2Z" />
              <path d="M9 8h6M9 12h6M9 16h3" />
            </svg>
          </div>
          <h2 class="mt-4 text-base font-semibold text-slate-900 group-hover:text-brand-700" i18n="@@apps.forms">Forms</h2>
          <p class="mt-1 text-sm text-slate-500" i18n="@@apps.formsDesc">
            Build shareable forms with rich text and write every answer into a spreadsheet in Files.
          </p>
        </a>

        <a
          routerLink="/apps/polls"
          class="group rounded-2xl border border-slate-200 bg-white p-5 shadow-sm transition hover:border-brand-300 hover:shadow-md"
        >
          <div class="flex h-11 w-11 items-center justify-center rounded-xl bg-emerald-50 text-emerald-700">
            <svg viewBox="0 0 24 24" class="h-6 w-6" fill="none" stroke="currentColor" stroke-width="1.8">
              <path d="M4 19V5M4 19h16" />
              <rect x="7" y="11" width="3" height="5" rx="0.5" />
              <rect x="12" y="7" width="3" height="9" rx="0.5" />
              <rect x="17" y="4" width="3" height="12" rx="0.5" />
            </svg>
          </div>
          <h2 class="mt-4 text-base font-semibold text-slate-900 group-hover:text-brand-700" i18n="@@apps.polls">Polls</h2>
          <p class="mt-1 text-sm text-slate-500" i18n="@@apps.pollsDesc">
            Run organization polls with multiple runs, single or multiple choice, and anonymous voting.
          </p>
        </a>

        <a
          routerLink="/apps/gantt"
          class="group rounded-2xl border border-slate-200 bg-white p-5 shadow-sm transition hover:border-brand-300 hover:shadow-md"
        >
          <div class="flex h-11 w-11 items-center justify-center rounded-xl bg-violet-50 text-violet-700">
            <svg viewBox="0 0 24 24" class="h-6 w-6" fill="none" stroke="currentColor" stroke-width="1.8">
              <path d="M4 6h8M7 11h10M5 16h11" />
              <path d="M4 3v18" />
            </svg>
          </div>
          <h2 class="mt-4 text-base font-semibold text-slate-900 group-hover:text-brand-700" i18n="@@apps.gantt">Gantt Charts</h2>
          <p class="mt-1 text-sm text-slate-500" i18n="@@apps.ganttDesc">
            Interactive project timelines with organization sharing and conflict-safe saves.
          </p>
        </a>

        @for (c of craftApps; track c.app) {
          <a
            [routerLink]="['/apps/craft', c.app]"
            class="group rounded-2xl border border-slate-200 bg-white p-5 shadow-sm transition hover:border-brand-300 hover:shadow-md"
            [class.opacity-60]="availability()[c.app] === false"
            [attr.data-testid]="'craft-app-' + c.app"
          >
            <div class="flex h-11 w-11 items-center justify-center rounded-xl bg-slate-100 text-2xl" aria-hidden="true">{{ c.icon }}</div>
            <h2 class="mt-4 text-base font-semibold text-slate-900 group-hover:text-brand-700">{{ c.name }}</h2>
            <p class="mt-1 text-sm text-slate-500">
              @if (availability()[c.app] === false) { <span i18n="@@apps.notInstalled">Not installed</span> } @else { <span i18n="@@apps.craftCreate">Create and save a new document</span> }
            </p>
          </a>
        }
      </div>
    </main>
  `,
})
export class AppsComponent implements OnInit {
  private readonly files = inject(FilesApi);
  protected readonly craftApps = CRAFT_APPS;
  protected readonly availability = signal<Record<string, boolean>>({});

  ngOnInit(): void {
    for (const c of CRAFT_APPS) {
      void this.files
        .craftAvailable(c.app)
        .then((res) => this.availability.update((m) => ({ ...m, [c.app]: res.available })))
        .catch(() => this.availability.update((m) => ({ ...m, [c.app]: false })));
    }
  }
}
