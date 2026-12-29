import {
  ChangeDetectionStrategy,
  Component,
  ElementRef,
  OnDestroy,
  effect,
  inject,
  signal,
  viewChild,
} from '@angular/core';
import { XmppService } from '../core/xmpp/xmpp.service';

// The bottom chat widget: a floating button on every page that opens the
// embedded XMPP client in a panel, full screen when the Chat app asks for it.
//
// The widget owns the one converse instance on the page. converse renders once
// into a container and cannot be re-parented, so the panel is kept in the DOM
// and hidden when closed — both presentations (popup and the /apps/chat full
// page) are the same element, restyled, and reopening shows the live client
// without a reconnect.
@Component({
  selector: 'app-chat-widget',
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <div
      class="fixed z-40 flex flex-col overflow-hidden"
      [class]="xmpp.widgetExpanded()
        ? 'left-0 right-0 bottom-0 bg-white dark:bg-slate-900'
        : 'bottom-4 right-4 h-[32rem] w-[24rem] rounded-2xl border border-slate-200 bg-white shadow-2xl dark:border-slate-700 dark:bg-slate-900'"
      [style.top]="xmpp.widgetExpanded() ? 'var(--shell-header-h, 0px)' : null"
      [style.display]="xmpp.widgetOpen() ? '' : 'none'"
      data-testid="chat-widget-panel"
    >
        <div
          class="flex items-center justify-between border-b border-slate-200 bg-slate-50 px-3 py-2 dark:border-slate-700 dark:bg-slate-800"
        >
          <span class="text-sm font-semibold text-slate-700 dark:text-slate-200" i18n="@@widget.chat">Chat</span>
          <div class="flex items-center gap-1">
            @if (!xmpp.widgetExpanded()) {
              <button
                type="button"
                (click)="openApp()"
                class="rounded-md p-1.5 text-slate-500 hover:bg-slate-200 hover:text-slate-700 dark:hover:bg-slate-700"
                title="Open in the Chat app"
                i18n-title="@@widget.openApp"
                data-testid="chat-widget-expand"
              >
                <svg viewBox="0 0 24 24" class="h-4 w-4" fill="none" stroke="currentColor" stroke-width="2">
                  <path d="M15 3h6v6M9 21H3v-6M21 3l-7 7M3 21l7-7" />
                </svg>
              </button>
            }
            <button
              type="button"
              (click)="close()"
              class="rounded-md p-1.5 text-slate-500 hover:bg-slate-200 hover:text-slate-700 dark:hover:bg-slate-700"
              title="Close"
              i18n-title="@@widget.close"
              data-testid="chat-widget-close"
            >
              <svg viewBox="0 0 24 24" class="h-4 w-4" fill="none" stroke="currentColor" stroke-width="2">
                <path d="M18 6 6 18M6 6l12 12" />
              </svg>
            </button>
          </div>
        </div>
        @if (error()) {
          <div class="m-3 rounded-lg border border-red-200 bg-red-50 p-3 text-xs text-red-700">{{ error() }}</div>
        }
        <div #host class="chat-widget-host converse-embed min-h-0 flex-1" data-testid="chat-widget-host"></div>
    </div>
    @if (!xmpp.widgetOpen()) {
      <button
        type="button"
        (click)="open()"
        class="fixed bottom-4 right-4 z-40 flex h-12 w-12 items-center justify-center rounded-full bg-brand-600 text-white shadow-lg transition hover:bg-brand-700"
        title="Chat"
        i18n-title="@@widget.title"
        data-testid="chat-widget-button"
      >
        <svg viewBox="0 0 24 24" class="h-6 w-6" fill="none" stroke="currentColor" stroke-width="1.8">
          <path
            d="M21 11.5a8.38 8.38 0 0 1-.9 3.8 8.5 8.5 0 0 1-7.6 4.7 8.38 8.38 0 0 1-3.8-.9L3 21l1.9-5.7a8.38 8.38 0 0 1-.9-3.8 8.5 8.5 0 0 1 4.7-7.6 8.38 8.38 0 0 1 3.8-.9h.5a8.48 8.48 0 0 1 8 8v.5z"
          />
        </svg>
      </button>
    }
  `,
  styles: `
    /* The host panel itself is an Angular element; converse's own elements are
       created at runtime, so their layout lives in the global stylesheet (see
       the converse section of styles.css) — scoped rules here would never
       match them. */
    .chat-widget-host {
      display: flex;
      flex-direction: column;
    }
  `,
})
export class ChatWidgetComponent implements OnDestroy {
  protected readonly xmpp = inject(XmppService);
  protected readonly error = signal('');
  // The host element converse renders into. The panel is kept in the DOM and
  // hidden when closed, so the host exists from the first render; the query
  // signal is what lets the effect below see it.
  private readonly hostRef = viewChild<ElementRef<HTMLElement>>('host');
  private started = false;

  constructor() {
    // The panel can be opened by the widget's own button or by the Chat route
    // flipping the signal, and the host element only exists once change
    // detection has rendered the panel. An effect re-runs whenever the query
    // result changes, so the client starts as soon as the host is on the page
    // whichever flow put it there — a one-shot render hook fires while the
    // widget is still closed, and a microtask races change detection and finds
    // no host yet.
    effect(() => {
      if (this.started || !this.xmpp.widgetOpen()) return;
      const host = this.hostRef()?.nativeElement;
      if (!host) return;
      this.started = true;
      this.xmpp.startChat(host).catch((err: unknown) => {
        this.started = false;
        this.error.set(err instanceof Error ? err.message : String(err));
      });
    });
  }

  open(): void {
    this.xmpp.widgetOpen.set(true);
  }

  close(): void {
    this.xmpp.widgetOpen.set(false);
    this.xmpp.widgetExpanded.set(false);
  }

  openApp(): void {
    this.xmpp.widgetExpanded.set(true);
  }

  ngOnDestroy(): void {
    // The widget lives as long as the shell; tearing the session down here
    // would end the chat on every navigation inside the shell, so the client
    // is only stopped by the service on sign-out.
  }
}