import {
  ChangeDetectionStrategy,
  Component,
  OnDestroy,
  OnInit,
  inject,
  signal,
} from '@angular/core';
import { ActivatedRoute, Router, RouterLink } from '@angular/router';
import { FormsModule } from '@angular/forms';
import { AiApi } from '../core/ai/ai-api';
import { AiChatService } from '../core/ai/ai-chat.service';
import { AiChatPanelComponent } from './ai-chat-panel.component';
import { AiChatSummary } from '../core/ai/ai.models';
import { PersonalAiService, isInsecureEndpoint } from '../core/ai/personal-ai.service';
import { AiProvider, AiSettings } from '../core/ai/ai.models';
import { errorMessage } from '../core/http-error';
import { Subscription } from 'rxjs';

// The AI section: the user's stored conversations in one place — the generic
// ones and the ones tied to a message, which is the composer's drawer's
// conversation seen from here — and a fresh one on demand.
//
// The conversation itself is AiChatPanelComponent, the same component the
// composer's drawer holds, over the same AiChatService: opening a chat here
// and continuing it in the composer is one conversation, not two.
@Component({
  selector: 'app-ai-section',
  standalone: true,
  imports: [FormsModule, RouterLink, AiChatPanelComponent],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <div class="flex min-h-0 flex-1 gap-4 p-4" data-testid="ai-section">
      <aside
        class="flex w-64 shrink-0 flex-col rounded-xl border border-slate-200 bg-white"
      >
        <div class="flex items-center gap-2 border-b border-slate-200 px-3 py-2.5">
          <h1 class="min-w-0 flex-1 truncate text-sm font-semibold text-slate-900" i18n="@@aiSection.title">
            AI assistant
          </h1>
          <button
            type="button"
            class="rounded-lg bg-brand-700 px-2.5 py-1 text-xs font-medium text-white hover:bg-brand-800"
            i18n="@@aiSection.newChat"
            data-testid="ai-new-chat"
            (click)="newChat()"
          >
            New
          </button>
        </div>
        <div class="min-h-0 flex-1 overflow-y-auto">
          @if (chats().length === 0) {
            <p class="px-3 py-4 text-xs text-slate-500" i18n="@@aiSection.empty">
              No conversations yet. Start one from the mail composer, or here.
            </p>
          }
          @for (chat of chats(); track chat.id) {
            <div
              class="group flex items-center gap-1 border-b border-slate-100 px-3 py-2 hover:bg-slate-50"
              [class.bg-brand-50]="chat.id === chatService.chatId()"
            >
              <a
                [routerLink]="['/ai', chat.id]"
                class="min-w-0 flex-1"
                data-testid="ai-chat-item"
              >
                <div class="truncate text-sm font-medium text-slate-800">
                  {{ chat.title || untitledLabel }}
                </div>
                @if (chat.last_message) {
                  <div class="truncate text-xs text-slate-500">{{ chat.last_message }}</div>
                }
                @if (chat.context_message_id) {
                  <div
                    class="mt-0.5 inline-block rounded bg-slate-100 px-1.5 py-0.5 text-[10px] text-slate-500"
                    i18n="@@aiSection.tied"
                  >
                    tied to a message
                  </div>
                }
              </a>
              <button
                type="button"
                class="shrink-0 rounded px-1.5 py-1 text-xs text-slate-400 opacity-0 transition group-hover:opacity-100 hover:bg-rose-50 hover:text-rose-600"
                aria-label="Delete the conversation"
                i18n-aria-label="@@aiSection.deleteAria"
                data-testid="ai-chat-delete"
                (click)="remove(chat)"
              >
                ×
              </button>
            </div>
          }
        </div>
      </aside>

      <main class="flex min-h-0 min-w-0 flex-1 flex-col rounded-xl border border-slate-200 bg-white">
        @if (chatService.mode() === 'none') {
          <div class="p-6">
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
          @if (showSettings()) {
            <div class="space-y-2 border-t border-slate-200 bg-slate-50 px-6 py-4" data-testid="ai-settings">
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
        } @else {
          @if (chatService.error() && chatService.mode() !== 'none') {
            <p class="border-b border-rose-100 bg-rose-50 px-4 py-2 text-xs text-rose-700">
              {{ chatService.error() }}
            </p>
          }
          <app-ai-chat-panel />
        }
      </main>
    </div>
  `,
})
export class AiSectionComponent implements OnInit, OnDestroy {
  protected readonly chatService = inject(AiChatService);
  private readonly aiApi = inject(AiApi);
  private readonly personalAi = inject(PersonalAiService);
  private readonly route = inject(ActivatedRoute);
  private readonly router = inject(Router);

  protected readonly chats = signal<AiChatSummary[]>([]);
  protected readonly untitledLabel = $localize`:@@aiSection.untitled:Untitled`;
  protected readonly showSettings = signal(false);
  protected readonly personal = signal<AiSettings | null>(null);
  protected formProvider: AiProvider = 'openai';
  protected formBaseUrl = '';
  protected formModel = '';
  protected formApiKey = '';

  // The endpoint being typed: the warning shows as soon as it is plain HTTP
  // beyond the local network — before it is saved, not after.
  protected insecureEndpoint(): boolean {
    return isInsecureEndpoint(this.formBaseUrl);
  }

  private routeSub?: Subscription;

  ngOnInit(): void {
    const saved = this.personalAi.get();
    if (saved) {
      this.personal.set(saved);
      this.formProvider = saved.provider;
      this.formBaseUrl = saved.baseUrl;
      this.formModel = saved.model;
    }
    void this.chatService.resolve();
    void this.refresh();
    // The route carries the chat to open: /ai shows the fresh panel, /ai/42
    // opens conversation 42. Navigating between them keeps this page alive.
    this.routeSub = this.route.paramMap.subscribe((params) => {
      const raw = params.get('id');
      const id = raw ? Number(raw) : 0;
      if (Number.isFinite(id) && id > 0) {
        void this.chatService.openChat(id).catch((err) => {
          this.chatService.error.set(errorMessage(err));
        });
      } else if (this.chatService.chatId() !== null || this.chatService.turns().length) {
        // Back to the bare section: a fresh, untied conversation.
        void this.chatService.newConversation({});
      }
    });
  }

  ngOnDestroy(): void {
    this.routeSub?.unsubscribe();
  }

  private async refresh(): Promise<void> {
    try {
      const { chats } = await this.aiApi.listChats();
      this.chats.set(chats ?? []);
    } catch {
      // The list is the section's own furniture: a failure leaves it empty
      // rather than breaking the conversation beside it.
    }
  }

  protected async newChat(): Promise<void> {
    await this.chatService.newConversation({});
    await this.router.navigate(['/ai']);
    await this.refresh();
  }

  protected async remove(chat: AiChatSummary): Promise<void> {
    try {
      await this.aiApi.deleteChat(chat.id);
    } catch {
      return;
    }
    if (this.chatService.chatId() === chat.id) {
      await this.chatService.newConversation({});
      await this.router.navigate(['/ai']);
    }
    await this.refresh();
  }

  protected toggleSettings(): void {
    this.showSettings.set(!this.showSettings());
  }

  protected savePersonal(): void {
    const model = this.formModel.trim();
    const apiKey = this.formApiKey.trim();
    if (!model) {
      this.chatService.error.set('a model is required');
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
    this.chatService.error.set('');
    void this.chatService.resolve();
  }
}