import {
  ChangeDetectionStrategy,
  Component,
  ElementRef,
  EventEmitter,
  OnInit,
  Output,
  effect,
  inject,
  input,
  output,
  signal,
  viewChild,
} from '@angular/core';
import { FormsModule } from '@angular/forms';
import { AiApi } from '../core/ai/ai-api';
import { PersonalAiService } from '../core/ai/personal-ai.service';
import {
  AiAuthError,
  DirectMessage,
  MailToolRunner,
  StreamEvent,
  runPersonalTurn,
} from '../core/ai/direct-provider';
import { AiChatMessage, AiChatRequest, AiProvider, AiSettings, OrgAiStatus } from '../core/ai/ai.models';
import { MailApi } from '../core/mail/mail-api';
import { MessageDetail, MessageSummary } from '../core/mail/mail.models';
import { AuthService } from '../core/auth/auth.service';
import { errorMessage } from '../core/http-error';
import { formatDate } from '../core/mail/ui';

// One tool call as the chat shows it: the name and arguments as they streamed,
// the result once the mailbox answered.
interface AssistantToolCall {
  name: string;
  arguments: string;
  result?: string;
  running: boolean;
}

// One chat turn. A user turn is plain text; an assistant turn accumulates its
// answer, its reasoning and its tool calls while it streams.
interface AssistantTurn {
  role: 'user' | 'assistant';
  text: string;
  thinking: string;
  toolCalls: AssistantToolCall[];
  streaming: boolean;
}

// The assistant panel of the composer: a chat with the mail assistant, tied by
// default to the message the composer was opened from. It speaks to whichever
// endpoint is configured — the caller's own key when the browser holds one,
// which takes precedence, and the organization's assistant otherwise — and the
// personal key never leaves the browser.
@Component({
  selector: 'app-ai-assistant',
  standalone: true,
  imports: [FormsModule],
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
        @if (mode() === 'personal') {
          <span
            class="shrink-0 rounded bg-emerald-50 px-2 py-0.5 text-xs font-medium text-emerald-700"
            i18n="@@aiAssistant.personalBadge"
            >Personal key</span
          >
        } @else if (mode() === 'org') {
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
            Your own endpoint: the key stays in this browser and is never sent to the
            linchange server. It takes precedence over the organization's assistant.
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

      @if (error()) {
        <p
          class="border-b border-rose-100 bg-rose-50 px-4 py-2 text-xs text-rose-700"
          data-testid="ai-error"
        >
          {{ error() }}
        </p>
      }

      <div #msgList class="min-h-0 flex-1 space-y-3 overflow-y-auto px-4 py-3">
        @if (mode() === 'none') {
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
        }
        @for (turn of turns(); track $index) {
          @if (turn.role === 'user') {
            <div
              class="ml-auto max-w-[85%] whitespace-pre-wrap rounded-2xl bg-brand-700 px-3 py-2 text-sm text-white"
            >
              {{ turn.text }}
            </div>
          } @else {
            <div class="max-w-[95%] space-y-2">
              @if (turn.thinking) {
                <details
                  class="rounded-lg bg-slate-50 px-3 py-1.5 text-xs text-slate-500"
                  data-testid="ai-thinking"
                >
                  <summary>
                    {{ turn.streaming && !turn.text ? thinkingLabel : thoughtLabel }}
                  </summary>
                  <div class="mt-1 whitespace-pre-wrap">{{ turn.thinking }}</div>
                </details>
              }
              @for (tc of turn.toolCalls; track $index) {
                <details
                  class="rounded-lg border border-slate-200 px-3 py-1.5 text-xs"
                  data-testid="ai-tool-call"
                >
                  <summary class="text-slate-700">
                    {{ tc.name }}
                    @if (tc.running) {
                      <span class="text-slate-400">…</span>
                    }
                  </summary>
                  <div class="mt-1 break-all whitespace-pre-wrap text-slate-500">
                    {{ tc.arguments }}
                  </div>
                  @if (tc.result) {
                    <div
                      class="mt-1 max-h-40 overflow-y-auto break-all whitespace-pre-wrap border-t border-slate-100 pt-1 text-slate-600"
                    >
                      {{ tc.result }}
                    </div>
                  }
                </details>
              }
              @if (turn.text) {
                <div class="whitespace-pre-wrap text-sm text-slate-800">{{ turn.text }}</div>
              }
              @if (turn.streaming && !turn.text && !turn.thinking && !turn.toolCalls.length) {
                <div class="text-xs text-slate-400">…</div>
              }
            </div>
          }
        }
      </div>

      <div class="border-t border-slate-200 p-3">
        <div class="flex items-end gap-2">
          <textarea
            class="min-h-16 flex-1 resize-none rounded-lg border border-slate-300 px-3 py-2 text-sm focus:border-brand-500 focus:outline-none focus:ring-1 focus:ring-brand-500"
            rows="2"
            placeholder="Ask about your mail…"
            i18n-placeholder="@@aiAssistant.placeholder"
            data-testid="ai-input"
            [disabled]="busy() || mode() === 'none' || mode() === 'loading'"
            [(ngModel)]="inputText"
            (keydown.enter)="onEnter($event)"
          ></textarea>
          <button
            type="button"
            class="shrink-0 rounded-lg bg-brand-700 px-4 py-2 text-sm font-medium text-white hover:bg-brand-800 disabled:opacity-50"
            i18n="@@aiAssistant.send"
            data-testid="ai-send"
            [disabled]="busy() || !inputText.trim() || mode() === 'none' || mode() === 'loading'"
            (click)="send()"
          >
            Send
          </button>
        </div>
      </div>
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

  private readonly aiApi = inject(AiApi);
  private readonly personalAi = inject(PersonalAiService);
  private readonly mail = inject(MailApi);
  private readonly auth = inject(AuthService);

  protected readonly mode = signal<'loading' | 'personal' | 'org' | 'none'>('loading');
  protected readonly personal = signal<AiSettings | null>(null);
  protected readonly turns = signal<AssistantTurn[]>([]);
  protected readonly busy = signal(false);
  protected readonly error = signal('');
  protected readonly showSettings = signal(false);
  protected inputText = '';

  protected readonly thinkingLabel = $localize`:@@aiAssistant.thinking:Thinking…`;
  protected readonly thoughtLabel = $localize`:@@aiAssistant.thought:Thought process`;

  // The settings form. The fields are plain because the form is a draft: they
  // are committed by Save, not bound to live state.
  protected formProvider: AiProvider = 'openai';
  protected formBaseUrl = '';
  protected formModel = '';
  protected formApiKey = '';

  // The conversation as the endpoints see it: user and assistant text turns
  // only — the tool turns belong to the loop that is running, never to the
  // history the next turn starts from.
  private convo: AiChatMessage[] = [];
  // Folder ids, resolved once per name: the tools name folders and the mail
  // API numbers them.
  private readonly folderIds = new Map<string, number>();
  // The tied message, rendered for the personal system prompt. The server
  // fetches its own copy in organization mode; the browser fetches this one.
  private contextText = '';
  private contextLoaded = false;

  private readonly msgList = viewChild<ElementRef<HTMLElement>>('msgList');

  constructor() {
    // The list follows the answer: every change in the turns scrolls to the
    // bottom, which is where a streaming answer is being written.
    effect(() => {
      this.turns();
      queueMicrotask(() => {
        const el = this.msgList()?.nativeElement;
        if (el) el.scrollTop = el.scrollHeight;
      });
    });
  }

  ngOnInit(): void {
    const saved = this.personalAi.get();
    if (saved) {
      this.personal.set(saved);
      this.prefillForm(saved);
      this.mode.set('personal');
      return;
    }
    void this.resolveOrg();
  }

  // resolveOrg asks whether the organization configured an assistant. The
  // personal endpoint takes precedence and is checked first, in ngOnInit: a
  // browser that holds a key never asks the server about anything.
  private async resolveOrg(): Promise<void> {
    try {
      const status: OrgAiStatus = await this.aiApi.status();
      if (status.configured) {
        this.mode.set('org');
      } else {
        this.mode.set('none');
      }
    } catch (err) {
      this.error.set(errorMessage(err));
      this.mode.set('none');
    }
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
    if (!model || !apiKey) {
      this.error.set('a model and an API key are required');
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
    this.mode.set('personal');
    this.showSettings.set(false);
    this.error.set('');
  }

  // clearPersonal removes the browser's endpoint and falls back to the
  // organization's answer: the assistant is whichever one is configured, in
  // that order.
  protected clearPersonal(): void {
    this.personalAi.clear();
    this.personal.set(null);
    this.formApiKey = '';
    this.showSettings.set(false);
    void this.resolveOrg();
  }

  protected onEnter(event: Event): void {
    const key = event as KeyboardEvent;
    if (key.shiftKey) return; // Shift+Enter is a newline, not a send.
    key.preventDefault();
    void this.send();
  }

  protected async send(): Promise<void> {
    const prompt = this.inputText.trim();
    if (!prompt || this.busy()) return;
    const mode = this.mode();
    if (mode === 'none' || mode === 'loading') {
      // No endpoint at all: ask for the personal one rather than failing.
      this.showSettings.set(true);
      return;
    }
    this.inputText = '';
    this.error.set('');
    this.convo.push({ role: 'user', content: prompt });
    this.turns.update((ts) => [
      ...ts,
      { role: 'user', text: prompt, thinking: '', toolCalls: [], streaming: false },
      { role: 'assistant', text: '', thinking: '', toolCalls: [], streaming: true },
    ]);
    this.busy.set(true);

    try {
      if (mode === 'personal') {
        const settings = this.personalAi.get();
        if (!settings) {
          throw new Error('the API key is missing — enter it again');
        }
        const system = await this.buildPersonalSystem();
        await runPersonalTurn(settings, system, this.directHistory(), prompt, this.runner, (ev) =>
          this.applyEvent(ev),
        );
      } else {
        const req: AiChatRequest = { messages: [...this.convo] };
        const contextId = this.contextMessageId();
        const mailbox = this.contextMailbox();
        if (contextId) req.context_message_id = contextId;
        if (mailbox) req.mailbox = mailbox;
        await this.aiApi.chatStream(req, (ev) => this.applyEvent(ev));
      }
      const last = this.turns()[this.turns().length - 1];
      this.convo.push({ role: 'assistant', content: last?.text ?? '' });
    } catch (err) {
      if (err instanceof AiAuthError) {
        // The provider rejected the key: forget it and ask again. A missing
        // or rejected personal key is re-entered, never worked around.
        this.personalAi.clear();
        this.personal.set(null);
        this.mode.set('none');
        this.prefillForm(null);
        this.showSettings.set(true);
      }
      this.error.set(err instanceof Error ? err.message : String(err));
    } finally {
      this.busy.set(false);
      this.turns.update((ts) =>
        ts.map((turn, i) => (i === ts.length - 1 ? { ...turn, streaming: false } : turn)),
      );
    }
  }

  // applyEvent folds one streamed event into the assistant turn being written.
  private applyEvent(ev: StreamEvent): void {
    this.turns.update((ts) => {
      const next = [...ts];
      const last = next[next.length - 1];
      if (!last || last.role !== 'assistant') return ts;
      switch (ev.type) {
        case 'delta':
          next[next.length - 1] = { ...last, text: last.text + (ev.text ?? '') };
          break;
        case 'thinking':
          next[next.length - 1] = { ...last, thinking: last.thinking + (ev.text ?? '') };
          break;
        case 'tool_call':
          next[next.length - 1] = {
            ...last,
            toolCalls: [
              ...last.toolCalls,
              { name: ev.name ?? '', arguments: ev.arguments ?? '', running: true },
            ],
          };
          break;
        case 'tool_result': {
          const calls = [...last.toolCalls];
          for (let i = calls.length - 1; i >= 0; i--) {
            if (calls[i].running && calls[i].name === ev.name) {
              calls[i] = { ...calls[i], result: ev.result ?? '', running: false };
              break;
            }
          }
          next[next.length - 1] = { ...last, toolCalls: calls };
          break;
        }
        case 'error':
          this.error.set(ev.message ?? 'the assistant failed');
          break;
      }
      return next;
    });
  }

  // directHistory is the conversation minus the prompt just asked: the loop
  // appends the prompt itself.
  private directHistory(): DirectMessage[] {
    return this.convo.slice(0, -1).map((m) => ({ role: m.role, content: m.content }));
  }

  // buildPersonalSystem renders the system prompt the browser sends with the
  // personal endpoint: the role, the mailbox, and — when the composer was
  // opened from a message — that message, fetched here because the server is
  // not in the loop.
  private async buildPersonalSystem(): Promise<string> {
    const owner = this.contextMailbox() || this.auth.user();
    let system =
      'You are the mail assistant inside linchange, a mail server. ' +
      'You help the signed-in user with their mail: answering questions about it, ' +
      'finding messages, and summarizing or drafting around them.\n\n' +
      `Today is ${new Date().toISOString().slice(0, 10)}. The mailbox you are helping is ${owner}.\n` +
      'Use the tools to search and read mail; never invent a message, an id or a ' +
      'content you have not seen through a tool. Answer in the user\'s language. ' +
      'Keep answers concise unless the user asks for detail.';
    const contextId = this.contextMessageId();
    if (contextId && !this.contextLoaded) {
      this.contextLoaded = true;
      try {
        const detail = await this.mail.get(contextId, this.contextMailbox());
        this.contextText = this.renderDetail(detail);
      } catch {
        // A context that cannot be read leaves the prompt without it: the
        // tools can still find the message.
        this.contextText = '';
      }
    }
    if (this.contextText) {
      system +=
        '\n\nThe user is composing around this message, which is your default topic:\n\n' +
        this.contextText;
    }
    return system;
  }

  // The personal tool runner: the same three tools the server runs, executed
  // here against the signed-in user's own mail API — which is scoped by the
  // session, so the assistant can only ever reach the mail this account can.
  private readonly runner: MailToolRunner = {
    run: (name, args) => this.runTool(name, args),
  };

  private async runTool(name: string, args: Record<string, unknown>): Promise<string> {
    const owner = this.contextMailbox();
    const limit = this.toolLimit(args['limit']);
    switch (name) {
      case 'search_mail': {
        const query = String(args['query'] ?? '').trim();
        if (!query) throw new Error('search_mail needs a query');
        const folderId = await this.folderID(String(args['folder'] ?? ''));
        const res = await this.mail.search(query, folderId, limit, owner);
        return this.summarize(res.messages ?? []);
      }
      case 'list_mail': {
        const folder = String(args['folder'] ?? '').trim();
        if (!folder) throw new Error('list_mail needs a folder');
        const folderId = await this.folderID(folder);
        const page = await this.mail.listMessages(folderId, { limit, owner });
        return this.summarize(page.messages ?? []);
      }
      case 'read_mail': {
        const id = Number(args['id']);
        if (!id) throw new Error('read_mail needs an id');
        const detail = await this.mail.get(id, owner);
        return this.renderDetail(detail);
      }
      default:
        throw new Error(`unknown tool ${name}`);
    }
  }

  private toolLimit(raw: unknown): number {
    const n = Number(raw);
    if (!Number.isFinite(n) || n <= 0) return 20;
    return Math.min(50, Math.floor(n));
  }

  private async folderID(name: string): Promise<number> {
    const key = name.trim().toLowerCase();
    if (!key) return 0;
    const cached = this.folderIds.get(key);
    if (cached !== undefined) return cached;
    const res = await this.mail.listFolders(this.contextMailbox());
    for (const f of res.folders ?? []) {
      if (f.name.toLowerCase() === key) {
        this.folderIds.set(key, f.id);
        return f.id;
      }
    }
    throw new Error(`no folder named ${name}`);
  }

  // summarize and renderDetail mirror the server's tool output, so an answer
  // looks the same whichever path carried it.
  private summarize(messages: MessageSummary[]): string {
    if (messages.length === 0) return 'No messages matched.';
    return messages
      .map((m) => {
        let line = `[${m.id}] ${formatDate(m.date)} — ${senderLabel(m.from_name, m.from)}`;
        if (m.subject) line += ` — "${m.subject}"`;
        if (m.has_attachments) line += ' (has attachments)';
        return line;
      })
      .join('\n');
  }

  private renderDetail(d: MessageDetail): string {
    const lines = [`Message ${d.id}`, `Date: ${formatDate(d.date)}`];
    if (d.from?.length) lines.push(`From: ${addressList(d.from)}`);
    if (d.to?.length) lines.push(`To: ${addressList(d.to)}`);
    if (d.cc?.length) lines.push(`Cc: ${addressList(d.cc)}`);
    if (d.subject) lines.push(`Subject: ${d.subject}`);
    if (d.attachments?.length) {
      lines.push(`Attachments: ${d.attachments.map((a) => a.filename).join(', ')}`);
    }
    let body = (d.text_body ?? '').trim();
    if (!body) body = '(the message has no plain-text body)';
    const bodyLimit = 12000;
    if (body.length > bodyLimit) body = body.slice(0, bodyLimit) + '\n… (truncated)';
    return lines.join('\n') + '\n\n' + body;
  }
}

function senderLabel(name: string, address: string): string {
  const n = (name ?? '').trim();
  const a = (address ?? '').trim();
  if (n && a) return `${n} <${a}>`;
  return n || a;
}

function addressList(addrs: Array<{ name?: string; address: string }>): string {
  return addrs
    .map((a) => ((a.name ?? '').trim() ? `${a.name} <${a.address}>` : a.address))
    .join(', ');
}