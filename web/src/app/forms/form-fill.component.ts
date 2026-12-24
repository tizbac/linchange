import { HttpErrorResponse } from '@angular/common/http';
import { ChangeDetectionStrategy, Component, OnInit, inject, signal } from '@angular/core';
import { ActivatedRoute, RouterLink } from '@angular/router';
import { FormsModule } from '@angular/forms';
import {
  CaptchaChallenge,
  FormField,
  FormsApi,
  PublicForm,
} from '../core/forms/forms-api';
import { AuthService } from '../core/auth/auth.service';
import { errorMessage } from '../core/http-error';

@Component({
  selector: 'app-form-fill',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [FormsModule, RouterLink],
  template: `
    <main class="mx-auto min-h-screen max-w-2xl px-4 py-8 sm:px-6">
      @if (!submitted()) {
        <p class="mb-4 text-xs font-medium uppercase tracking-wide text-slate-400" i18n="@@formFill.badge">Form</p>
      }
      @if (signedIn()) {
        <a
          [routerLink]="['/apps/forms']"
          class="text-sm font-medium text-brand-700 hover:underline"
         i18n="@@formFill.back">← Forms</a>
      }

      @if (loading()) {
        <p class="mt-4 text-sm text-slate-500" i18n="@@formFill.loading">Loading form…</p>
      } @else if (internalPrompt()) {
        <div class="mt-4 rounded-2xl border border-slate-200 bg-white p-8 text-center shadow-sm">
          <h1 class="text-xl font-semibold text-slate-900" i18n="@@formFill.internalTitle">This link is for internal users</h1>
          <p class="mt-2 text-sm text-slate-600" i18n="@@formFill.internalText">
            Only signed-in users of this Linchange instance can answer through an internal link.
          </p>
          <a routerLink="/login" class="mt-4 inline-block rounded-lg bg-brand-600 px-4 py-2 text-sm font-semibold text-white hover:bg-brand-700" i18n="@@formFill.signIn">Sign in</a>
        </div>
      } @else if (loadError()) {
        <div class="mt-4 rounded-2xl border border-slate-200 bg-white p-8 text-center shadow-sm">
          <p class="text-sm text-slate-600">{{ loadError() }}</p>
        </div>
      } @else if (submitted()) {
        <div class="mt-4 rounded-2xl border border-emerald-200 bg-white p-8 text-center shadow-sm">
          <div class="mx-auto flex h-12 w-12 items-center justify-center rounded-full bg-emerald-100 text-emerald-700">
            <svg viewBox="0 0 24 24" class="h-6 w-6" fill="none" stroke="currentColor" stroke-width="2">
              <path d="m5 12 4 4L19 6" />
            </svg>
          </div>
          <h1 class="mt-4 text-xl font-semibold text-slate-900" i18n="@@formFill.recorded">Response recorded</h1>
          <p class="mt-1 text-sm text-slate-500" i18n="@@formFill.thanks">Thank you for filling out this form.</p>
        </div>
      } @else if (form(); as f) {
        <article class="mt-4 rounded-2xl border border-slate-200 bg-white p-6 shadow-sm sm:p-8">
          <h1 class="text-2xl font-semibold tracking-tight text-slate-900">{{ f.title }}</h1>
          @if (f.description) {
            <div class="form-description mt-3 text-sm leading-relaxed text-slate-700" [innerHTML]="f.description"></div>
          }

          @if (submitError()) {
            <p class="mt-4 rounded-lg bg-rose-50 px-3 py-2 text-sm text-rose-700">{{ submitError() }}</p>
          }

          <form class="mt-6 space-y-5" (ngSubmit)="submit()">
            @for (fld of visibleFields(); track fld.id) {
              @if (fld.type === 'section') {
                <div class="border-b border-slate-200 pb-2 pt-2">
                  <h2 class="text-base font-semibold text-slate-900">{{ fld.name }}</h2>
                  @if (fld.helpText) { <p class="mt-1 text-xs text-slate-500">{{ fld.helpText }}</p> }
                </div>
              } @else {
              <div>
                <label class="block text-sm font-medium text-slate-800" [attr.for]="'field-' + fld.id">
                  {{ fld.name }}
                  @if (fld.required) {
                    <span class="text-rose-600" aria-label="required" i18n-aria-label="@@formFill.required">*</span>
                  } @else {
                    <span class="ml-1 text-xs font-normal text-slate-400" i18n="@@formFill.optional">(optional)</span>
                  }
                </label>
                @if (fld.helpText) {
                  <p class="mt-1 text-xs text-slate-500">{{ fld.helpText }}</p>
                }

                @switch (fld.type) {
                  @case ('long_text') {
                    <textarea
                      [id]="'field-' + fld.id"
                      [name]="'field-' + fld.id"
                      rows="4"
                      [placeholder]="fld.placeholder"
                      [ngModel]="value(fld)"
                      (ngModelChange)="setValue(fld, $event)"
                      class="mt-1 block w-full rounded-lg border border-slate-300 px-3 py-2 text-sm focus:border-brand-500 focus:outline-none focus:ring-2 focus:ring-brand-200"
                    ></textarea>
                  }
                  @case ('checkbox') {
                    <label class="mt-2 flex items-center gap-2 text-sm text-slate-700">
                      <input
                        type="checkbox"
                        [id]="'field-' + fld.id"
                        [name]="'field-' + fld.id"
                        [ngModel]="boolValue(fld)"
                        (ngModelChange)="setValue(fld, $event)"
                        class="h-4 w-4 rounded border-slate-300 text-brand-600 focus:ring-brand-500"
                      />
                      <span>{{ fld.placeholder || yesLabel() }}</span>
                    </label>
                  }
                  @case ('radio') {
                    <div class="mt-2 space-y-1.5">
                      @for (opt of fld.options; track opt) {
                        <label class="flex items-center gap-2 text-sm text-slate-700">
                          <input
                            type="radio"
                            [name]="'field-' + fld.id"
                            [ngModel]="value(fld)"
                            [value]="opt"
                            (ngModelChange)="setValue(fld, $event)"
                            class="h-4 w-4 border-slate-300 text-brand-600 focus:ring-brand-500"
                          />
                          <span>{{ opt }}</span>
                        </label>
                      }
                    </div>
                  }
                  @case ('checkboxes') {
                    <div class="mt-2 space-y-1.5">
                      @for (opt of fld.options; track opt) {
                        <label class="flex items-center gap-2 text-sm text-slate-700">
                          <input
                            type="checkbox"
                            [name]="'field-' + fld.id"
                            [checked]="hasOption(fld, opt)"
                            (change)="toggleOption(fld, opt, $any($event.target).checked)"
                            class="h-4 w-4 rounded border-slate-300 text-brand-600 focus:ring-brand-500"
                          />
                          <span>{{ opt }}</span>
                        </label>
                      }
                    </div>
                  }
                  @case ('select') {
                    <select
                      [id]="'field-' + fld.id"
                      [name]="'field-' + fld.id"
                      [ngModel]="value(fld)"
                      (ngModelChange)="setValue(fld, $event)"
                      class="mt-1 block w-full rounded-lg border border-slate-300 bg-white px-3 py-2 text-sm focus:border-brand-500 focus:outline-none focus:ring-2 focus:ring-brand-200"
                    >
                      <option value="" i18n="@@formFill.choose">Choose…</option>
                      @for (opt of fld.options; track opt) {
                        <option [value]="opt">{{ opt }}</option>
                      }
                    </select>
                  }
                  @case ('rating') {
                    <div class="mt-2 flex flex-wrap gap-2">
                      @for (n of range(fld); track n) {
                        <button
                          type="button"
                          (click)="setValue(fld, n)"
                          class="flex h-10 w-10 items-center justify-center rounded-lg border text-sm font-semibold transition"
                          [class.bg-brand-600]="numValue(fld) === n"
                          [class.text-white]="numValue(fld) === n"
                          [class.border-brand-600]="numValue(fld) === n"
                          [class.border-slate-300]="numValue(fld) !== n"
                          [class.text-slate-700]="numValue(fld) !== n"
                        >{{ n }}</button>
                      }
                    </div>
                  }
                  @case ('scale') {
                    <div class="mt-2">
                      <input
                        type="range"
                        [id]="'field-' + fld.id"
                        [name]="'field-' + fld.id"
                        [min]="rangeStart(fld)"
                        [max]="rangeEnd(fld)"
                        step="1"
                        [ngModel]="numValue(fld) ?? rangeStart(fld)"
                        (ngModelChange)="setValue(fld, $event)"
                        class="w-full accent-brand-600"
                      />
                      <div class="mt-1 flex justify-between text-xs text-slate-500">
                        <span>{{ rangeStart(fld) }}</span>
                        <span class="font-semibold text-slate-700">{{ numValue(fld) ?? rangeStart(fld) }}</span>
                        <span>{{ rangeEnd(fld) }}</span>
                      </div>
                    </div>
                  }
                  @default {
                    <input
                      [id]="'field-' + fld.id"
                      [name]="'field-' + fld.id"
                      [type]="inputType(fld)"
                      [placeholder]="fld.placeholder"
                      [ngModel]="value(fld)"
                      (ngModelChange)="setValue(fld, $event)"
                      class="mt-1 block w-full rounded-lg border border-slate-300 px-3 py-2 text-sm focus:border-brand-500 focus:outline-none focus:ring-2 focus:ring-brand-200"
                    />
                  }
                }
              </div>
              }
            }

            @if (!signedIn()) {
              <div class="rounded-xl border border-slate-200 bg-slate-50 p-4">
                <p class="text-sm font-medium text-slate-700" i18n="@@formFill.captchaTitle">Verification code</p>
                <div class="mt-2 flex items-center gap-3">
                  @if (captcha(); as c) {
                    <img [src]="c.image" alt="Verification code" i18n-alt="@@formFill.captchaAlt" width="220" height="64" class="rounded-lg ring-1 ring-slate-200" />
                  } @else {
                    <span class="flex h-16 w-[220px] items-center justify-center rounded-lg bg-white text-xs text-slate-500 ring-1 ring-slate-200" i18n="@@formFill.captchaLoading">Loading…</span>
                  }
                  <button
                    type="button"
                    (click)="loadCaptcha()"
                    class="rounded-lg border border-slate-300 bg-white px-3 py-1.5 text-xs font-medium text-slate-700 hover:bg-slate-50"
                   i18n="@@formFill.newCode">New code</button>
                </div>
                <input
                  name="captcha"
                  type="text"
                  autocomplete="off"
                  autocapitalize="characters"
                  spellcheck="false"
                  required
                  maxlength="8"
                  [ngModel]="captchaAnswer()"
                  (ngModelChange)="captchaAnswer.set($event)"
                  placeholder="Type the characters" i18n-placeholder="@@formFill.captchaPlaceholder"
                  class="mt-2 block w-full rounded-lg border border-slate-300 bg-white px-3 py-2 text-sm tracking-widest focus:border-brand-500 focus:outline-none focus:ring-2 focus:ring-brand-200"
                />
              </div>
            }

            <button
              type="submit"
              [disabled]="busy()"
              class="w-full rounded-lg bg-brand-600 px-4 py-2.5 text-sm font-semibold text-white hover:bg-brand-700 disabled:opacity-50"
            >
              {{ submitLabel() }}
            </button>
          </form>
        </article>
      }
    </main>
  `,
  styles: `
    .form-description :is(p, ul, ol, h1, h2, h3, h4, blockquote, pre) { margin-bottom: 0.5rem; }
    .form-description ul { list-style: disc; padding-left: 1.25rem; }
    .form-description ol { list-style: decimal; padding-left: 1.25rem; }
    .form-description a { color: #1d4ed8; text-decoration: underline; }
    .form-description blockquote { border-left: 3px solid #cbd5e1; padding-left: 0.75rem; color: #475569; }
    .form-description pre { background: #f1f5f9; padding: 0.5rem; border-radius: 0.375rem; overflow-x: auto; }
  `,
})
export class FormFillComponent implements OnInit {
  private readonly route = inject(ActivatedRoute);
  private readonly api = inject(FormsApi);
  private readonly auth = inject(AuthService);

  protected readonly loading = signal(true);
  protected readonly loadError = signal('');
  protected readonly submitError = signal('');
  protected readonly submitted = signal(false);
  protected readonly busy = signal(false);
  protected readonly signedIn = signal(false);
  protected readonly internalPrompt = signal(false);
  protected readonly form = signal<PublicForm | null>(null);
  protected readonly answers = signal<Record<string, unknown>>({});
  protected readonly captcha = signal<CaptchaChallenge | null>(null);
  protected readonly captchaAnswer = signal('');

  private token = '';

  async ngOnInit(): Promise<void> {
    this.token = this.route.snapshot.paramMap.get('token') ?? '';
    try {
      if (this.auth.isAuthenticated()) {
        // A signed-in user can resolve any link, including internal ones.
        const f = await this.api.linkForm(this.token);
        this.signedIn.set(true);
        this.form.set(f);
      } else {
        const f = await this.api.publicForm(this.token);
        this.form.set(f);
        await this.loadCaptcha();
      }
    } catch (err) {
      // An internal link answers anonymous visitors with 403; offer a
      // sign-in instead of a bare error.
      if (err instanceof HttpErrorResponse && err.status === 403 && !this.auth.isAuthenticated()) {
        this.internalPrompt.set(true);
      } else {
        this.loadError.set(errorMessage(err));
      }
    } finally {
      this.loading.set(false);
    }
  }

  protected yesLabel(): string { return $localize`:@@formFill.yes:Yes`; }
  protected submitLabel(): string {
    return this.busy()
      ? $localize`:@@formFill.submitting:Submitting…`
      : $localize`:@@formFill.submit:Submit`;
  }

  protected value(f: FormField): string {
    const v = this.answers()[String(f.id)];
    return typeof v === 'string' ? v : v == null ? '' : String(v);
  }

  protected boolValue(f: FormField): boolean {
    return this.answers()[String(f.id)] === true;
  }

  protected numValue(f: FormField): number | null {
    const v = this.answers()[String(f.id)];
    const n = typeof v === 'number' ? v : Number(v);
    return v === undefined || v === '' || Number.isNaN(n) ? null : n;
  }

  protected setValue(f: FormField, value: unknown): void {
    this.answers.update((a) => ({ ...a, [String(f.id)]: value }));
    this.submitError.set('');
  }

  protected hasOption(f: FormField, opt: string): boolean {
    const v = this.answers()[String(f.id)];
    return Array.isArray(v) && v.includes(opt);
  }

  protected toggleOption(f: FormField, opt: string, checked: boolean): void {
    const current = this.hasOption(f, opt)
      ? (this.answers()[String(f.id)] as string[])
      : ((this.answers()[String(f.id)] as string[]) ?? []);
    const next = checked ? [...new Set([...current, opt])] : current.filter((x) => x !== opt);
    this.setValue(f, next);
  }

  protected inputType(f: FormField): string {
    switch (f.type) {
      case 'email': return 'email';
      case 'phone': return 'tel';
      case 'url': return 'url';
      case 'number': return 'number';
      case 'date': return 'date';
      case 'time': return 'time';
      case 'datetime': return 'datetime-local';
      default: return 'text';
    }
  }

  protected rangeStart(f: FormField): number {
    const v = Number(f.settings?.['min']);
    return Number.isFinite(v) ? v : 1;
  }

  protected rangeEnd(f: FormField): number {
    const v = Number(f.settings?.['max']);
    return Number.isFinite(v) ? v : f.type === 'rating' ? 5 : 10;
  }

  protected range(f: FormField): number[] {
    const start = Math.ceil(this.rangeStart(f));
    const end = Math.floor(this.rangeEnd(f));
    const out: number[] = [];
    for (let n = start; n <= end && out.length < 20; n++) out.push(n);
    return out;
  }

  protected visibleFields(): FormField[] {
    const f = this.form();
    if (!f) return [];
    const answers = this.answers();
    const fields = f.fields ?? [];
    const visible = (fld: FormField, seen: Set<number>): boolean => {
      if (fld.type === 'section' || !fld.condition) return true;
      if (seen.has(fld.id)) return false;
      seen.add(fld.id);
      const target = fields.find((x) => x.id === fld.condition!.fieldId);
      const result = !target || visible(target, seen) ? this.conditionMet(fld.condition!, answers) : false;
      seen.delete(fld.id);
      return result;
    };
    const shownIDs = new Set(fields.filter((fld) => fld.type !== 'section' && visible(fld, new Set())).map((fld) => fld.id));
    const out: FormField[] = [];
    for (let i = 0; i < fields.length; i++) {
      const fld = fields[i];
      if (fld.type !== 'section') {
        if (shownIDs.has(fld.id)) out.push(fld);
        continue;
      }
      let hasVisible = false;
      for (let j = i + 1; j < fields.length && fields[j].type !== 'section'; j++) {
        if (shownIDs.has(fields[j].id)) { hasVisible = true; break; }
      }
      if (hasVisible) out.push(fld);
    }
    return out;
  }

  private conditionMet(cond: NonNullable<FormField['condition']>, answers: Record<string, unknown>): boolean {
    const raw = answers[String(cond.fieldId)];
    switch (cond.operator) {
      case 'checked': return raw === true;
      case 'unchecked': return raw !== true;
      case 'equals': return typeof raw === 'string' && raw === cond.value;
      case 'not_equals': return !(typeof raw === 'string' && raw === cond.value);
      case 'includes': return Array.isArray(raw) && raw.includes(cond.value ?? '');
      case 'not_includes': return !(Array.isArray(raw) && raw.includes(cond.value ?? ''));
      default: return true;
    }
  }

  protected async loadCaptcha(): Promise<void> {
    try {
      this.captcha.set(await this.api.publicCaptcha(this.token));
      this.captchaAnswer.set('');
    } catch {
      this.captcha.set(null);
    }
  }

  protected async submit(): Promise<void> {
    if (this.busy()) return;
    this.busy.set(true);
    this.submitError.set('');
    try {
      if (this.signedIn()) {
        await this.api.submitLink(this.token, this.answers());
      } else {
        const c = this.captcha();
        if (!c || !this.captchaAnswer().trim()) {
          this.submitError.set($localize`:@@formFill.enterCaptcha:Enter the verification code.`);
          return;
        }
        await this.api.submitPublic(
          this.token,
          this.answers(),
          c.token,
          this.captchaAnswer().trim(),
        );
        await this.loadCaptcha();
      }
      this.submitted.set(true);
    } catch (err) {
      this.submitError.set(errorMessage(err));
      if (!this.signedIn()) await this.loadCaptcha();
    } finally {
      this.busy.set(false);
    }
  }
}
