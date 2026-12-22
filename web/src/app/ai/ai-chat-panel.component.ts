import {
  ChangeDetectionStrategy,
  Component,
  ElementRef,
  effect,
  inject,
  viewChild,
} from '@angular/core';
import { FormsModule } from '@angular/forms';
import { AiChatService } from '../core/ai/ai-chat.service';

// The conversation itself: the turns as they stream, the tool calls with the
// answers the browser's session produced, and the input that sends the next
// message. It is the body of both the composer's drawer and the /ai section's
// page, which share one AiChatService — the conversation is the same one,
// stored server-side, wherever it is being held.
@Component({
  selector: 'app-ai-chat-panel',
  standalone: true,
  imports: [FormsModule],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <div class="flex min-h-0 flex-1 flex-col">
      @if (chat.error()) {
        <p
          class="border-b border-rose-100 bg-rose-50 px-4 py-2 text-xs text-rose-700"
          data-testid="ai-error"
        >
          {{ chat.error() }}
        </p>
      }

      @if (chat.personalInsecure()) {
        <p
          class="border-b border-amber-200 bg-amber-50 px-4 py-2 text-xs text-amber-800"
          data-testid="ai-insecure-warning"
          i18n="@@aiAssistant.insecureWarning"
        >
          This endpoint is beyond your local network and not encrypted: your
          conversation, and the mail, events and contacts the assistant reads
          for it, travel in the clear. Prefer an endpoint on your own network,
          or an https:// address.
        </p>
      }

      <div #msgList class="min-h-0 flex-1 space-y-3 overflow-y-auto px-4 py-3">
        @for (turn of chat.turns(); track $index) {
          @if (turn.role === 'user') {
            <div
              class="ml-auto max-w-[85%] whitespace-pre-wrap rounded-2xl bg-brand-700 px-3 py-2 text-sm text-white"
              data-testid="ai-turn-user"
            >
              {{ turn.text }}
            </div>
          } @else {
            <div class="max-w-[95%] space-y-2" data-testid="ai-turn-assistant">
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
              @for (tc of turn.toolCalls; track tc.id || $index) {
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
            [disabled]="chat.busy() || chat.mode() === 'none' || chat.mode() === 'loading'"
            [(ngModel)]="inputText"
            (keydown.enter)="onEnter($event)"
          ></textarea>
          <button
            type="button"
            class="shrink-0 rounded-lg bg-brand-700 px-4 py-2 text-sm font-medium text-white hover:bg-brand-800 disabled:opacity-50"
            i18n="@@aiAssistant.send"
            data-testid="ai-send"
            [disabled]="chat.busy() || !inputText.trim() || chat.mode() === 'none' || chat.mode() === 'loading'"
            (click)="send()"
          >
            Send
          </button>
        </div>
      </div>
    </div>
  `,
})
export class AiChatPanelComponent {
  protected readonly chat = inject(AiChatService);
  protected inputText = '';

  protected readonly thinkingLabel = $localize`:@@aiAssistant.thinking:Thinking…`;
  protected readonly thoughtLabel = $localize`:@@aiAssistant.thought:Thought process`;

  private readonly msgList = viewChild<ElementRef<HTMLElement>>('msgList');

  constructor() {
    // The list follows the answer: every change in the turns scrolls to the
    // bottom, which is where a streaming answer is being written.
    effect(() => {
      this.chat.turns();
      queueMicrotask(() => {
        const el = this.msgList()?.nativeElement;
        if (el) el.scrollTop = el.scrollHeight;
      });
    });
  }

  protected onEnter(event: Event): void {
    const key = event as KeyboardEvent;
    if (key.shiftKey) return; // Shift+Enter is a newline, not a send.
    key.preventDefault();
    void this.send();
  }

  protected async send(): Promise<void> {
    const prompt = this.inputText.trim();
    if (!prompt || this.chat.busy()) return;
    const mode = this.chat.mode();
    if (mode === 'none' || mode === 'loading') return;
    this.inputText = '';
    await this.chat.send(prompt);
  }
}