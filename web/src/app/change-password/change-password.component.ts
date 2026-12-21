import { Component, OnInit, inject, signal } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { ActivatedRoute, Router } from '@angular/router';
import { AuthService } from '../core/auth/auth.service';
import { errorMessage } from '../core/http-error';
import { ProfileApi } from '../core/profile/profile-api';

// A forced password change happens before anything else: the account is signed
// in, but the mailbox and calendar APIs refuse it until the password is new.
// The guard sends every signed-in route here, so the first thing a user with a
// temporary password sees is the form that replaces it, not a dashboard whose
// data calls would all fail.
@Component({
  selector: 'app-change-password',
  imports: [FormsModule],
  template: `
    <main class="flex min-h-screen items-center justify-center px-4 py-8">
      <div class="w-full max-w-md rounded-2xl bg-white p-8 shadow-sm ring-1 ring-slate-200">
        <h1 class="text-2xl font-semibold tracking-tight text-slate-900" i18n="@@changePassword.title">
          Change your password
        </h1>
        <p class="mt-1 text-sm text-slate-500" i18n="@@changePassword.blurb">
          Your account must choose a new password before it can use mail, calendars or the web interface.
        </p>

        @if (error()) {
          <p class="mt-4 rounded-lg bg-red-50 px-3 py-2 text-sm text-red-700">{{ error() }}</p>
        }

        <form class="mt-6 space-y-4" (ngSubmit)="submit()">
          <label class="block text-sm font-medium text-slate-700">
            <span i18n="@@changePassword.current">Current password</span>
            <input
              name="currentPassword"
              type="password"
              autocomplete="current-password"
              [(ngModel)]="currentPassword"
              required
              class="mt-1 block w-full rounded-lg border border-slate-300 px-3 py-2 text-sm shadow-sm focus:border-brand-500 focus:outline-none focus:ring-2 focus:ring-brand-200"
            />
          </label>
          <label class="block text-sm font-medium text-slate-700">
            <span i18n="@@changePassword.new">New password</span>
            <input
              name="newPassword"
              type="password"
              autocomplete="new-password"
              [(ngModel)]="newPassword"
              required
              class="mt-1 block w-full rounded-lg border border-slate-300 px-3 py-2 text-sm shadow-sm focus:border-brand-500 focus:outline-none focus:ring-2 focus:ring-brand-200"
            />
            <span class="mt-1 block text-xs font-normal text-slate-500" i18n="@@changePassword.minLength">
              At least {{ minLength() }} characters.
            </span>
          </label>
          <label class="block text-sm font-medium text-slate-700">
            <span i18n="@@changePassword.confirm">Confirm new password</span>
            <input
              name="confirmPassword"
              type="password"
              autocomplete="new-password"
              [(ngModel)]="confirmPassword"
              required
              class="mt-1 block w-full rounded-lg border border-slate-300 px-3 py-2 text-sm shadow-sm focus:border-brand-500 focus:outline-none focus:ring-2 focus:ring-brand-200"
            />
          </label>
          <button
            type="submit"
            [disabled]="busy() || !currentPassword || !newPassword || !confirmPassword"
            class="mt-2 w-full rounded-lg bg-brand-600 px-4 py-2 text-sm font-semibold text-white shadow-sm transition hover:bg-brand-700 disabled:cursor-not-allowed disabled:opacity-60"
          >
            @if (busy()) {
              <span i18n="@@changePassword.saving">Saving…</span>
            } @else {
              <span i18n="@@changePassword.submit">Change password</span>
            }
          </button>
        </form>
      </div>
    </main>
  `,
})
export class ChangePasswordComponent implements OnInit {
  protected readonly busy = signal(false);
  protected readonly error = signal('');
  protected readonly minLength = signal(8);
  protected currentPassword = '';
  protected newPassword = '';
  protected confirmPassword = '';

  private readonly auth = inject(AuthService);
  private readonly api = inject(ProfileApi);
  private readonly router = inject(Router);
  private readonly route = inject(ActivatedRoute);

  ngOnInit(): void {
    // The minimum is a deployment setting, so it is read rather than assumed.
    // A failure here only leaves the hint at the conservative default; the
    // server still refuses a password that is too short when the form is sent.
    this.api
      .get()
      .then((profile) => this.minLength.set(profile.min_password_length))
      .catch(() => undefined);
  }

  protected async submit(): Promise<void> {
    this.error.set('');
    if (this.newPassword !== this.confirmPassword) {
      this.error.set($localize`:@@changePassword.mismatch:The new passwords do not match.`);
      return;
    }
    this.busy.set(true);
    try {
      await this.api.changePassword(this.currentPassword, this.newPassword);
      // The server satisfied the forced change; read the session again so the
      // flags in this tab and the guards agree that it has.
      await this.auth.loadMe();
      const returnUrl = this.route.snapshot.queryParamMap.get('returnUrl') ?? '';
      await this.router.navigateByUrl(returnUrl.startsWith('/') ? returnUrl : '/dashboard');
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }
}
