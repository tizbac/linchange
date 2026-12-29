import { ChangeDetectionStrategy, Component, OnDestroy, inject } from '@angular/core';
import { XmppService } from '../core/xmpp/xmpp.service';

// The Chat app: a presentation of the same converse instance the bottom widget
// owns. The route flips the widget open and expanded (full viewport), and the
// shell-mounted widget renders it; this page exists so the URL, the title and
// the Apps-screen card lead somewhere real.
@Component({
  selector: 'app-xmpp-chat',
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <main class="flex min-h-[60dvh] items-center justify-center" data-testid="chat-page">
      @if (!xmpp.widgetOpen()) {
        <p class="text-sm text-slate-500" i18n="@@chat.loading">Opening chat…</p>
      }
    </main>
  `,
})
export class XmppChatComponent implements OnDestroy {
  protected readonly xmpp = inject(XmppService);

  constructor() {
    this.xmpp.widgetOpen.set(true);
    this.xmpp.widgetExpanded.set(true);
  }

  ngOnDestroy(): void {
    // Leaving the Chat app shrinks the panel back to the widget button; the
    // session stays connected — it lives in the service, not in the panel —
    // which is the point of the widget.
    this.xmpp.widgetOpen.set(false);
    this.xmpp.widgetExpanded.set(false);
  }
}
