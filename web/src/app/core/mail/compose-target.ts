import { Injectable, computed, signal } from '@angular/core';
import { Address } from './mail.models';

// ComposePrefill is what opens the composer on somebody's behalf: a reply, a
// reply-all or a forward. The mail view writes it, the composer reads it once
// and clears it, so a later plain visit to /mail/compose starts empty.
export interface ComposePrefill {
  to?: Address[];
  cc?: Address[];
  subject?: string;
  in_reply_to?: string;
  references?: string[];
  reply_label?: string;
  // message_id is the message this composer was opened from — the mail the
  // assistant is tied to by default. Absent for a plain new message.
  message_id?: number;
  // context_mailbox names the mailbox the tied message lives in when it is
  // not the one the sent copy is filed in (a forward from a shared mailbox,
  // for one). It scopes the assistant's tools and its context read, and
  // nothing about sending.
  context_mailbox?: string;
  // quoted_html and quoted_text are the original message, cited in the body so
  // the recipient can read what is being answered. quoted_html goes in the
  // rich-text editor and quoted_text in the plain-text one; both carry the
  // attribution line ("On <date>, <sender> wrote:") ahead of the citation.
  quoted_html?: string;
  quoted_text?: string;
  // mailbox is the shared mailbox the message being answered lives in. The
  // composer uses it as the From address and as the mailbox the sent copy is
  // filed in, so a reply to a team address comes back from the team address.
  mailbox?: string;
  // draft_id ties the composer to an existing draft: editing a draft in place
  // replaces that draft on save instead of creating a second copy. Absent for a
  // brand-new message or an "edit as new message" that starts fresh.
  draft_id?: number;
}

@Injectable({ providedIn: 'root' })
export class ComposeTarget {
  private readonly _target = signal<ComposePrefill | null>(null);

  readonly target = this._target.asReadonly();
  readonly active = computed(() => this._target() !== null);

  set(target: ComposePrefill | null): void {
    this._target.set(target);
  }
}
