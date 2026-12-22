import {
  ChangeDetectionStrategy,
  Component,
  OnInit,
  inject,
  input,
  output,
  signal,
} from '@angular/core';
import { FormsModule } from '@angular/forms';
import { PersonalAiService, isInsecureEndpoint } from '../core/ai/personal-ai.service';
import { AiChatService } from '../core/ai/ai-chat.service';
import { AiChatPanelComponent } from '../ai/ai-chat-panel.component';
import { AiProvider, AiSettings } from '../core/ai/ai.models';

// The assistant panel of the composer: a chat with the mail assistant, tied by
// default to the message the composer was opened from. The conversation lives
// in AiChatService — stored server-side, resumable, and shared with the /ai
// section — and the tools run in this browser, against the signed-in user's
// own session, whichever endpoint answers: the caller's own when the browser
// holds one, which takes precedence, and the organization's assistant
// otherwise. The personal completions are forwarded by the server, which
// stores neither the endpoint's settings nor the key.
@Component({
  selector: 'app-ai-assistant',
  standalone: true,
  imports: [FormsModule, AiChatPanelComponent],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <div
      class="fixed inset-y-0 right-0 z-40 flex w-full max-w-md flex-col border-l border-slate-200 bg-white shadow-2xl"
      data-testid="ai-assistant"
    >
      <div class="flex items-center gap-2 border-b border-slate-200 px-4 py-3">
        <h2 class="min-w-0 flex-1 truncate text-sm font-semibold text-slate-900" i18n="@@aiAssistant.title">
          AI assistant
        </h2>
        @if (chat.mode() === 'personal') {
          <span
            class="shrink-0 rounded bg-emerald-50 px-2 py-0.5 text-xs font-medium text-emerald-700"
            i18n="@@aiAssistant.personalBadge"
            >Personal key</span
          >
        } @else if (chat.mode() === 'org') {
          <span
            class="shrink-0 rounded bg-brand-50 px-2 py-0.5 text-xs font-medium text-brand-700"
            i18n="@@aiAssistant.orgBadge"
            >Organization</span
          >
        }
        <button
          type="button"
          class="rounded px-2 py-1 text-slate-500 hover:bg-slate-100"
          aria-label="Assistant settings"
          i18n-aria-label="@@aiAssistant.settingsAria"
          (click)="toggleSettings()"
        >
          ⚙
        </button>
        <button
          type="button"
          class="rounded px-2 py-1 text-slate-500 hover:bg-slate-100"
          aria-label="Close the assistant"
          i18n-aria-label="@@aiAssistant.closeAria"
          (click)="closed.emit()"
        >
          ×
        </button>
      </div>

      @if (contextLabel()) {
        <div
          class="truncate border-b border-slate-100 bg-slate-50 px-4 py-1.5 text-xs text-slate-500"
        >
          <span i18n="@@aiAssistant.about">About:</span> {{ contextLabel() }}
        </div>
      }

      @if (showSettings()) {
        <div class="space-y-2 border-b border-slate-200 bg-slate-50 px-4 py-3" data-testid="ai-settings">
          <p class="text-xs text-slate-600" i18n="@@aiAssistant.personalHint">
            Your own endpoint: completions are forwarded to the provider by
            the linchange server, and your key is used for that request
            alone — the server never stores it. It takes precedence over
            the organization's assistant. Leave the key empty for an
            endpoint that needs none.
          </p>
          <label class="block text-xs font-medium text-slate-600">
            <span i18n="@@aiAssistant.provider">Provider</span>
            <select
              class="mt-1 w-full rounded-lg border border-slate-300 px-2 py-1.5 text-sm"
              [(ngModel)]="formProvider"
            >
              <option value="openai" i18n="@@aiAssistant.providerOpenai">OpenAI-compatible</option>
              <option value="anthropic" i18n="@@aiAssistant.providerAnthropic">Anthropic</option>
            </select>
          </label>
          <label class="block text-xs font-medium text-slate-600">
            <span i18n="@@aiAssistant.endpoint">Endpoint URL (optional)</span>
            <input
              class="mt-1 w-full rounded-lg border border-slate-300 px-2 py-1.5 text-sm"
              type="url"
              placeholder="https://api.openai.com/v1"
              [(ngModel)]="formBaseUrl"
            />
          </label>
          @if (insecureEndpoint()) {
            <p
              class="text-xs text-amber-700"
              data-testid="ai-insecure-endpoint"
              i18n="@@aiAssistant.insecureWarning"
            >
              This endpoint is beyond your local network and not encrypted: your
              conversation, and the mail, events and contacts the assistant reads
              for it, travel in the clear. Prefer an endpoint on your own network,
              or an https:// address.
            </p>
          }
          <label class="block text-xs font-medium text-slate-600">
            <span i18n="@@aiAssistant.model">Model</span>
            <input
              class="mt-1 w-full rounded-lg border border-slate-300 px-2 py-1.5 text-sm"
              type="text"
              placeholder="gpt-4o-mini"
              [(ngModel)]="formModel"
            />
          </label>
          <label class="block text-xs font-medium text-slate-600">
            <span i18n="@@aiAssistant.apiKey">API key</span>
            <input
              class="mt-1 w-full rounded-lg border border-slate-300 px-2 py-1.5 text-sm"
              type="password"
              autocomplete="off"
              [(ngModel)]="formApiKey"
            />
          </label>
          <div class="flex gap-2 pt-1">
            <button
              type="button"
              class="rounded-lg bg-brand-700 px-3 py-1.5 text-xs font-medium text-white hover:bg-brand-800"
              i18n="@@aiAssistant.saveKey"
              (click)="savePersonal()"
            >
              Save
            </button>
            @if (personal()) {
              <button
                type="button"
                class="rounded-lg border border-rose-300 px-3 py-1.5 text-xs font-medium text-rose-700 hover:bg-rose-50"
                i18n="@@aiAssistant.removeKey"
                (click)="clearPersonal()"
              >
                Remove
              </button>
            }
            <button
              type="button"
              class="rounded-lg border border-slate-300 px-3 py-1.5 text-xs font-medium text-slate-700 hover:bg-slate-100"
              i18n="@@aiAssistant.cancel"
              (click)="showSettings.set(false)"
            >
              Cancel
            </button>
          </div>
        </div>
      }

      @if (chat.mode() === 'none') {
        <div class="p-4">
          <div class="rounded-lg bg-slate-50 p-4 text-sm text-slate-600">
            <p i18n="@@aiAssistant.notConfigured">
              Your organization has not set up the AI assistant.
            </p>
            <button
              type="button"
              class="mt-2 rounded-lg border border-slate-300 px-3 py-1.5 text-xs font-medium text-slate-700 hover:bg-slate-100"
              i18n="@@aiAssistant.usePersonal"
              (click)="toggleSettings()"
            >
              Use my own endpoint
            </button>
          </div>
        </div>
      }

      <app-ai-chat-panel />
    </div>
  `,
})
export class AiAssistantComponent implements OnInit {
  /** The message the assistant is tied to: the mail the composer was opened
   *  from. Absent when the composer was opened fresh. */
  readonly contextMessageId = input<number | undefined>(undefined);
  /** The mailbox the tied message lives in, when it is a shared one. */
  readonly contextMailbox = input<string | undefined>(undefined);
  /** What the context chip shows — the reply label or the subject. */
  readonly contextLabel = input('');
  readonly closed = output<void>();

  private readonly personalAi = inject(PersonalAiService);
  protected readonly chat = inject(AiChatService);

  protected readonly showSettings = signal(false);
  // The browser's own endpoint, for the settings form's Remove button.
  private readonly personal = signal<AiSettings | null>(null);
  protected inputText = '';

  protected readonly thinkingLabel = $localize`:@@aiAssistant.thinking:Thinking…`;
  // The settings form. The fields are plain because the form is a draft: they
  // are committed by Save, not bound to live state.
  protected formProvider: AiProvider = 'openai';
  protected formBaseUrl = '';
  protected formModel = '';
  protected formApiKey = '';

  // The endpoint being typed: the warning shows as soon as it is plain HTTP
  // beyond the local network — before it is saved, not after.
  protected insecureEndpoint(): boolean {
    return isInsecureEndpoint(this.formBaseUrl);
  }

  ngOnInit(): void {
    const saved = this.personalAi.get();
    if (saved) {
      this.personal.set(saved);
      this.prefillForm(saved);
    }
    void this.chat.open({
      contextMessageId: this.contextMessageId(),
      contextMailbox: this.contextMailbox(),
    });
  }

  protected toggleSettings(): void {
    const open = !this.showSettings();
    this.showSettings.set(open);
    if (open) {
      this.prefillForm(this.personal());
    }
  }

  private prefillForm(settings: AiSettings | null): void {
    this.formProvider = settings?.provider ?? 'openai';
    this.formBaseUrl = settings?.baseUrl ?? '';
    this.formModel = settings?.model ?? '';
    this.formApiKey = '';
  }

  protected savePersonal(): void {
    const model = this.formModel.trim();
    const apiKey = this.formApiKey.trim();
    if (!model) {
      this.chat.error.set('a model is required');
      return;
    }
    const settings: AiSettings = {
      provider: this.formProvider,
      baseUrl: this.formBaseUrl.trim(),
      model,
      apiKey,
    };
    this.personalAi.set(settings);
    this.personal.set(settings);
    this.showSettings.set(false);
    this.chat.error.set('');
    void this.chat.resolve();
  }

  // clearPersonal removes the browser's endpoint and falls back to the
  // organization's answer: the assistant is whichever one is configured, in
  // that order.
  protected clearPersonal(): void {
    this.personalAi.clear();
    this.personal.set(null);
    this.formApiKey = '';
    this.showSettings.set(false);
    void this.chat.resolve();
  }
}