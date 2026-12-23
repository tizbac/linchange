import { NgTemplateOutlet } from '@angular/common';
import { ChangeDetectionStrategy, Component } from '@angular/core';
import { RouterLink } from '@angular/router';
import {
  CRAFT_APPS,
  DEV_TOOLS,
  GO_COMPONENTS,
  LICENSE_TEXTS,
  ThirdPartyComponent,
  WEB_COMPONENTS,
} from './third-party-notices';

interface Contributor {
  name: string;
  role: string;
}

@Component({
  selector: 'app-about',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [RouterLink, NgTemplateOutlet],
  template: `
    <main class="mx-auto max-w-5xl px-4 py-8 sm:px-6" data-testid="about-page">
      <a routerLink="/dashboard" class="text-sm font-medium text-brand-700 hover:underline" i18n="@@about.back">← Back</a>
      <header class="mt-2">
        <h1 class="text-2xl font-semibold tracking-tight text-slate-900" i18n="@@about.title">About linchange</h1>
        <p class="mt-1 max-w-3xl text-sm text-slate-500" i18n="@@about.subtitle">
          Self-hosted mail and groupware in one process, with its contributors,
          licence and third-party open-source notices.
        </p>
      </header>

      <section class="mt-5 rounded-2xl border border-slate-200 bg-white p-5 shadow-sm">
        <h2 class="text-base font-semibold text-slate-900">linchange</h2>
        <p class="mt-2 text-sm leading-relaxed text-slate-600" i18n="@@about.description">
          linchange is a self-hosted mail server, webmail, calendar, contacts,
          meetings, chat and document apps in one Go binary with PostgreSQL.
        </p>
        <dl class="mt-4 grid gap-3 text-sm sm:grid-cols-2">
          <div>
            <dt class="text-xs font-semibold uppercase tracking-wide text-slate-400" i18n="@@about.licenceLabel">Licence</dt>
            <dd class="mt-1 font-medium text-slate-800">AGPL-3.0-or-later</dd>
          </div>
          <div>
            <dt class="text-xs font-semibold uppercase tracking-wide text-slate-400" i18n="@@about.copyrightLabel">Copyright</dt>
            <dd class="mt-1 text-slate-700">Copyright (C) 2026 linchange contributors</dd>
          </div>
          <div class="sm:col-span-2">
            <dt class="text-xs font-semibold uppercase tracking-wide text-slate-400" i18n="@@about.sourceCodeLabel">Source code</dt>
            <dd class="mt-1">
              <a
                class="font-medium text-brand-700 hover:underline"
                href="https://github.com/tizbac/linchange"
                target="_blank"
                rel="noopener"
              >https://github.com/tizbac/linchange</a>
            </dd>
          </div>
        </dl>
        <div class="mt-4 rounded-xl border border-amber-200 bg-amber-50 p-4 text-sm text-amber-900">
          <p class="font-semibold" i18n="@@about.networkTitle">Network use and modified versions</p>
          <p class="mt-1 leading-relaxed" i18n="@@about.networkText">
            linchange is free software under the GNU Affero General Public License,
            version 3 or later. Section 13 of the AGPL requires anyone who runs a
            modified version as a network service to offer the users of that
            service the Corresponding Source code of their modifications.
          </p>
          <p class="mt-2">
            <a class="font-medium underline" [attr.href]="'#' + anchorId('AGPL-3.0-or-later')" i18n="@@about.networkRead">Read the AGPL-3.0 text below</a>
            <ng-container i18n="@@about.networkOr">or in the</ng-container> <a class="font-medium underline" href="https://github.com/tizbac/linchange/blob/main/LICENSE" target="_blank" rel="noopener" i18n="@@about.licenceFile">LICENSE file</a>.
          </p>
        </div>
      </section>

      <section class="mt-5 rounded-2xl border border-slate-200 bg-white p-5 shadow-sm">
        <h2 class="text-base font-semibold text-slate-900" i18n="@@about.contributors">Contributors</h2>
        <p class="mt-1 text-xs text-slate-500" i18n="@@about.contributorsNote">
          Development and maintenance, as recorded in the project CONTRIBUTORS file.
        </p>
        <ul class="mt-3 grid gap-2 sm:grid-cols-2">
          @for (contributor of contributors; track contributor.name) {
            <li class="rounded-xl border border-slate-200 bg-slate-50 px-3 py-2">
              <p class="text-sm font-semibold text-slate-900">{{ contributor.name }}</p>
              <p class="text-xs text-slate-500">{{ contributor.role }}</p>
            </li>
          }
        </ul>
      </section>

      <section class="mt-5 rounded-2xl border border-slate-200 bg-white p-5 shadow-sm">
        <h2 class="text-base font-semibold text-slate-900" i18n="@@about.licenses">Open-source licence notices</h2>
        <p class="mt-1 text-sm text-slate-500" i18n="@@about.licencesNote">
          The components below are used by or distributed with linchange. Each
          entry lists the licence and the copyright notice. The full licence
          texts are included at the bottom of this page.
        </p>

        <div class="mt-5 space-y-6">
          <section>
            <h3 class="text-sm font-semibold text-slate-800" i18n="@@about.backend">Backend (Go runtime modules)</h3>
            <ul class="mt-2 divide-y divide-slate-100 rounded-xl border border-slate-200">
              @for (item of sorted(goComponents); track item.name + (item.version ?? '')) {
                <ng-container *ngTemplateOutlet="componentRow; context: { $implicit: item }" />
              }
            </ul>
          </section>

          <section>
            <h3 class="text-sm font-semibold text-slate-800" i18n="@@about.web">Web application (JavaScript libraries)</h3>
            <ul class="mt-2 divide-y divide-slate-100 rounded-xl border border-slate-200">
              @for (item of sorted(webComponents); track item.name + (item.version ?? '')) {
                <ng-container *ngTemplateOutlet="componentRow; context: { $implicit: item }" />
              }
            </ul>
          </section>

          <section>
            <h3 class="text-sm font-semibold text-slate-800" i18n="@@about.craft">Optional craft editors (linchange-craft)</h3>
            <p class="mt-1 text-xs text-slate-500">
              <ng-container i18n="@@about.craftNote">Listed whether or not the optional linchange-craft package is installed.
              The editors run as separate WebAssembly applications under /craft/.</ng-container>
            </p>
            <ul class="mt-2 divide-y divide-slate-100 rounded-xl border border-slate-200">
              @for (item of craftApps; track item.name) {
                <ng-container *ngTemplateOutlet="componentRow; context: { $implicit: item }" />
              }
            </ul>
          </section>

          <section>
            <h3 class="text-sm font-semibold text-slate-800" i18n="@@about.dev">Build and test tools (not shipped in the runtime)</h3>
            <ul class="mt-2 divide-y divide-slate-100 rounded-xl border border-slate-200">
              @for (item of devTools; track item.name) {
                <ng-container *ngTemplateOutlet="componentRow; context: { $implicit: item }" />
              }
            </ul>
          </section>
        </div>
      </section>

      <ng-template #componentRow let-item>
        <li class="px-3 py-2.5 text-sm" [attr.data-component]="item.name">
          <div class="flex flex-wrap items-baseline justify-between gap-x-3 gap-y-1">
            <span class="min-w-0 break-words font-medium text-slate-800">
              @if (item.url) {
                <a [href]="item.url" target="_blank" rel="noopener" class="hover:text-brand-700 hover:underline">{{ item.name }}</a>
              } @else {
                {{ item.name }}
              }
              @if (item.version) {
                <span class="ml-1 font-normal text-slate-400">{{ item.version }}</span>
              }
            </span>
            <span class="shrink-0 text-xs text-slate-500">
              @for (part of licenceParts(item.license); track part; let last = $last) {
                @if (hasLicenceText(part)) {
                  <a [attr.href]="'#' + anchorId(part)" class="hover:text-brand-700 hover:underline">{{ part }}</a>
                } @else {
                  {{ part }}
                }
                @if (!last) { <span> OR </span> }
              }
            </span>
          </div>
          @if (item.copyright) {
            <p class="mt-0.5 break-words text-xs text-slate-500">{{ item.copyright }}</p>
          }
          @if (item.notice) {
            <p class="mt-1 whitespace-pre-line break-words text-xs text-slate-500">{{ item.notice }}</p>
          }
        </li>
      </ng-template>

      <section class="mt-5 rounded-2xl border border-slate-200 bg-white p-5 shadow-sm">
        <h2 class="text-base font-semibold text-slate-900" i18n="@@about.licenceTexts">Licence texts</h2>
        <div class="mt-3 space-y-2">
          @for (key of licenceKeys(); track key) {
            <details class="rounded-xl border border-slate-200 bg-slate-50" [attr.id]="anchorId(key)">
              <summary class="cursor-pointer px-3 py-2 text-sm font-medium text-slate-800">{{ key }}</summary>
              <pre class="max-h-[32rem] overflow-auto whitespace-pre-wrap break-words border-t border-slate-200 p-3 text-xs leading-relaxed text-slate-700">{{ licenceTexts[key] }}</pre>
            </details>
          }
        </div>
      </section>
    </main>
  `,
})
export class AboutComponent {
  protected readonly contributors: Contributor[] = [
    { name: 'Tiziano Bacocco', role: $localize`:@@about.role:Development and maintenance` },
    { name: 'E.T.I. Srl', role: $localize`:@@about.role:Development and maintenance` },
  ];
  protected readonly goComponents: ThirdPartyComponent[] = GO_COMPONENTS;
  protected readonly webComponents: ThirdPartyComponent[] = WEB_COMPONENTS;
  protected readonly craftApps: ThirdPartyComponent[] = CRAFT_APPS;
  protected readonly devTools: ThirdPartyComponent[] = DEV_TOOLS;
  protected readonly licenceTexts = LICENSE_TEXTS;

  protected sorted(items: ThirdPartyComponent[]): ThirdPartyComponent[] {
    return [...items].sort((a, b) => a.name.localeCompare(b.name));
  }

  protected licenceParts(licence: string): string[] {
    if (licence === 'MPL-2.0 OR Apache-2.0') return ['MPL-2.0', 'Apache-2.0'];
    return licence.split(' OR ');
  }

  protected hasLicenceText(key: string): boolean {
    return key in this.licenceTexts;
  }

  protected anchorId(key: string): string {
    return 'licence-' + key.replace(/[^a-zA-Z0-9]+/g, '-').replace(/^-+|-+$/g, '');
  }

  protected licenceKeys(): string[] {
    const order = [
      'AGPL-3.0-or-later',
      'GPL-3.0-or-later',
      'GPL-2.0-or-later',
      'Apache-2.0',
      'MPL-2.0',
      'OFL-1.1',
      'MIT',
      'BSD-3-Clause',
      'ISC',
      '0BSD',
      'TinyMCE',
    ];
    return order.filter((key) => key in this.licenceTexts);
  }
}
