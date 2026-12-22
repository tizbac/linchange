import {
  ChangeDetectionStrategy,
  Component,
  EventEmitter,
  HostListener,
  Input,
  OnDestroy,
  OnInit,
  Output,
  computed,
  inject,
  signal,
} from '@angular/core';
import { FormsModule } from '@angular/forms';
import { ActivatedRoute, Router } from '@angular/router';
import { AuthService } from '../core/auth/auth.service';
import { MailApi } from '../core/mail/mail-api';
import { DriveFile, DriveView, FilesApi } from '../core/files/files-api';
import { ComposeTarget } from '../core/mail/compose-target';
import { Address, ComposeRequest, Folder, MessageSummary, SharedMailbox } from '../core/mail/mail.models';
import { errorMessage } from '../core/http-error';
import { MailIcon, addressLabel, formatBytes, formatDate, parseAddresses } from '../core/mail/ui';
import {
  RichTextEditorComponent,
  htmlHasContent,
  htmlToText,
} from '../core/mail/rich-text';
import { CalendarApi } from '../core/calendar/calendar-api';
import { MeetingsApi } from '../core/meetings/meetings-api';
import { Calendar as CalendarModel } from '../core/calendar/calendar.models';
import { formatDateTime } from '../core/calendar/ui';
import { ContactsApi } from '../core/contacts/contacts-api';
import { Contact, Suggestion } from '../core/contacts/contacts.models';
import { ContactDialogComponent } from '../contacts/contact-dialog.component';
import { AiAssistantComponent } from './ai-assistant.component';

// escapeHtml turns the characters that are markup into text, for wrapping a
// plain-text body as HTML.
//
// The rich text editor interprets whatever it is given, so a body typed in the
// plain-text tab and then moved across has to arrive as text rather than as
// markup. Without this, a message containing "<b>" would come back with the tags
// interpreted and a line that was indented by spaces would come back indented by
// a tab.
function escapeHtml(value: string): string {
  return value
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;');
}

// One file the composer will attach, read as a data URL the server accepts.
interface AttachmentItem {
  name: string;
  size: number;
  mime: string;
  content: string;
}

// The detach channel: two same-origin composer windows hand a message between
// them over it. Attachments ride along as data URLs, which is why the transport
// is a BroadcastChannel and not the URL or session storage — both are far too
// small for a message carrying a multi-megabyte file.
const DETACH_CHANNEL = 'linchange-compose-detach';

// DetachedComposeState is a whole composer in one object: everything needed to
// continue the message in another window — recipients, bodies, attachments, the
// threading headers and the draft id the autosave keeps replacing.
interface DetachedComposeState {
  from: string;
  mailbox: string;
  to: Address[];
  cc: Address[];
  bcc: Address[];
  toInput: string;
  ccInput: string;
  bccInput: string;
  subject: string;
  body: string;
  bodyHtml: string;
  format: 'html' | 'text';
  attachments: AttachmentItem[];
  stagedLinks: Array<{ name: string; url: string }>;
  inReplyTo: string;
  references: string[];
  replyLabel: string;
  assistantMessageId?: number;
  assistantMailbox?: string;
  draftID: number;
}

// InviteCandidate is one event offered in the invitation picker: enough to
// fetch its invitation and to say who is already going.
interface InviteCandidate {
  calendarId: number;
  eventId: number;
  summary: string;
  start: string;
  attendees: string[];
}

// blobToDataUrl renders a fetched file the way a chosen file arrives, so an
// invitation attachment travels through the same path as every other one.
function blobToDataUrl(blob: Blob): Promise<string> {
  return new Promise((resolve, reject) => {
    const fr = new FileReader();
    fr.onload = () => resolve(String(fr.result));
    fr.onerror = () => reject(fr.error ?? new Error('could not read the invitation'));
    fr.readAsDataURL(blob);
  });
}

// dataUrlToBlob decodes the data URL an attachment is held as. The composer
// keeps files as data URLs because the server accepts them; when the total
// crosses the link threshold the same bytes are uploaded to the drive.
function dataUrlToBlob(content: string): Blob {
  const comma = content.indexOf(',');
  const header = comma >= 0 ? content.slice(5, comma) : '';
  const mime = header.split(';')[0] || 'application/octet-stream';
  const body = comma >= 0 ? content.slice(comma + 1) : content;
  const binary = atob(body);
  const bytes = new Uint8Array(binary.length);
  for (let i = 0; i < binary.length; i++) bytes[i] = binary.charCodeAt(i);
  return new Blob([bytes], { type: mime });
}

// inviteFileName keeps a title that may contain punctuation or non-Latin
// letters out of the filename, without losing the part that identifies it.
function inviteFileName(summary: string): string {
  const base = summary
    .replace(/[\\/:*?"<>|]+/g, ' ')
    .replace(/\s+/g, ' ')
    .trim()
    .slice(0, 60);
  return `${base || 'invitation'}.ics`;
}

// mailAttachFileName names an attached message after its subject, with the
// characters no file name may carry replaced, and falls back to the message id
// when the subject is empty or entirely punctuation.
function mailAttachFileName(subject: string | undefined, id: number): string {
  const base = (subject ?? '')
    .replace(/[\\/:*?"<>|\r\n]+/g, ' ')
    .replace(/\s+/g, ' ')
    .trim()
    .slice(0, 80);
  return `${base || `message-${id}`}.eml`;
}

// uniqueAttachmentName keeps attachment names distinct, because the composer's
// attachment list tracks them by name: two messages with the same subject get
// a numeric suffix rather than a duplicate-key error.
function uniqueAttachmentName(taken: string[], name: string): string {
  if (!taken.includes(name)) return name;
  const dot = name.lastIndexOf('.');
  const base = dot > 0 ? name.slice(0, dot) : name;
  const ext = dot > 0 ? name.slice(dot) : '';
  for (let i = 2; i <= 1000; i++) {
    const candidate = `${base} (${i})${ext}`;
    if (!taken.includes(candidate)) return candidate;
  }
  return `${base} (${Date.now()})${ext}`;
}

// The composer: From (the user plus their send-as aliases), To/Cc/Bcc with a
// plain-text preview so a mistyped recipient is visible before it is sent, a
// body, and files. Replies and forwards arrive pre-filled through the
// ComposeTarget service and are consumed once.
@Component({
  selector: 'app-mail-compose',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [FormsModule, MailIcon, RichTextEditorComponent, ContactDialogComponent, AiAssistantComponent],
  // A pane composer fills the mail view's right pane; a page composer is a
  // plain block and centres its own column.
  host: {
    class: 'min-h-0 min-w-0',
    '[class.flex]': 'paneMode',
    '[class.flex-1]': 'paneMode',
    '[class.flex-col]': 'paneMode',
  },
  template: `
    <main
      [class]="
        paneMode
          ? 'min-h-0 flex-1 overflow-y-auto px-4 py-4'
          : 'mx-auto max-w-4xl px-6 py-8'
      "
    >
      @if (detached()) {
        <!-- The message lives in the new window now; this one only says so, and
             covers the form so nothing here can edit or send a second copy. -->
        <div class="fixed inset-0 z-50 flex items-center justify-center bg-slate-900/40 p-4">
          <div class="w-full max-w-sm rounded-2xl bg-white p-6 text-center shadow-xl ring-1 ring-slate-200">
            <h2 class="text-base font-semibold text-slate-900" i18n="@@mailCompose.detached-title">
              This message is open in another window
            </h2>
            <p class="mt-2 text-sm text-slate-600" i18n="@@mailCompose.detached-body">
              Keep writing there — this window is no longer editing the message. You can close it.
            </p>
            <button
              type="button"
              class="mt-4 rounded-lg bg-slate-800 px-4 py-2 text-sm font-medium text-white hover:bg-slate-900"
              (click)="cancel()"
              i18n="@@mailCompose.detached-close"
            >
              Close this window
            </button>
          </div>
        </div>
      }
      <div class="flex items-center justify-between gap-3">
        <h1 class="text-lg font-semibold text-slate-900">{{ replyLabel() || 'New message' }}</h1>
        <div class="flex items-center gap-2">
          <button
            i18n="@@mailCompose.assistant"
            type="button"
            class="rounded-lg border px-3 py-1.5 text-sm font-medium transition"
            [class.border-slate-300]="!showAssistant()"
            [class.text-slate-700]="!showAssistant()"
            [class.hover:bg-slate-100]="!showAssistant()"
            [class.border-brand-600]="showAssistant()"
            [class.text-brand-700]="showAssistant()"
            [class.bg-brand-50]="showAssistant()"
            data-testid="compose-assistant"
            (click)="showAssistant.update((open) => !open)"
          >
            Assistant
          </button>
          <button
            i18n="@@mailCompose.detach"
            type="button"
            class="rounded-lg border border-slate-300 px-3 py-1.5 text-sm font-medium text-slate-700 transition hover:bg-slate-100"
            title="Move this message to a separate window"
            (click)="detach()"
          >
            Detach
          </button>
          <button i18n="@@mailCompose.close"
            class="rounded-lg border border-slate-300 px-3 py-1.5 text-sm font-medium text-slate-700 transition hover:bg-slate-100"
            (click)="cancel()"
          >
            Close
          </button>
        </div>
      </div>

      <form class="mt-4 rounded-xl border border-slate-200 bg-white p-5" (ngSubmit)="send()">
        <div class="space-y-4">
          <div class="flex flex-wrap items-center gap-3 text-sm">
            <label i18n="@@mailCompose.from" class="w-20 shrink-0 text-right font-medium text-slate-600" for="mc-from">From</label>
            <select
              id="mc-from"
              name="from"
              class="rounded-lg border border-slate-300 px-3 py-1.5 text-sm focus:border-brand-500 focus:outline-none"
              [ngModel]="from"
              (ngModelChange)="onFromChange($event)"
            >
              @for (a of sendableAddresses(); track a) {
                <option [value]="a">{{ a }}</option>
              }
            </select>
            @if (senderNotice()) {
              <div
                class="flex flex-1 flex-wrap items-center gap-2 rounded-lg border border-amber-300 bg-amber-50 px-3 py-1.5 text-xs text-amber-900"
                role="status"
              >
                <span>
                  You were writing as {{ senderNotice() }} — that sender is no longer available.
                  Your draft is kept.
                </span>
                <button
                  type="button"
                  class="rounded border border-amber-400 px-2 py-0.5 font-medium transition hover:bg-amber-100"
                  (click)="confirmSender()"
                >
                  Send as {{ myAddress() }}
                </button>
              </div>
            }
          </div>

          <div class="flex flex-wrap items-start gap-3 text-sm">
            <label class="w-20 shrink-0 pt-2 text-right font-medium text-slate-600" for="mc-to">To</label>
            <div class="min-w-0 flex-1">
              <div class="relative">
                <div class="flex flex-wrap items-center gap-1.5 rounded-lg border border-slate-300 px-2 py-1.5 focus-within:border-brand-500 focus-within:ring-2 focus-within:ring-brand-100">
                  @for (a of to(); track a.address) {
                    <span
                      class="inline-flex max-w-full cursor-default items-center gap-1 rounded bg-slate-100 px-2 py-0.5 text-xs text-slate-700"
                      (contextmenu)="onRecipientChip($event, a)"
                    >
                      <span class="truncate" [title]="addressLabel(a)">{{ a.name || a.address }}</span>
                      <button
                        type="button"
                        class="shrink-0 rounded px-0.5 text-slate-500 hover:text-rose-600"
                        [attr.aria-label]="'Remove ' + addressLabel(a)"
                        (click)="removeRecipient('to', a.address)"
                      >×</button>
                    </span>
                  }
                  <input
                    id="mc-to"
                    name="to"
                    class="min-w-[12rem] flex-1 border-0 bg-transparent px-1 py-0.5 text-sm focus:outline-none focus:ring-0"
                    placeholder="name@example.com"
                    autocomplete="off"
                    [(ngModel)]="toInput"
                    (focus)="onRecipientFocus('to')"
                    (input)="onRecipientInput('to', $event)"
                    (keydown)="onRecipientKeydown('to', $event)"
                    (blur)="commitRecipient('to')"
                  />
                </div>
                @if (recipientField() === 'to' && recipientSuggestions().length > 0) {
                  <ul class="absolute left-0 right-0 top-full z-30 mt-1 max-h-56 overflow-auto rounded-lg border border-slate-200 bg-white py-1 shadow-lg">
                    @for (c of recipientSuggestions(); track c.address) {
                      <li>
                        <button
                          type="button"
                          class="flex w-full items-center gap-2 px-3 py-1.5 text-left text-sm hover:bg-slate-50"
                          (mousedown)="$event.preventDefault(); addSuggestion('to', c)"
                        >
                          <span class="min-w-0 flex-1 truncate">{{ c.displayName || c.address }}</span>
                          @if (c.displayName) {
                            <span class="shrink-0 truncate text-xs text-slate-400">{{ c.address }}</span>
                          }
                        </button>
                      </li>
                    }
                  </ul>
                }
              </div>
              @if (hasInvalid(toInput)) {
                <p i18n="@@mailCompose.that-is-not-an-address" class="mt-1 text-xs text-rose-600">
                  That is not an address yet. Press Tab, comma or Enter to keep typing.
                </p>
              }
            </div>
          </div>

          <div class="flex flex-wrap items-start gap-3 text-sm">
            <label class="w-20 shrink-0 pt-2 text-right font-medium text-slate-600" for="mc-cc">Cc</label>
            <div class="min-w-0 flex-1">
              <div class="relative">
                <div class="flex flex-wrap items-center gap-1.5 rounded-lg border border-slate-300 px-2 py-1.5 focus-within:border-brand-500 focus-within:ring-2 focus-within:ring-brand-100">
                  @for (a of cc(); track a.address) {
                    <span
                      class="inline-flex max-w-full cursor-default items-center gap-1 rounded bg-slate-100 px-2 py-0.5 text-xs text-slate-700"
                      (contextmenu)="onRecipientChip($event, a)"
                    >
                      <span class="truncate" [title]="addressLabel(a)">{{ a.name || a.address }}</span>
                      <button
                        type="button"
                        class="shrink-0 rounded px-0.5 text-slate-500 hover:text-rose-600"
                        [attr.aria-label]="'Remove ' + addressLabel(a)"
                        (click)="removeRecipient('cc', a.address)"
                      >×</button>
                    </span>
                  }
                  <input
                    id="mc-cc"
                    name="cc"
                    class="min-w-[12rem] flex-1 border-0 bg-transparent px-1 py-0.5 text-sm focus:outline-none focus:ring-0"
                    placeholder="name@example.com"
                    autocomplete="off"
                    [(ngModel)]="ccInput"
                    (focus)="onRecipientFocus('cc')"
                    (input)="onRecipientInput('cc', $event)"
                    (keydown)="onRecipientKeydown('cc', $event)"
                    (blur)="commitRecipient('cc')"
                  />
                </div>
                @if (recipientField() === 'cc' && recipientSuggestions().length > 0) {
                  <ul class="absolute left-0 right-0 top-full z-30 mt-1 max-h-56 overflow-auto rounded-lg border border-slate-200 bg-white py-1 shadow-lg">
                    @for (c of recipientSuggestions(); track c.address) {
                      <li>
                        <button
                          type="button"
                          class="flex w-full items-center gap-2 px-3 py-1.5 text-left text-sm hover:bg-slate-50"
                          (mousedown)="$event.preventDefault(); addSuggestion('cc', c)"
                        >
                          <span class="min-w-0 flex-1 truncate">{{ c.displayName || c.address }}</span>
                          @if (c.displayName) {
                            <span class="shrink-0 truncate text-xs text-slate-400">{{ c.address }}</span>
                          }
                        </button>
                      </li>
                    }
                  </ul>
                }
              </div>
              @if (hasInvalid(ccInput)) {
                <p i18n="@@mailCompose.that-is-not-an-address-2" class="mt-1 text-xs text-rose-600">
                  That is not an address yet. Press Tab, comma or Enter to keep typing.
                </p>
              }
            </div>
          </div>

          <div class="flex flex-wrap items-start gap-3 text-sm">
            <label i18n="@@mailCompose.bcc" class="w-20 shrink-0 pt-2 text-right font-medium text-slate-600" for="mc-bcc">Bcc</label>
            <div class="min-w-0 flex-1">
              <div class="relative">
                <div class="flex flex-wrap items-center gap-1.5 rounded-lg border border-slate-300 px-2 py-1.5 focus-within:border-brand-500 focus-within:ring-2 focus-within:ring-brand-100">
                  @for (a of bcc(); track a.address) {
                    <span
                      class="inline-flex max-w-full cursor-default items-center gap-1 rounded bg-slate-100 px-2 py-0.5 text-xs text-slate-700"
                      (contextmenu)="onRecipientChip($event, a)"
                    >
                      <span class="truncate" [title]="addressLabel(a)">{{ a.name || a.address }}</span>
                      <button
                        type="button"
                        class="shrink-0 rounded px-0.5 text-slate-500 hover:text-rose-600"
                        [attr.aria-label]="'Remove ' + addressLabel(a)"
                        (click)="removeRecipient('bcc', a.address)"
                      >×</button>
                    </span>
                  }
                  <input
                    id="mc-bcc"
                    name="bcc"
                    class="min-w-[12rem] flex-1 border-0 bg-transparent px-1 py-0.5 text-sm focus:outline-none focus:ring-0"
                    placeholder="name@example.com"
                    autocomplete="off"
                    [(ngModel)]="bccInput"
                    (focus)="onRecipientFocus('bcc')"
                    (input)="onRecipientInput('bcc', $event)"
                    (keydown)="onRecipientKeydown('bcc', $event)"
                    (blur)="commitRecipient('bcc')"
                  />
                </div>
                @if (recipientField() === 'bcc' && recipientSuggestions().length > 0) {
                  <ul class="absolute left-0 right-0 top-full z-30 mt-1 max-h-56 overflow-auto rounded-lg border border-slate-200 bg-white py-1 shadow-lg">
                    @for (c of recipientSuggestions(); track c.address) {
                      <li>
                        <button
                          type="button"
                          class="flex w-full items-center gap-2 px-3 py-1.5 text-left text-sm hover:bg-slate-50"
                          (mousedown)="$event.preventDefault(); addSuggestion('bcc', c)"
                        >
                          <span class="min-w-0 flex-1 truncate">{{ c.displayName || c.address }}</span>
                          @if (c.displayName) {
                            <span class="shrink-0 truncate text-xs text-slate-400">{{ c.address }}</span>
                          }
                        </button>
                      </li>
                    }
                  </ul>
                }
              </div>
              @if (hasInvalid(bccInput)) {
                <p i18n="@@mailCompose.that-is-not-an-address-3" class="mt-1 text-xs text-rose-600">
                  That is not an address yet. Press Tab, comma or Enter to keep typing.
                </p>
              }
            </div>
          </div>

          <!-- The address book: everyone with an address in the organization's
               domains. A list rather than a typeahead, because the point of an
               organization is that you should not have to remember who is in
               it. -->
          <div class="flex flex-wrap items-start gap-3 text-sm">
            <span i18n="@@mailCompose.contacts" class="w-20 shrink-0 pt-1.5 text-right font-medium text-slate-600">Contacts</span>
            <div class="min-w-0 flex-1">
              <button
                type="button"
                class="text-sm font-medium text-blue-600 hover:underline"
                (click)="openContacts()"
              >
                @if (showContacts()) { <span i18n="@@mailCompose.hide-contacts">Hide contacts</span> } @else { <span i18n="@@mailCompose.address-book">Address book</span> }
              </button>
              @if (showContacts()) {
                <div class="mt-2 rounded-lg border border-slate-200 bg-slate-50 p-3">
                  <input
                    type="search"
                    name="contactFilter"
                    class="w-full rounded-lg border border-slate-300 px-3 py-1.5 text-sm focus:border-brand-500 focus:outline-none"
                    i18n-placeholder="@@mailCompose.filter-by-name-or-address" placeholder="Filter by name or address"
                    [ngModel]="contactFilter()"
                    (ngModelChange)="contactFilter.set($event)"
                  />
                  @if (contactsLoading()) {
                    <p i18n="@@mailCompose.loading-contacts" class="mt-2 text-sm text-slate-500">Loading contacts…</p>
                  } @else if (matchingContacts().length === 0) {
                    <p i18n="@@mailCompose.nobody-matches-that" class="mt-2 text-sm text-slate-500">Nobody matches that.</p>
                  } @else {
                    <ul class="mt-2 max-h-56 space-y-1 overflow-auto">
                      @for (c of matchingContacts(); track c.address) {
                        <li>
                          <button
                            type="button"
                            class="flex w-full items-center gap-2 rounded px-2 py-1.5 text-left text-sm text-slate-700 transition hover:bg-white"
                            (click)="addRecipient(c.address)"
                          >
                            <span class="min-w-0 flex-1 truncate">{{ c.displayName || c.address }}</span>
                            <span class="shrink-0 truncate text-xs text-slate-400">{{ c.address }}</span>
                            <span class="shrink-0 rounded bg-slate-200 px-1.5 py-0.5 text-[10px] font-medium text-slate-600">
                              {{ c.source }}
                            </span>
                          </button>
                        </li>
                      }
                    </ul>
                  }
                </div>
              }
            </div>
          </div>

          <div class="flex flex-wrap items-center gap-3 text-sm">
            <label i18n="@@mailCompose.subject" class="w-20 shrink-0 text-right font-medium text-slate-600" for="mc-subject">Subject</label>
            <input
              id="mc-subject"
              name="subject"
              class="min-w-0 flex-1 rounded-lg border border-slate-300 px-3 py-1.5 text-sm focus:border-brand-500 focus:outline-none"
              [(ngModel)]="subject"
              (ngModelChange)="touchDraft()"
            />
          </div>

          <div class="flex flex-wrap items-center justify-between gap-3">
            <span i18n="@@mailCompose.message" class="text-sm font-medium text-slate-600">Message</span>
            <div class="flex items-center gap-3">
              @if (format() === 'html') {
                <button
                  type="button"
                  class="text-xs text-slate-500 hover:text-slate-800"
                  (click)="showPlainText.set(!showPlainText())"
                >
                  @if (showPlainText()) { <span i18n="@@mailCompose.hide-the-plain-text-version">Hide the plain text version</span> } @else { <span i18n="@@mailCompose.preview-the-plain-text-version">Preview the plain text version</span> }
                </button>
              }
              <div class="flex rounded-lg border border-slate-300 p-0.5 text-xs font-medium" role="group" aria-label="Message format">
                <button i18n="@@mailCompose.rich-text"
                  type="button"
                  class="rounded-md px-2.5 py-1 transition"
                  [class.bg-slate-100]="format() === 'html'"
                  [class.text-slate-900]="format() === 'html'"
                  [class.text-slate-500]="format() !== 'html'"
                  [attr.aria-pressed]="format() === 'html'"
                  (click)="setFormat('html')"
                >
                  Rich text
                </button>
                <button i18n="@@mailCompose.plain-text"
                  type="button"
                  class="rounded-md px-2.5 py-1 transition"
                  [class.bg-slate-100]="format() === 'text'"
                  [class.text-slate-900]="format() === 'text'"
                  [class.text-slate-500]="format() !== 'text'"
                  [attr.aria-pressed]="format() === 'text'"
                  (click)="setFormat('text')"
                >
                  Plain text
                </button>
              </div>
            </div>
          </div>

          @if (format() === 'html') {
            <app-rich-text-editor
              [html]="bodyHtml()"
              [placeholder]="'Write your message'"
              (htmlChange)="bodyHtml.set($event); touchDraft()"
            />
            @if (signatureLoading()) {
              <p i18n="@@mailCompose.loading-signature" class="text-xs text-slate-500 mt-2">Loading signature…</p>
            } @else if (signatureHtml()) {
              <div class="mt-3 rounded-lg border border-slate-200 bg-slate-50">
                <p class="px-3 py-2 text-xs font-medium text-slate-500 border-b border-slate-200">Your signature (appended on send)</p>
                <div class="px-3 py-2 text-sm text-slate-700" [innerHTML]="signatureHtml()"></div>
              </div>
            }
            @if (showPlainText()) {
              <!-- What a recipient who cannot render HTML will read. Shown
                   because the two parts are sent together and the user cannot
                   otherwise tell what the second one says. -->
              <div class="rounded-lg border border-dashed border-slate-300 bg-slate-50 px-3 py-2">
                <p i18n="@@mailCompose.plain-text-version-as-they" class="mb-1 text-xs font-medium text-slate-500">Plain text version, as they will see it</p>
                <pre class="whitespace-pre-wrap text-xs text-slate-700">{{ plainTextAlternative() }}</pre>
              </div>
            }
          } @else {
            <textarea
              name="body"
              rows="12"
              class="w-full rounded-lg border border-slate-300 px-3 py-2 text-sm focus:border-brand-500 focus:outline-none"
              placeholder="Write your message"
              [(ngModel)]="body"
              (ngModelChange)="touchDraft()"
            ></textarea>
          }

          <div>
            <div class="flex flex-wrap items-center gap-4">
              <label class="cursor-pointer text-sm font-medium text-blue-600 hover:underline">
                Attach file(s)
                <input type="file" class="hidden" multiple (change)="addFiles($event)" />
              </label>
              <button i18n="@@mailCompose.choose-from-files"
                type="button"
                class="text-sm font-medium text-blue-600 hover:underline"
                (click)="openFilePicker()"
              >
                Choose from Files
              </button>
              <button i18n="@@mailCompose.attach-mail"
                type="button"
                class="text-sm font-medium text-blue-600 hover:underline"
                (click)="openMailAttachPicker()"
              >
                Attach email
              </button>
              <!-- An invitation is a file whose content the composer cannot
                   write itself: the server builds it from the stored event so
                   that the organizer, the sequence and the UID match what every
                   calendar client already holds. -->
              <button i18n="@@mailCompose.insert-invite"
                type="button"
                class="text-sm font-medium text-blue-600 hover:underline"
                (click)="openInvitePicker()"
              >
                Insert invite
              </button>
            </div>
            @if (showInvite()) {
              <!-- The picker is a modal with two ways to an invitation: pick one of
                   the upcoming appointments, or write a new event here and have it
                   created in the calendar and attached as the invitation. -->
              <div class="fixed inset-0 z-40 flex items-center justify-center bg-slate-900/40 p-4" (click)="closeInvitePicker()">
                <div class="max-h-[85vh] w-full max-w-lg overflow-auto rounded-2xl bg-white p-4 shadow-xl" (click)="$event.stopPropagation()">
                  <div class="mb-3 flex items-start justify-between gap-3">
                    <h2 i18n="@@mailCompose.insert-invitation" class="text-sm font-semibold text-slate-800">Insert invitation</h2>
                    <button i18n="@@mailCompose.close-2" type="button" class="rounded px-2 py-1 text-sm text-slate-500 hover:bg-slate-100" (click)="closeInvitePicker()">Close</button>
                  </div>
                  <div class="mb-3 flex gap-1 rounded-lg bg-slate-100 p-1">
                    <button i18n="@@mailCompose.search-appointments" type="button" class="flex-1 rounded-md px-3 py-1.5 text-sm font-medium transition"
                      [class.bg-white]="inviteMode() === 'search'" [class.text-slate-800]="inviteMode() === 'search'" [class.text-slate-500]="inviteMode() !== 'search'"
                      (click)="setInviteMode('search')">Search appointments</button>
                    <button i18n="@@mailCompose.create-from-scratch" type="button" class="flex-1 rounded-md px-3 py-1.5 text-sm font-medium transition"
                      [class.bg-white]="inviteMode() === 'new'" [class.text-slate-800]="inviteMode() === 'new'" [class.text-slate-500]="inviteMode() !== 'new'"
                      (click)="setInviteMode('new')">Create from scratch</button>
                  </div>
                  @if (inviteMode() === 'search') {
                    <input
                      type="search"
                      name="inviteQuery"
                      [ngModel]="inviteQuery()"
                      (ngModelChange)="inviteQuery.set($event)"
                      i18n-placeholder="@@mailCompose.search-upcoming-appointments-by-title" placeholder="Search upcoming appointments by title or date…"
                      class="mb-3 w-full rounded-lg border border-slate-300 px-3 py-2 text-sm"
                    />
                    @if (inviteLoading()) {
                      <p i18n="@@mailCompose.loading-your-upcoming-events" class="text-sm text-slate-500">Loading your upcoming events…</p>
                    } @else if (filteredInviteEvents().length === 0) {
                      <p class="text-sm text-slate-500">
                        @if (inviteQuery().trim()) { <span i18n="@@mailCompose.no-upcoming-appointment-matches-that">No upcoming appointment matches that search.</span> } @else { <span i18n="@@mailCompose.nothing-is-coming-up-in">Nothing is coming up in the next two months. Create one with the other tab, or in your calendar.</span> }
                      </p>
                    } @else {
                      <p i18n="@@mailCompose.attach-an-event-as-an" class="mb-2 text-xs font-medium text-slate-500">
                        Attach an event as an invitation. Recipients whose mail client understands it
                        will be able to accept.
                      </p>
                      <ul class="max-h-64 space-y-1 overflow-auto">
                        @for (ev of filteredInviteEvents(); track ev.eventId) {
                          <li>
                            <button
                              type="button"
                              class="flex w-full items-center gap-3 rounded px-2 py-1.5 text-left text-sm text-slate-700 transition hover:bg-slate-50"
                              (click)="insertInvite(ev)"
                            >
                              <span class="w-40 shrink-0 text-xs text-slate-500">{{ formatWhen(ev.start) }}</span>
                              <span class="min-w-0 flex-1 truncate">{{ ev.summary }}</span>
                              <span i18n="@@mailCompose.ev-attendees-length-invited" class="shrink-0 text-xs text-slate-400">{{ ev.attendees.length }} invited</span>
                            </button>
                          </li>
                        }
                      </ul>
                    }
                  } @else {
                    <p i18n="@@mailCompose.the-event-is-created-in" class="mb-3 text-xs text-slate-500">
                      The event is created in your default calendar and attached here as an
                      invitation, so recipients can accept it.
                    </p>
                    <div class="space-y-3">
                      <label class="block">
                        <span i18n="@@mailCompose.title" class="mb-1 block text-xs font-medium text-slate-600">Title</span>
                        <input type="text" name="inviteTitle" [(ngModel)]="inviteNew.title"
                          class="w-full rounded-lg border border-slate-300 px-3 py-2 text-sm" />
                      </label>
                      <div class="grid grid-cols-3 gap-2">
                        <label class="block">
                          <span i18n="@@mailCompose.date" class="mb-1 block text-xs font-medium text-slate-600">Date</span>
                          <input type="date" name="inviteDate" [(ngModel)]="inviteNew.date"
                            class="w-full rounded-lg border border-slate-300 px-2 py-1.5 text-sm" />
                        </label>
                        <label class="block">
                          <span i18n="@@mailCompose.starts" class="mb-1 block text-xs font-medium text-slate-600">Starts</span>
                          <input type="time" name="inviteStart" [(ngModel)]="inviteNew.start"
                            class="w-full rounded-lg border border-slate-300 px-2 py-1.5 text-sm" />
                        </label>
                        <label class="block">
                          <span i18n="@@mailCompose.ends" class="mb-1 block text-xs font-medium text-slate-600">Ends</span>
                          <input type="time" name="inviteEnd" [(ngModel)]="inviteNew.end"
                            class="w-full rounded-lg border border-slate-300 px-2 py-1.5 text-sm" />
                        </label>
                      </div>
                      <label class="block">
                        <span class="mb-1 block text-xs font-medium text-slate-600">Location (optional)</span>
                        <input type="text" name="inviteLocation" [(ngModel)]="inviteNew.location"
                          class="w-full rounded-lg border border-slate-300 px-3 py-2 text-sm" />
                      </label>
                      <label class="flex items-start gap-2 rounded-lg border border-slate-200 p-3">
                        <input
                          type="checkbox"
                          name="inviteAsMeeting"
                          class="mt-0.5 h-4 w-4 rounded border-slate-300 text-brand-600 focus:ring-brand-500"
                          [ngModel]="inviteAsMeeting()"
                          (ngModelChange)="inviteAsMeeting.set($event)"
                        />
                        <span>
                          <span class="text-sm font-medium text-slate-700" i18n="@@mailCompose.inviteAsMeeting"
                            >Create as a meeting</span
                          >
                          <span class="block text-xs text-slate-400" i18n="@@mailCompose.inviteAsMeetingHint">
                            Adds a joinable room with its own link. This mail carries the
                            invitation — the server does not mail a separate one.
                          </span>
                        </span>
                      </label>
                      <button type="button" [disabled]="inviteCreating() || !inviteNew.title.trim() || !inviteNew.date || !inviteNew.start || !inviteNew.end"
                        class="rounded-lg bg-blue-600 px-3 py-2 text-sm font-medium text-white disabled:opacity-50"
                        (click)="createInviteFromScratch()">
                        @if (inviteCreating()) {
                          <span i18n="@@mailCompose.creating">Creating…</span>
                        } @else {
                          <span i18n="@@mailCompose.createEventAndInsert">Create event and insert invitation</span>
                        }
                      </button>
                    </div>
                  }
                </div>
              </div>
            }
            @if (attachments().length > 0) {
              <div class="mt-2 flex flex-wrap gap-2">
                @for (a of attachments(); track a.name) {
                  <span
                    class="flex items-center gap-2 rounded-lg border border-slate-200 bg-slate-50 px-3 py-1.5 text-sm"
                  >
                    <app-mail-icon name="clip" class="text-slate-400" />
                    <span class="max-w-56 truncate">{{ a.name }}</span>
                    <span class="text-xs text-slate-400">{{ formatBytes(a.size) }}</span>
                    <button
                      type="button"
                      class="text-slate-400 transition hover:text-rose-600"
                      title="Remove"
                      (click)="removeAttachment(a)"
                    >
                      <app-mail-icon name="x" [size]="12" />
                    </button>
                  </span>
                }
              </div>
              @if (attachmentBytes() > attachmentLimit()) {
                <p class="mt-2 rounded-lg border border-amber-200 bg-amber-50 px-3 py-2 text-xs text-amber-900">
                  The attachments total {{ formatBytes(attachmentBytes()) }}, over the {{ formatBytes(attachmentLimit()) }} limit.
                  They will be stored in Files and the message will carry public links instead of the files.
                </p>
              }
            }

            @if (pickerOpen()) {
              <div class="fixed inset-0 z-40 flex items-center justify-center bg-slate-900/40 p-4" (click)="closeFilePicker()">
                <div class="max-h-[80vh] w-full max-w-2xl overflow-auto rounded-2xl bg-white p-4 shadow-xl" (click)="$event.stopPropagation()">
                  <div class="flex items-center justify-between gap-3">
                    <div>
                      <h2 i18n="@@mailCompose.choose-a-file-from-files" class="text-base font-semibold text-slate-900">Choose a file from Files</h2>
                      <p class="mt-0.5 text-xs text-slate-500">The file is attached from your drive; it is not moved.</p>
                    </div>
                    <button i18n="@@mailCompose.close-3" type="button" (click)="closeFilePicker()" class="rounded px-2 py-1 text-sm text-slate-500 hover:bg-slate-100">Close</button>
                  </div>
                  <div class="mt-3 flex flex-wrap items-center gap-2 border-b border-slate-100 pb-2 text-sm text-slate-600">
                    <button type="button" (click)="pickerUp()" class="rounded border border-slate-300 px-2 py-1 text-slate-700 hover:bg-slate-50">⬆️ Up</button>
                    @if (pickerView()?.folder; as folder) { <span class="font-medium text-slate-900">{{ folder.name }}</span> }
                  </div>
                  @if (pickerLoading()) {
                    <p i18n="@@mailCompose.loading-files" class="py-6 text-center text-sm text-slate-500">Loading files…</p>
                  } @else if (pickerView(); as pv) {
                    @if ((pv.folders ?? []).length === 0 && (pv.files ?? []).length === 0) {
                      <p i18n="@@mailCompose.this-folder-is-empty" class="py-6 text-center text-sm text-slate-400">This folder is empty.</p>
                    } @else {
                      <ul class="divide-y divide-slate-100">
                        @for (folder of (pv.folders ?? []); track folder.id) {
                          <li>
                            <button type="button" (click)="pickerOpenFolder(folder.id)" class="flex w-full items-center gap-2 py-2 text-left text-sm text-slate-700 hover:bg-slate-50">
                              <span aria-hidden="true">📁</span><span class="truncate">{{ folder.name }}</span>
                            </button>
                          </li>
                        }
                        @for (file of (pv.files ?? []); track file.id) {
                          <li>
                            <button type="button" (click)="chooseDriveFile(file)" class="flex w-full items-center gap-2 py-2 text-left text-sm text-slate-700 hover:bg-slate-50">
                              <span aria-hidden="true">{{ fileIconForPicker(file) }}</span>
                              <span class="min-w-0 flex-1 truncate">{{ file.name }}</span>
                              <span class="text-xs text-slate-400">{{ formatBytes(file.size) }}</span>
                            </button>
                          </li>
                        }
                      </ul>
                    }
                  }
                </div>
              </div>
            }
            @if (mailAttachOpen()) {
              <div class="fixed inset-0 z-40 flex items-center justify-center bg-slate-900/40 p-4" (click)="closeMailAttachPicker()">
                <div class="max-h-[80vh] w-full max-w-2xl overflow-auto rounded-2xl bg-white p-4 shadow-xl" (click)="$event.stopPropagation()">
                  <div class="flex items-center justify-between gap-3">
                    <div>
                      <h2 i18n="@@mailCompose.attach-mail-title" class="text-base font-semibold text-slate-900">Attach email</h2>
                      <p class="mt-0.5 text-xs text-slate-500" i18n="@@mailCompose.attach-mail-hint">Pick messages to attach as .eml files; they are copied, not moved.</p>
                    </div>
                    <button i18n="@@mailCompose.close-4" type="button" (click)="closeMailAttachPicker()" class="rounded px-2 py-1 text-sm text-slate-500 hover:bg-slate-100">Close</button>
                  </div>
                  <div class="mt-3 flex flex-wrap items-center gap-2">
                    <select
                      class="rounded-lg border border-slate-300 px-2 py-1.5 text-sm"
                      aria-label="Folder to attach from"
                      [ngModel]="mailAttachFolderId()"
                      (ngModelChange)="onMailAttachFolder($event)"
                    >
                      @for (f of mailAttachFolders(); track f.id) {
                        <option [ngValue]="f.id">{{ f.name }}</option>
                      }
                    </select>
                    <input
                      type="search"
                      class="min-w-40 flex-1 rounded-lg border border-slate-300 px-2 py-1.5 text-sm"
                      placeholder="Search messages…"
                      aria-label="Search messages to attach"
                      [ngModel]="mailAttachQuery()"
                      (ngModelChange)="onMailAttachQuery($event)"
                      (keydown.enter)="loadMailAttachMessages()"
                    />
                    <button type="button" class="rounded-lg border border-slate-300 px-3 py-1.5 text-sm text-slate-700 hover:bg-slate-50" (click)="loadMailAttachMessages()" i18n="@@mailCompose.attach-mail-search">Search</button>
                  </div>
                  @if (mailAttachLoading()) {
                    <p i18n="@@mailCompose.attach-mail-loading" class="py-6 text-center text-sm text-slate-500">Loading messages…</p>
                  } @else if (mailAttachMessages().length === 0) {
                    <p i18n="@@mailCompose.attach-mail-empty" class="py-6 text-center text-sm text-slate-400">No messages here.</p>
                  } @else {
                    <ul class="mt-2 divide-y divide-slate-100">
                      @for (m of mailAttachMessages(); track m.id) {
                        <li>
                          <label class="flex cursor-pointer items-start gap-2 py-2 hover:bg-slate-50">
                            <input
                              type="checkbox"
                              class="mt-1"
                              [checked]="mailAttachSelected().has(m.id)"
                              (change)="toggleMailAttachSelect(m.id)"
                            />
                            <span class="min-w-0 flex-1">
                              <span class="block truncate text-sm text-slate-900">{{ m.subject || '(no subject)' }}</span>
                              <span class="block truncate text-xs text-slate-500">{{ m.from_name || m.from }} · {{ formatDate(m.date) }}</span>
                              @if (m.snippet) {
                                <span class="block truncate text-xs text-slate-400">{{ m.snippet }}</span>
                              }
                            </span>
                            <span class="shrink-0 text-xs text-slate-400">{{ formatBytes(m.size) }}</span>
                          </label>
                        </li>
                      }
                    </ul>
                  }
                  <div class="mt-3 flex items-center justify-end gap-2 border-t border-slate-100 pt-3">
                    <span class="mr-auto text-xs text-slate-500">{{ mailAttachSelected().size }} selected</span>
                    <button type="button" class="rounded-lg border border-slate-300 px-3 py-1.5 text-sm text-slate-700 hover:bg-slate-50" (click)="closeMailAttachPicker()" i18n="@@mailCompose.cancel-2">Cancel</button>
                    <button
                      type="button"
                      class="rounded-lg bg-brand-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-brand-700 disabled:opacity-50"
                      [disabled]="mailAttachSelected().size === 0 || mailAttachBusy()"
                      (click)="attachSelectedMails()"
                    >
                      @if (mailAttachBusy()) { <span i18n="@@mailCompose.attach-mail-attaching">Attaching…</span> } @else { <span i18n="@@mailCompose.attach-mail-attach">Attach</span> }
                    </button>
                  </div>
                </div>
              </div>
            }
          </div>

          @if (error()) {
            <p class="rounded-lg border border-rose-200 bg-rose-50 px-3 py-2 text-sm text-rose-800">{{ error() }}</p>
          }

          <div class="flex flex-wrap items-center gap-2 border-t border-slate-200 pt-4">
            <button
              type="submit"
              [disabled]="busy()"
              class="flex items-center gap-2 rounded-lg bg-brand-600 px-4 py-2 text-sm font-medium text-white transition hover:bg-brand-700 disabled:cursor-not-allowed disabled:opacity-50"
            >
              <app-mail-icon name="send" /> @if (busy()) { <span i18n="@@mailCompose.sending">Sending…</span> } @else { <span i18n="@@mailCompose.send">Send</span> }
            </button>
            <button
              type="button"
              (click)="saveDraft()"
              [disabled]="saving()"
              class="rounded-lg border border-slate-300 px-4 py-2 text-sm font-medium text-slate-700 transition hover:bg-slate-100 disabled:opacity-50"
            >
              @if (saving()) { <span i18n="@@mailCompose.saving">Saving…</span> } @else { <span i18n="@@mailCompose.save-draft">Save draft</span> }
            </button>
            <button i18n="@@mailCompose.discard" type="button" (click)="cancel()" class="px-2 py-2 text-sm font-medium text-slate-500 hover:text-slate-700">
              Discard
            </button>
            <button i18n="@@mailCompose.edit-signature"
              type="button"
              (click)="editSignature()"
              class="ml-auto px-2 py-2 text-sm font-medium text-slate-500 hover:text-slate-700"
              title="Edit the text and images appended to everything you send"
            >
              Edit signature
            </button>
          </div>
        </div>
      </form>

      @if (draftToast()) {
        <div class="fixed bottom-4 right-4 z-50 rounded-lg bg-emerald-600 px-4 py-2 text-sm font-medium text-white shadow-lg" role="status">
          <span i18n="@@mail.draftSaved">Message saved to Drafts.</span>
        </div>
      }

      @if (chipMenu(); as menu) {
        <!-- Right-click on a recipient chip: the backdrop dismisses the menu
             wherever the next click or right-click lands, and the menu itself
             offers the one thing this address needs — to be shown, when it is
             already a card, or saved, when it is not. -->
        <div
          class="fixed inset-0 z-40"
          data-testid="chip-menu-backdrop"
          (click)="closeChipMenu()"
          (contextmenu)="$event.preventDefault(); closeChipMenu()"
        ></div>
        <div
          class="fixed z-50 min-w-48 rounded-lg border border-slate-200 bg-white py-1 shadow-xl"
          role="menu"
          [style.left.px]="menu.x"
          [style.top.px]="menu.y"
        >
          @if (menu.known) {
            <button
              type="button"
              role="menuitem"
              data-testid="chip-show-contact"
              class="flex w-full items-center gap-2 px-3 py-1.5 text-left text-sm text-slate-700 hover:bg-slate-50"
              i18n="@@contacts.showContact"
              (click)="showChipContact()"
            >
              Show contact
            </button>
          }
          @if (!menu.known) {
            <button
              type="button"
              role="menuitem"
              data-testid="chip-add-contact"
              class="flex w-full items-center gap-2 px-3 py-1.5 text-left text-sm text-slate-700 hover:bg-slate-50"
              i18n="@@contacts.addToContacts"
              (click)="addChipToContacts()"
            >
              Add to contacts
            </button>
          }
        </div>
      }

      @if (contactDialog(); as dialog) {
        <app-contact-dialog
          [mode]="dialog.mode"
          [address]="dialog.address"
          [name]="dialog.name"
          [contact]="dialog.contact"
          (saved)="onContactSaved()"
          (closed)="contactDialog.set(null)"
        />
      }

      @if (showAssistant()) {
        <!-- The assistant is tied by default to the message this composer was
             opened from: the reply or forward source, when there is one. -->
        <app-ai-assistant
          [contextMessageId]="assistantMessageId"
          [contextMailbox]="assistantMailbox"
          [contextLabel]="replyLabel() || subject"
          (closed)="showAssistant.set(false)"
        />
      }
    </main>
  `,
})
export class MailComposeComponent implements OnInit, OnDestroy {
  private readonly api = inject(MailApi);
  private readonly files = inject(FilesApi);
  private readonly router = inject(Router);
  private readonly route = inject(ActivatedRoute);
  private readonly auth = inject(AuthService);
  private readonly composeTarget = inject(ComposeTarget);
  private readonly calendarApi = inject(CalendarApi);
  private readonly meetingsApi = inject(MeetingsApi);
  private readonly contactsApi = inject(ContactsApi);

  from = '';
  readonly to = signal<Address[]>([]);
  readonly cc = signal<Address[]>([]);
  readonly bcc = signal<Address[]>([]);
  toInput = '';
  ccInput = '';
  bccInput = '';
  subject = '';
  // body is the plain-text body, and bodyHtml the rich-text one. Which of them
  // the message is composed in is format(), which starts as HTML: a user writing
  // a message is nearly always writing prose, and prose is what the rich-text
  // editor is for. The other one is kept in step so that switching format mid
  // message does not throw away what was written.
  body = '';
  bodyHtml = signal('');

  readonly format = signal<'html' | 'text'>('html');
  readonly showPlainText = signal(false);

  readonly aliases = signal<string[]>([]);
  readonly sharedMailboxes = signal<SharedMailbox[]>([]);
  // senderNotice names a From address that stopped being sendable while the
  // message was being composed — a grant changed under it, in this tab or
  // another. The draft is kept: the From address is the identity recipients
  // see, so it is not silently replaced. The user confirms a sender before the
  // message can go out, and the server enforces the same decision when the
  // message is submitted.
  readonly senderNotice = signal('');
  // listsLoaded says the sender lists have been fetched at least once, so a
  // missing address means the permission is gone rather than not yet known.
  private listsLoaded = false;
  // mailbox is the shared mailbox this message is being written from. It is the
  // mailbox the sent copy is filed in, which is not the signed-in user's own.
  mailbox = '';
  readonly attachments = signal<AttachmentItem[]>([]);
  readonly attachmentBytes = computed(() =>
    this.attachments().reduce((total, a) => total + a.size, 0),
  );
  readonly attachmentLimit = signal(20 << 20);
  readonly pickerOpen = signal(false);
  readonly pickerLoading = signal(false);
  readonly pickerView = signal<DriveView | null>(null);
  // The "Attach email" picker: browse a mailbox folder or search, tick the
  // messages to attach, and each becomes an .eml attachment like any other.
  readonly mailAttachOpen = signal(false);
  readonly mailAttachLoading = signal(false);
  readonly mailAttachBusy = signal(false);
  readonly mailAttachFolders = signal<Folder[]>([]);
  readonly mailAttachFolderId = signal(0);
  readonly mailAttachQuery = signal('');
  readonly mailAttachMessages = signal<MessageSummary[]>([]);
  readonly mailAttachSelected = signal<Set<number>>(new Set());
  private stagedLinks: Array<{ name: string; url: string }> = [];
  readonly busy = signal(false);
  readonly saving = signal(false);
  readonly error = signal('');
  readonly replyLabel = signal('');
  // detached marks a composer that has been moved to a separate window: the
  // original stops autosaving so the two windows never fight over the draft,
  // and its form is covered by a notice instead of staying editable.
  readonly detached = signal(false);
  // paneMode marks a composer hosted inside the mail view's right pane rather
  // than as a full page. A pane composer closes itself by emitting `closed`
  // (the mail view hides the pane) instead of navigating away, and fills its
  // pane instead of centring on the page.
  @Input() paneMode = false;
  @Output() closed = new EventEmitter<void>();

  // The AI assistant panel and the message it is tied to. The tie is the mail
  // this composer was opened from — the reply or forward source — captured
  // when the prefill is read, because the prefill is cleared right after and
  // the assistant needs the tie for as long as the composer is open.
  protected readonly showAssistant = signal(false);
  protected assistantMessageId: number | undefined;
  protected assistantMailbox: string | undefined;

  // Signature loaded from the server and shown above the message body as a
  // preview. It is appended to the HTML body by the server on send, not here.
  readonly signatureHtml = signal('');
  readonly signatureLoading = signal(true);

  // Threading headers a reply carries; the server only needs them to group
  // the sent copy with its conversation, so they are never user-visible.
  private inReplyTo = '';
  private references: string[] = [];
  // The server caps one attachment at 25 MiB and the whole request body at
  // 32 MiB, so 24 MiB per file is the largest size that can always fit.
  private static readonly maxFileBytes = 24 << 20;
  // Client-side draft tracking. A revision counter advances on every edit, so
  // the autosave compares revisions instead of serialising a possibly large
  // attachment body every thirty seconds.
  private draftRevision = 0;
  private savedRevision = 0;
  private draftID = 0;
  // finished prevents a save after Send, Save draft or Discard, and after the
  // user explicitly leaves the composer with no further work to store.
  private finished = false;
  private savingDraft = false;
  private autosaveTimer: ReturnType<typeof setInterval> | null = null;
  private toastTimer: ReturnType<typeof setTimeout> | null = null;
  // The detach handshake: the channel both windows talk over, the timer that
  // gives up if the other side never answers, and the nonce tying one detach to
  // one new window so a stale message cannot land in the wrong composer.
  private detachChannel: BroadcastChannel | null = null;
  private detachTimer: ReturnType<typeof setTimeout> | null = null;
  // receivedDetach marks the window the message was detached INTO. It is a
  // script-opened popup, so closing it means window.close(), not a navigation
  // that would strand the user on a bare composer with no shell to leave by.
  private receivedDetach = false;
  readonly draftToast = signal(false);

  protected readonly formatBytes = formatBytes;
  protected readonly formatDate = formatDate;
  protected readonly addressLabel = addressLabel;
  // myAddress is the signed-in address, shown on the sender confirmation so the
  // user can see which identity they are switching back to.
  protected readonly myAddress = computed(() => this.auth.user() ?? '');

  ngOnInit(): void {
    this.from = this.auth.user() ?? '';
    const pre = this.composeTarget.target();
    if (pre) {
      if (pre.subject) this.subject = pre.subject;
      if (pre.to) this.to.set(pre.to);
      if (pre.cc) this.cc.set(pre.cc);
      this.inReplyTo = pre.in_reply_to ?? '';
      this.references = pre.references ?? [];
      this.replyLabel.set(pre.reply_label ?? '');
      this.assistantMessageId = pre.message_id;
      this.assistantMailbox = pre.mailbox ?? pre.context_mailbox;
      // Seed the citation of the original message, so a reply opens with the
      // text it answers already in the body rather than an empty editor.
      if (pre.quoted_html) this.bodyHtml.set(pre.quoted_html);
      if (pre.quoted_text) this.body = pre.quoted_text;
      // Content with no rich-text part — a plain-text draft, or a reply to a
      // plain-text original — opens in plain-text mode, so what there is to
      // show is visible instead of an empty rich-text editor.
      if (!pre.quoted_html && pre.quoted_text) this.format.set('text');
      if (pre.mailbox) {
        this.mailbox = pre.mailbox;
        this.from = pre.mailbox;
      }
      // Editing a draft in place: hold on to its id so the autosave replaces
      // that draft rather than leaving a second copy behind.
      if (pre.draft_id) {
        this.draftID = pre.draft_id;
        this.savedRevision = this.draftRevision;
      }
      this.composeTarget.set(null);
    }
    void this.loadAliases();
    void this.loadSharedMailboxes();
    void this.loadSignature();
    void this.loadMailSettings();
    this.autosaveTimer = setInterval(() => {
      void this.saveDraftNow(true);
    }, 30_000);
    this.listenForDetachedState();
  }

  ngOnDestroy(): void {
    if (this.autosaveTimer) {
      clearInterval(this.autosaveTimer);
      this.autosaveTimer = null;
    }
    if (this.toastTimer) {
      clearTimeout(this.toastTimer);
      this.toastTimer = null;
    }
    this.closeDetachChannel();
    if (this.suggestTimer) {
      clearTimeout(this.suggestTimer);
      this.suggestTimer = undefined;
    }
    // Navigating out of the composer is leaving the message: save what changed
    // without waiting for the next thirty-second tick. The request lives on
    // after this component is destroyed because the SPA keeps running.
    if (!this.finished) void this.saveDraftNow(false);
  }

  @HostListener('document:visibilitychange')
  protected onVisibilityChange(): void {
    if (document.visibilityState === 'hidden' && !this.finished) {
      // Switching tabs is the case this feature exists for: a background tab
      // must not lose the message because the timer stops or the user leaves.
      void this.saveDraftNow(true);
    }
  }

  // touchDraft marks a user edit. Pre-filled reply text is not an edit: the
  // first autosave waits until the user changes something.
  private touchDraft(): void {
    this.draftRevision++;
  }

  private draftHasContent(): boolean {
    return (
      this.to().length > 0 ||
      this.cc().length > 0 ||
      this.bcc().length > 0 ||
      this.subject.trim() !== '' ||
      this.body.trim() !== '' ||
      htmlHasContent(this.bodyHtml()) ||
      this.attachments().length > 0 ||
      this.stagedLinks.length > 0
    );
  }

  private showDraftToast(): void {
    this.draftToast.set(true);
    if (this.toastTimer) clearTimeout(this.toastTimer);
    this.toastTimer = setTimeout(() => this.draftToast.set(false), 6_000);
  }

  // saveDraftNow stores the message through the same draft endpoint the manual
  // button uses. The returned id replaces the previous draft, so repeated saves
  // leave one message in Drafts rather than one per autosave.
  private async saveDraftNow(showToast: boolean): Promise<boolean> {
    if (this.finished || this.savingDraft) return false;
    if (this.draftRevision <= this.savedRevision) return false;
    if (!this.commitAllRecipients()) return false;
    if (this.senderNotice()) return false;
    const revision = this.draftRevision;
    if (!this.draftHasContent()) {
      this.savedRevision = revision;
      return false;
    }
    if (!(await this.stageLargeAttachments())) return false;
    const req = this.buildRequest(false);
    if (!req) return false;
    this.savingDraft = true;
    try {
      const saved = await this.api.saveDraft(req, this.mailboxForSend(req));
      this.draftID = saved.message_id;
      // An edit made while the request was in flight is a new revision and
      // remains dirty for the next autosave.
      this.savedRevision = revision;
      if (showToast) this.showDraftToast();
      return true;
    } catch (err) {
      if (showToast) this.error.set(errorMessage(err));
      return false;
    } finally {
      this.savingDraft = false;
    }
  }

  // --- file picker -----------------------------------------------------------

  protected openFilePicker(): void {
    this.pickerOpen.set(true);
    this.pickerLoading.set(true);
    this.error.set('');
    this.files
      .home(0, 200)
      .then((view) => this.pickerView.set(view))
      .catch((err) => this.error.set(errorMessage(err)))
      .finally(() => this.pickerLoading.set(false));
  }

  protected closeFilePicker(): void {
    this.pickerOpen.set(false);
    this.pickerView.set(null);
  }

  protected pickerOpenFolder(id: number): void {
    this.pickerLoading.set(true);
    this.files
      .browsePage(id, 0, 200)
      .then((view) => this.pickerView.set(view))
      .catch((err) => this.error.set(errorMessage(err)))
      .finally(() => this.pickerLoading.set(false));
  }

  protected pickerUp(): void {
    const view = this.pickerView();
    const crumbs = view?.breadcrumb ?? [];
    if (crumbs.length > 1) {
      this.pickerOpenFolder(crumbs[crumbs.length - 2].id);
      return;
    }
    this.closeFilePicker();
  }

  protected fileIconForPicker(file: DriveFile): string {
    if (file.name.toLowerCase().endsWith('.docx')) return '📝';
    if (file.name.toLowerCase().endsWith('.xlsx')) return '📊';
    if (file.name.toLowerCase().endsWith('.pptx')) return '📽️';
    if (file.mime.startsWith('image/')) return '🖼️';
    if (file.mime.includes('pdf')) return '📕';
    return '📄';
  }

  // --- attach email -------------------------------------------------------------

  // openMailAttachPicker opens the picker on INBOX (or the first folder when
  // there is no INBOX) and loads its messages.
  protected openMailAttachPicker(): void {
    this.mailAttachOpen.set(true);
    this.error.set('');
    this.api
      .listFolders()
      .then(({ folders }) => {
        this.mailAttachFolders.set(folders);
        const inbox = folders.find((f) => f.special_use === '\\inbox') ?? folders[0];
        if (inbox && !this.mailAttachFolderId()) {
          this.mailAttachFolderId.set(inbox.id);
        }
        if (this.mailAttachFolderId()) this.loadMailAttachMessages();
      })
      .catch((err) => this.error.set(errorMessage(err)));
  }

  protected closeMailAttachPicker(): void {
    this.mailAttachOpen.set(false);
  }

  protected onMailAttachFolder(id: number): void {
    this.mailAttachFolderId.set(id);
    this.loadMailAttachMessages();
  }

  protected onMailAttachQuery(q: string): void {
    this.mailAttachQuery.set(q);
  }

  // loadMailAttachMessages fills the list: a search when the box has text,
  // the folder's newest messages otherwise. The selection survives a reload so
  // ticking across two folders keeps every ticked message.
  protected loadMailAttachMessages(): void {
    this.mailAttachLoading.set(true);
    const q = this.mailAttachQuery().trim();
    const req = q
      ? this.api.search(q, this.mailAttachFolderId() || 0, 50)
      : this.api.listMessages(this.mailAttachFolderId(), { limit: 50, sort: 'date', dir: 'desc' });
    req
      .then((res) => this.mailAttachMessages.set(res.messages))
      .catch((err) => this.error.set(errorMessage(err)))
      .finally(() => this.mailAttachLoading.set(false));
  }

  protected toggleMailAttachSelect(id: number): void {
    const cur = new Set(this.mailAttachSelected());
    if (cur.has(id)) cur.delete(id);
    else cur.add(id);
    this.mailAttachSelected.set(cur);
  }

  // attachSelectedMails fetches each ticked message's raw bytes and adds them
  // as .eml attachments. A message over the per-file limit is reported and
  // skipped rather than failing the whole attach.
  protected async attachSelectedMails(): Promise<void> {
    const ids = [...this.mailAttachSelected()];
    if (!ids.length) return;
    this.mailAttachBusy.set(true);
    this.error.set('');
    let attached = 0;
    try {
      for (const id of ids) {
        const blob = await this.api.raw(id);
        if (blob.size > MailComposeComponent.maxFileBytes) {
          this.error.set(`Message ${id} is ${formatBytes(blob.size)}, over the per-file limit; it was not attached.`);
          continue;
        }
        const content = await blobToDataUrl(blob);
        const subject = this.mailAttachMessages().find((m) => m.id === id)?.subject?.trim();
        this.attachments.update((cur) => [
          ...cur,
          {
            name: uniqueAttachmentName(cur.map((a) => a.name), mailAttachFileName(subject, id)),
            size: blob.size,
            mime: 'message/rfc822',
            content,
          },
        ]);
        attached++;
      }
      if (attached) {
        this.stagedLinks = [];
        this.touchDraft();
        this.closeMailAttachPicker();
        this.mailAttachSelected.set(new Set());
      }
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.mailAttachBusy.set(false);
    }
  }

  protected async chooseDriveFile(file: DriveFile): Promise<void> {
    this.pickerLoading.set(true);
    this.error.set('');
    try {
      const blob = await this.files.download(file.id);
      const content = await blobToDataUrl(blob);
      this.attachments.update((cur) => [
        ...cur.filter((a) => a.name !== file.name),
        { name: file.name, size: blob.size, mime: file.mime || blob.type, content },
      ]);
      this.stagedLinks = [];
      this.touchDraft();
      this.closeFilePicker();
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.pickerLoading.set(false);
    }
  }

  private async loadMailSettings(): Promise<void> {
    try {
      const res = await this.api.settings();
      if (res.attachment_link_threshold_bytes > 0) this.attachmentLimit.set(res.attachment_link_threshold_bytes);
    } catch {
      // The built-in 20 MiB threshold is the fallback.
    }
  }

  private async loadSignature(): Promise<void> {
    try {
      const res = await this.api.signature();
      this.signatureHtml.set(res.html ?? '');
    } catch {
      // Signature is optional; proceed without it.
    } finally {
      this.signatureLoading.set(false);
    }
  }

  // --- fields -----------------------------------------------------------------

  private async loadSharedMailboxes(): Promise<void> {
    try {
      const res = await this.api.shared();
      this.sharedMailboxes.set(res.shared ?? []);
      this.listsLoaded = true;
      this.checkSender();
    } catch {
      // Shared mailboxes are optional; the own address and aliases still work.
      // A failed load must not mark a sender stale either: unknown is not gone.
    }
  }

  // checkSender compares the current From against the sendable addresses. It
  // runs after the lists load and after every refocus, so a grant withdrawn
  // while the message is open surfaces here rather than as a refusal at send
  // time. The draft itself is never touched by it.
  private checkSender(): void {
    if (!this.listsLoaded) return;
    const sendable = new Set(this.sendableAddresses().map((a) => a.toLowerCase()));
    const from = this.from.toLowerCase();
    if (from && !sendable.has(from)) {
      this.senderNotice.set(this.from);
    } else {
      this.senderNotice.set('');
    }
  }

  // confirmSender is the confirmation the notice asks for: the user picks the
  // new sender explicitly instead of the identity being swapped under them.
  protected confirmSender(): void {
    this.from = this.auth.user() ?? '';
    this.senderNotice.set('');
    this.error.set('');
    this.touchDraft();
  }

  // onFromChange keeps the notice in step with the selector: choosing a sender
  // from the list is the confirmation, so the notice steps out of the way.
  protected onFromChange(value: string): void {
    this.from = value;
    this.senderNotice.set('');
    this.touchDraft();
  }

  @HostListener('window:focus')
  protected onWindowFocus(): void {
    // A grant can change while the message is open — in another tab, by another
    // administrator. Reloading the shared list is what lets the changed
    // permission surface here rather than as a refusal at send time.
    void this.loadSharedMailboxes();
  }

  // Addresses this user may write from. The personal identities — the signed-in
  // address and the aliases pointed at it — are kept separate from the shared
  // mailboxes, which are offered only with the server's send-as decision: a
  // user who can file messages into a team mailbox may have a different set of
  // permitted From addresses than its members, and the From address is the
  // identity recipients see. An absent capability is unavailable, not inferred
  // from the level or the writable flag.
  protected sendableAddresses(): string[] {
    const seen = new Set<string>();
    const out: string[] = [];
    const add = (address: string): void => {
      const key = address.toLowerCase();
      if (!key || seen.has(key)) return;
      seen.add(key);
      out.push(address);
    };
    add(this.auth.user() ?? '');
    for (const a of this.aliases()) add(a);
    for (const s of this.sharedMailboxes()) {
      if (s.can_send_as === true) add(s.address);
    }
    return out;
  }

  // --- format -------------------------------------------------------------------

  // setFormat switches between the rich-text editor and a plain textarea.
  //
  // The body is carried across rather than discarded, because a user who starts
  // in one and moves to the other halfway through a message has not said they
  // wanted to start again. Going to plain text seeds the textarea with the text
  // the rich-text body reads as, so what was written is still there to edit.
  protected setFormat(format: 'html' | 'text'): void {
    if (format === this.format()) return;
    if (format === 'text') {
      this.body = this.body || this.plainTextAlternative();
    } else {
      this.bodyHtml.set(this.bodyHtml() || this.htmlFromPlainText());
    }
    this.format.set(format);
    this.touchDraft();
  }

  // plainTextAlternative is the text version of the rich-text body, which is what
  // the message is sent with alongside the HTML.
  protected plainTextAlternative(): string {
    return htmlToText(this.bodyHtml());
  }

  // htmlFromPlainText wraps a plain-text body so that switching into the editor
  // shows the same message rather than an empty one.
  private htmlFromPlainText(): string {
    if (!this.body) return '';
    const paragraphs = this.body
      .split(/\n{2,}/)
      .map((p) => `<p>${escapeHtml(p).replace(/\n/g, '<br>')}</p>`)
      .join('');
    return paragraphs;
  }

  private async loadAliases(): Promise<void> {
    try {
      const res = await this.api.ownAliases();
      // Only the real aliases belong here: the signed-in address is added by
      // sendableAddresses itself, and folding the current From into the list
      // would make a stale shared sender look like an alias.
      this.aliases.set((res.aliases ?? []).filter((a) => a.enabled).map((a) => a.address));
    } catch {
      // Aliases are a convenience; the own address is always sendable.
    }
  }

  protected hasInvalid(raw: string): boolean {
    if (!raw.trim()) return false;
    return raw
      .split(/[,;]/)
      .map((p) => p.trim())
      .filter(Boolean)
      .some((p) => !p.includes('@'));
  }

  // --- organization contacts ---------------------------------------------------

  protected readonly showContacts = signal(false);
  protected readonly contactsLoading = signal(false);
  protected readonly people = signal<Suggestion[]>([]);
  protected readonly contactFilter = signal('');

  // matchingContacts is the filtered list as it is typed, capped so that an
  // organization with hundreds of people does not render hundreds of rows into
  // a composer that is being read for what it says, not for who it can reach.
  protected readonly matchingContacts = computed(() => {
    const q = this.contactFilter().trim().toLowerCase();
    const all = this.people();
    const hits = q
      ? all.filter(
          (c) =>
            c.address.toLowerCase().includes(q) ||
            (c.displayName ?? '').toLowerCase().includes(q) ||
            c.source.toLowerCase().includes(q),
        )
      : all;
    return hits.slice(0, 50);
  });

  // Recipient chips: the fields are lists of addresses, and the text input is
  // only the address being typed now. The source book is never shown: a person
  // choosing a recipient cares who they are, not which book the row came from.
  protected readonly recipientField = signal<'to' | 'cc' | 'bcc' | null>(null);
  protected readonly recipientQuery = signal('');

  // The suggestion list is the server's: the readable address books merged
  // with the caller's mail history, already ranked most-used-in-Sent first.
  // The client only drops addresses already chosen as chips; it does not
  // re-filter or re-sort, because the ranking is the whole point.
  protected readonly recipientSuggestions = signal<Suggestion[]>([]);
  private suggestTimer: ReturnType<typeof setTimeout> | undefined;
  private suggestSeq = 0;

  private loadSuggestions(field: 'to' | 'cc' | 'bcc', query: string): void {
    const q = query.trim();
    if (!q) {
      this.recipientSuggestions.set([]);
      return;
    }
    const seq = ++this.suggestSeq;
    this.contactsApi
      .suggest(q, 8)
      .then((res) => {
        // A slower answer for an earlier keystroke must not overwrite the
        // newer one that arrived after it.
        if (seq !== this.suggestSeq) return;
        const chosen = new Set(this.recipientsFor(field).map((a) => a.address.toLowerCase()));
        this.recipientSuggestions.set(
          (res.suggestions ?? []).filter((s) => !chosen.has(s.address.toLowerCase())),
        );
      })
      .catch(() => {
        // Autocomplete is a convenience: a failed lookup shows nothing rather
        // than an error banner over the message being written.
        if (seq === this.suggestSeq) this.recipientSuggestions.set([]);
      });
  }

  private scheduleSuggestions(field: 'to' | 'cc' | 'bcc', query: string): void {
    if (this.suggestTimer) clearTimeout(this.suggestTimer);
    this.suggestTimer = setTimeout(() => this.loadSuggestions(field, query), 200);
  }

  protected recipientsFor(field: 'to' | 'cc' | 'bcc'): Address[] {
    return field === 'to' ? this.to() : field === 'cc' ? this.cc() : this.bcc();
  }

  private inputFor(field: 'to' | 'cc' | 'bcc'): string {
    return field === 'to' ? this.toInput : field === 'cc' ? this.ccInput : this.bccInput;
  }

  private setInput(field: 'to' | 'cc' | 'bcc', value: string): void {
    if (field === 'to') this.toInput = value;
    else if (field === 'cc') this.ccInput = value;
    else this.bccInput = value;
  }

  protected onRecipientFocus(field: 'to' | 'cc' | 'bcc'): void {
    this.recipientField.set(field);
    this.recipientQuery.set(this.inputFor(field));
    this.scheduleSuggestions(field, this.inputFor(field));
  }

  protected onRecipientInput(field: 'to' | 'cc' | 'bcc', event: Event): void {
    this.recipientField.set(field);
    const value = (event.target as HTMLInputElement).value;
    this.recipientQuery.set(value);
    this.touchDraft();
    this.scheduleSuggestions(field, value);
  }

  // onRecipientKeydown commits on the keys mail clients use for "that address
  // is finished": comma, semicolon, Enter and Tab. A suggestion wins Enter so
  // the keyboard alone can pick from the list.
  protected onRecipientKeydown(field: 'to' | 'cc' | 'bcc', event: KeyboardEvent): void {
    if (event.key === ',' || event.key === ';') {
      event.preventDefault();
      this.commitRecipient(field);
      return;
    }
    if (event.key === 'Enter' || event.key === 'Tab') {
      const first = this.recipientSuggestions()[0];
      if (first) {
        event.preventDefault();
        this.addAddress(field, first.address, first.displayName);
        return;
      }
      if (this.inputFor(field).trim()) {
        event.preventDefault();
        this.commitRecipient(field);
        return;
      }
    }
    if (event.key === 'Backspace' && !this.inputFor(field)) {
      const list = this.recipientsFor(field);
      if (list.length > 0) {
        event.preventDefault();
        this.removeRecipient(field, list[list.length - 1].address);
      }
    }
    if (event.key === 'Escape') {
      this.recipientField.set(null);
      this.recipientSuggestions.set([]);
    }
  }

  protected addSuggestion(field: 'to' | 'cc' | 'bcc', suggestion: Suggestion): void {
    this.addAddress(field, suggestion.address, suggestion.displayName);
  }

  // commitRecipient turns what is in the text box into chips. It returns false
  // when there is text that is not an address yet, so send/draft can refuse
  // rather than silently dropping what the user typed.
  protected commitRecipient(field: 'to' | 'cc' | 'bcc'): boolean {
    const raw = this.inputFor(field).trim();
    if (!raw) return true;
    if (this.hasInvalid(raw)) return false;
    const parsed = parseAddresses(raw);
    if (parsed.length === 0) return false;
    for (const address of parsed) this.addAddress(field, address.address, address.name);
    return true;
  }

  protected addAddress(field: 'to' | 'cc' | 'bcc', address: string, name?: string): void {
    const key = address.trim().toLowerCase();
    if (!key) return;
    const list = this.recipientsFor(field);
    if (list.some((a) => a.address.toLowerCase() === key)) {
      this.setInput(field, '');
      return;
    }
    const next = [...list, name ? { address: key, name } : { address: key }];
    if (field === 'to') this.to.set(next);
    else if (field === 'cc') this.cc.set(next);
    else this.bcc.set(next);
    this.setInput(field, '');
    this.recipientQuery.set('');
    this.recipientSuggestions.set([]);
    this.touchDraft();
  }

  protected removeRecipient(field: 'to' | 'cc' | 'bcc', address: string): void {
    const key = address.toLowerCase();
    const next = this.recipientsFor(field).filter((a) => a.address.toLowerCase() !== key);
    if (field === 'to') this.to.set(next);
    else if (field === 'cc') this.cc.set(next);
    else this.bcc.set(next);
    this.touchDraft();
  }

  // --- the chip context menu ----------------------------------------------------

  // chipMenu is the right-click menu on a recipient chip: where to draw it,
  // which address it belongs to, and — once the lookup has answered — whether
  // the address is already a card in a book the user can read.
  protected readonly chipMenu = signal<{
    x: number;
    y: number;
    address: string;
    name: string;
    known: boolean;
    contact?: Contact;
  } | null>(null);

  // contactDialog is the modal the menu opens: a new card for an address that
  // is not a contact yet, the card itself when it already is one.
  protected readonly contactDialog = signal<{
    mode: 'add' | 'view';
    address: string;
    name: string;
    contact?: Contact;
  } | null>(null);

  protected async onRecipientChip(event: MouseEvent, chip: Address): Promise<void> {
    event.preventDefault();
    // Keep the menu on screen even for a chip right-clicked at the edge.
    const x = Math.min(event.clientX, window.innerWidth - 200);
    const y = Math.min(event.clientY, window.innerHeight - 100);
    this.chipMenu.set({ x, y, address: chip.address, name: chip.name ?? '', known: false });
    try {
      const res = await this.contactsApi.lookup(chip.address);
      const menu = this.chipMenu();
      // The menu may have been dismissed, or moved to another chip, while the
      // lookup was in flight.
      if (menu && menu.address === chip.address) {
        this.chipMenu.set({ ...menu, known: res.known, contact: res.contact });
      }
    } catch {
      // A failed lookup leaves the menu offering "add to contacts"; the server
      // refuses a second card for the same address, so nothing is lost.
    }
  }

  protected closeChipMenu(): void {
    this.chipMenu.set(null);
  }

  protected showChipContact(): void {
    const menu = this.chipMenu();
    this.closeChipMenu();
    if (menu?.contact) {
      this.contactDialog.set({
        mode: 'view',
        address: menu.address,
        name: menu.name,
        contact: menu.contact,
      });
    }
  }

  protected addChipToContacts(): void {
    const menu = this.chipMenu();
    this.closeChipMenu();
    if (menu) {
      this.contactDialog.set({ mode: 'add', address: menu.address, name: menu.name });
    }
  }

  // onContactSaved forgets the cached contact list, so the panel and the next
  // lookup see the card that was just created instead of the stale one.
  protected onContactSaved(): void {
    this.people.set([]);
  }

  private commitAllRecipients(): boolean {
    for (const field of ['to', 'cc', 'bcc'] as const) {
      if (!this.commitRecipient(field)) {
        this.error.set('One of the recipient fields still has text that is not a valid address.');
        return false;
      }
    }
    return true;
  }

  // ensureContacts loads the organization contacts if not already loaded.
  // Called when the user focuses an address field or opens the contacts panel.
  private async ensureContacts(): Promise<void> {
    if (this.people().length > 0 || this.contactsLoading()) return;
    this.contactsLoading.set(true);
    try {
      // Every book the user can read, personal and shared and the organization
      // directory. Each candidate carries the book it came from.
      const res = await this.contactsApi.search('', 100);
      this.people.set(res.suggestions ?? []);
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.contactsLoading.set(false);
    }
  }

  // openContacts fetches the list the first time it is opened rather than with
  // the page: most messages do not need an address book, and those that do are
  // a click away from having one.
  protected async openContacts(): Promise<void> {
    if (this.showContacts()) {
      this.showContacts.set(false);
      return;
    }
    this.showContacts.set(true);
    await this.ensureContacts();
  }

  // addRecipient appends a picked address to To without disturbing the chips
  // already there: a picker that replaced the field would throw away a
  // recipient the user chose for a reason.
  protected addRecipient(address: string): void {
    this.addAddress('to', address);
  }

  // --- attachments -------------------------------------------------------------

  protected addFiles(event: Event): void {
    const input = event.target as HTMLInputElement;
    const files = Array.from(input.files ?? []);
    input.value = '';
    for (const file of files) {
      if (file.size > MailComposeComponent.maxFileBytes) {
        this.error.set(`“${file.name}” is ${formatBytes(file.size)}, over the 24 MiB per-file limit.`);
        continue;
      }
      void this.readOne(file).catch((err) => this.error.set(errorMessage(err)));
    }
  }

  private readOne(file: File): Promise<void> {
    return new Promise((resolve, reject) => {
      const fr = new FileReader();
      fr.onload = () => {
        this.attachments.update((cur) => [
          ...cur,
          {
            name: file.name,
            size: file.size,
            mime: file.type || 'application/octet-stream',
            content: String(fr.result),
          },
        ]);
        this.stagedLinks = [];
        this.touchDraft();
        resolve();
      };
      fr.onerror = () => reject(fr.error ?? new Error('could not read the file'));
      fr.readAsDataURL(file);
    });
  }

  protected removeAttachment(a: AttachmentItem): void {
    this.attachments.update((cur) => cur.filter((x) => x !== a));
    this.stagedLinks = [];
    this.touchDraft();
  }

  // --- invitations -------------------------------------------------------------

  protected readonly showInvite = signal(false);
  protected readonly inviteLoading = signal(false);
  protected readonly inviteEvents = signal<InviteCandidate[]>([]);
  // inviteMode picks between the two ways to an invitation in the picker modal:
  // searching the upcoming appointments, or writing a new event here.
  protected readonly inviteMode = signal<'search' | 'new'>('search');
  protected readonly inviteCreating = signal(false);
  // inviteAsMeeting turns the from-scratch form into a meeting booking: the
  // event gets a joinable room, and the mail being composed carries the
  // invitation instead of the server mailing one of its own.
  protected readonly inviteAsMeeting = signal(false);
  protected readonly inviteQuery = signal('');
  // inviteNew is the from-scratch event form; it is plain fields because the
  // modal binds them with ngModel and resets them as a whole.
  protected inviteNew = { title: '', date: '', start: '', end: '', location: '' };

  // filteredInviteEvents is the search over the upcoming appointments: it
  // matches the title or the rendered date, so "tomorrow" or a word in the
  // title both narrow the list without another server round trip.
  protected readonly filteredInviteEvents = computed(() => {
    const q = this.inviteQuery().trim().toLowerCase();
    const all = this.inviteEvents();
    if (!q) return all;
    return all.filter(
      (ev) =>
        ev.summary.toLowerCase().includes(q) ||
        formatDateTime(ev.start).toLowerCase().includes(q),
    );
  });

  protected readonly formatWhen = formatDateTime;

  // openInvitePicker opens the invitation modal and lists what is coming up in
  // the next two months across every calendar the user has, because an
  // invitation belongs to one event and the composer has no idea which calendar
  // that event was written in.
  protected async openInvitePicker(): Promise<void> {
    this.showInvite.set(true);
    this.inviteMode.set('search');
    this.inviteQuery.set('');
    this.inviteLoading.set(true);
    this.error.set('');
    try {
      const { calendars } = await this.calendarApi.list();
      const start = new Date().toISOString();
      const end = new Date(Date.now() + 60 * 24 * 3600 * 1000).toISOString();
      const perCalendar = await Promise.all(
        (calendars ?? []).map(async (cal: CalendarModel) => {
          const res = await this.calendarApi.listEvents(cal.id, start, end);
          return (res.events ?? []).map((ev) => ({
            calendarId: ev.calendarId,
            eventId: ev.eventId,
            summary: ev.summary,
            start: ev.start,
            attendees: (ev.attendees ?? []).map((a) => a.address),
          }));
        }),
      );
      this.inviteEvents.set(
        perCalendar.flat().sort((a, b) => a.start.localeCompare(b.start)).slice(0, 100),
      );
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.inviteLoading.set(false);
    }
  }

  protected closeInvitePicker(): void {
    this.showInvite.set(false);
  }

  // setInviteMode switches between the two invitation paths and, when moving to
  // the from-scratch form for the first time, seeds it with a sensible default
  // (tomorrow at nine) so the fields are not empty.
  protected setInviteMode(mode: 'search' | 'new'): void {
    this.inviteMode.set(mode);
    if (mode === 'new' && !this.inviteNew.date) {
      const tomorrow = new Date(Date.now() + 24 * 3600 * 1000);
      const pad = (n: number): string => String(n).padStart(2, '0');
      this.inviteNew.date = `${tomorrow.getFullYear()}-${pad(tomorrow.getMonth() + 1)}-${pad(tomorrow.getDate())}`;
      this.inviteNew.start = '09:00';
      this.inviteNew.end = '10:00';
    }
  }

  // createInviteFromScratch writes the appointment the form describes — a
  // plain calendar event, or a meeting with a joinable room when the box is
  // ticked — and attaches its iTIP REQUEST exactly like a picked one, so the
  // paths end in the same attachment. The recipients already in To become the
  // attendees, so the invitation reaches them; for a meeting the server does
  // not mail its own copy, because this mail is the invitation.
  protected async createInviteFromScratch(): Promise<void> {
    const f = this.inviteNew;
    if (!f.title.trim() || !f.date || !f.start || !f.end) return;
    this.inviteCreating.set(true);
    this.error.set('');
    try {
      const toRFC = (s: string): string =>
        new Date(s).toISOString().replace(/\.\d{3}Z$/, 'Z');
      const start = toRFC(`${f.date}T${f.start}`);
      const end = toRFC(`${f.date}T${f.end}`);
      const recipients = this.to();
      let invite: InviteCandidate;
      if (this.inviteAsMeeting()) {
        // A meeting needs at least one guest, and the recipients in To are
        // the ones this mail invites.
        if (recipients.length === 0) {
          this.error.set(
            $localize`:@@mailCompose.inviteMeetingNoRecipients:Add at least one recipient in To to create a meeting.`,
          );
          return;
        }
        const meeting = await this.meetingsApi.create({
          title: f.title.trim(),
          location: f.location || undefined,
          start,
          end,
          attendees: recipients.map((a) => ({ address: a.address })),
          noMail: true,
        });
        invite = {
          calendarId: meeting.calendarId ?? 0,
          eventId: meeting.eventId,
          summary: meeting.title,
          start: meeting.start,
          attendees: recipients.map((a) => a.address),
        };
      } else {
        const { calendars } = await this.calendarApi.list();
        const list = calendars ?? [];
        const def = list.find((c) => c.is_default) || list[0];
        const calendarId = def ? def.id : 0; // 0 = the server's default calendar
        const attendees = recipients.map((a) => ({
          address: a.address,
          role: 'REQ-PARTICIPANT',
          partStat: 'NEEDS-ACTION',
          rsvp: true,
        }));
        const created = await this.calendarApi.createEvent(calendarId, {
          event: {
            summary: f.title.trim(),
            location: f.location || undefined,
            start,
            end,
            timezone: (def && def.timezone) || 'UTC',
            status: 'CONFIRMED',
            showAs: 'BUSY',
            sequence: 1,
            attendees: attendees.length ? attendees : undefined,
          },
        });
        invite = {
          calendarId: created.calendarId,
          eventId: created.eventId,
          summary: created.summary,
          start: created.start,
          attendees: attendees.map((a) => a.address),
        };
      }
      await this.insertInvite(invite);
      this.inviteNew = { title: '', date: '', start: '', end: '', location: '' };
      this.inviteAsMeeting.set(false);
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.inviteCreating.set(false);
    }
  }

  // insertInvite attaches the event's iTIP REQUEST.
  //
  // The bytes come from the server rather than from the client because the
  // invitation has to agree with the entry the organiser's calendar already
  // holds — same UID, same sequence, same organiser — and only the server is
  // looking at that entry.
  protected async insertInvite(ev: InviteCandidate): Promise<void> {
    this.inviteLoading.set(true);
    this.error.set('');
    try {
      const blob = await this.calendarApi.eventInvite(ev.calendarId, ev.eventId);
      const content = await blobToDataUrl(blob);
      const name = inviteFileName(ev.summary);
      this.attachments.update((cur) => [
        ...cur.filter((a) => a.name !== name),
        { name, size: blob.size, mime: 'text/calendar; charset=utf-8; method=REQUEST', content },
      ]);
      this.stagedLinks = [];
      this.touchDraft();
      // An invitation with nobody addressed to it goes nowhere, so the
      // attendees are filled in while the fields are still untouched. Once the
      // user has typed anything the list is theirs to edit, not ours.
      if (this.to().length === 0 && this.cc().length === 0 && this.bcc().length === 0) {
        this.to.set(ev.attendees.map((address) => ({ address })));
      }
      if (!this.subject) this.subject = `Invitation: ${ev.summary}`;
      this.showInvite.set(false);
      this.inviteEvents.set([]);
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.inviteLoading.set(false);
    }
  }

  // --- submitting ----------------------------------------------------------------

  // stageLargeAttachments turns the whole attachment set into public file
  // links when their total crosses the configured threshold. The mail itself
  // then carries a small link section instead of the bytes, so it fits within
  // the server's message size without asking the user to delete anything.
  private async stageLargeAttachments(): Promise<boolean> {
    if (this.attachmentBytes() <= this.attachmentLimit() || this.attachments().length === 0) return true;
    this.busy.set(true);
    this.error.set('');
    const staged: Array<{ name: string; url: string }> = [];
    try {
      for (const attachment of this.attachments()) {
        const blob = dataUrlToBlob(attachment.content);
        const file = new File([blob], attachment.name, { type: attachment.mime || blob.type });
        const result = await this.files.uploadMailAttachment(file);
        staged.push({ name: attachment.name, url: new URL(result.url, window.location.origin).toString() });
      }
      this.stagedLinks = staged;
      this.attachments.set([]);
      return true;
    } catch (err) {
      this.error.set(errorMessage(err));
      return false;
    } finally {
      this.busy.set(false);
    }
  }

  private buildRequest(requireRecipient: boolean): ComposeRequest | null {
    const to = this.to();
    const cc = this.cc();
    const bcc = this.bcc();
    if (to.length + cc.length + bcc.length === 0 && (this.toInput || this.ccInput || this.bccInput)) {
      this.error.set('The recipient fields have no valid address.');
      return null;
    }
    if (requireRecipient && !to.length) {
      this.error.set('A message needs at least one recipient in To.');
      return null;
    }
    const attachments = this.attachments().map((a) => ({
      filename: a.name,
      mime_type: a.mime,
      content: a.content,
    }));

    // A message composed as rich text is sent as both parts, because a recipient
    // who cannot render HTML still has to be able to read it. The text is
    // derived rather than typed, so it is whatever the HTML says.
    const linkNames = this.stagedLinks.map((l) => l.name).join(', ');
    const linkText = this.stagedLinks.length
      ? `${this.stagedLinks.map((l) => `${l.name}: ${l.url}`).join('\n')}\n\nFiles larger than ${formatBytes(this.attachmentLimit())} are shared as links.`
      : '';
    const linkHtml = this.stagedLinks.length
      ? `<p><strong>Attached files (${escapeHtml(linkNames)}):</strong></p><ul>${this.stagedLinks
          .map((l) => `<li><a href="${escapeHtml(l.url)}">${escapeHtml(l.name)}</a></li>`)
          .join('')}</ul><p class="text-xs">Files larger than ${formatBytes(this.attachmentLimit())} are shared as links.</p>`
      : '';
    const html = (this.format() === 'html' ? this.bodyHtml() : '') + linkHtml;
    const text = (this.format() === 'text' ? this.body : this.plainTextAlternative()) + (linkText ? `\n\n${linkText}` : '');

    if (requireRecipient && !htmlHasContent(html) && !text.trim() && !attachments.length) {
      this.error.set('The message has no body.');
      return null;
    }
    return {
      from: this.from || undefined,
      to,
      cc,
      bcc,
      subject: this.subject,
      text_body: text || undefined,
      html_body: html || undefined,
      in_reply_to: this.inReplyTo || undefined,
      references: this.references.length ? this.references : undefined,
      draft_id: requireRecipient ? undefined : (this.draftID || undefined),
      attachments: attachments.length ? attachments : undefined,
    };
  }

  // mailboxForSend is the mailbox the sent copy is filed in. Sending as an alias
  // keeps the copy in the sender's own mailbox; sending as a shared mailbox puts
  // it in that mailbox, which is where the rest of the team will look for it.
  private mailboxForSend(req: ComposeRequest): string | undefined {
    const from = (req.from ?? '').toLowerCase();
    const me = (this.auth.user() ?? '').toLowerCase();
    if (!from || from === me) return undefined;
    return this.sharedMailboxes().some((s) => s.address.toLowerCase() === from) ? from : undefined;
  }

  protected async send(): Promise<void> {
    if (!this.commitAllRecipients()) return;
    if (this.senderNotice()) {
      // The sender changed under the message. Sending would put an identity the
      // user no longer holds in the From header, so the confirmation comes first.
      this.error.set(
        'Choose a sender before sending: the address this message started with is no longer available.',
      );
      return;
    }
    if (!(await this.stageLargeAttachments())) return;
    const req = this.buildRequest(true);
    if (!req) return;
    this.busy.set(true);
    this.error.set('');
    try {
      await this.api.send(req, this.mailboxForSend(req));
      this.finished = true;
      if (this.draftID) {
        // A draft saved earlier and now sent should not stay in Drafts as a
        // second copy of the same message.
        void this.api.delete([this.draftID], this.mailboxForSend(req)).catch(() => undefined);
      }
      this.leaveComposer();
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  protected async saveDraft(): Promise<void> {
    if (!this.commitAllRecipients()) return;
    if (this.senderNotice()) {
      // A draft saved with the stale sender would carry an identity the user no
      // longer holds; the confirmation comes before anything is stored.
      this.error.set(
        'Choose a sender before saving: the address this message started with is no longer available.',
      );
      return;
    }
    if (
      this.to().length === 0 &&
      this.cc().length === 0 &&
      this.bcc().length === 0 &&
      !this.subject.trim() &&
      !this.body.trim() &&
      !htmlHasContent(this.bodyHtml()) &&
      !this.attachments().length
    ) {
      this.error.set('There is nothing to save yet.');
      return;
    }
    if (!(await this.stageLargeAttachments())) return;
    const req = this.buildRequest(false);
    if (!req) return;
    this.saving.set(true);
    this.error.set('');
    try {
      const saved = await this.api.saveDraft(req, this.mailboxForSend(req));
      this.draftID = saved.message_id;
      this.savedRevision = this.draftRevision;
      this.finished = true;
      this.leaveComposer();
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.saving.set(false);
    }
  }

  // --- detach to a separate window --------------------------------------------

  // detach moves the message being composed into a new window. The draft is
  // saved first so the new window inherits a real draft id and keeps replacing
  // the same draft; then a window is opened and the two sides hand the state
  // over with a nonce-matched BroadcastChannel handshake. The original composer
  // stays fully usable until the new window says it is ready — only then does it
  // stop autosaving, so a blocked popup or a window that never connects leaves
  // the message intact here.
  protected async detach(): Promise<void> {
    if (this.detached() || !this.commitAllRecipients()) return;
    this.error.set('');
    // Save first so draftID is current; a message with no content yet saves
    // nothing and the id stays 0, which the new window treats as a fresh draft.
    await this.saveDraftNow(false);
    const nonce = `${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`;
    if (typeof BroadcastChannel === 'undefined') {
      this.error.set('This browser cannot move the message to another window.');
      return;
    }
    // The features string is what makes the browser open a real window rather
    // than a tab: without it, _blank is treated as "new tab". Naming a size is
    // the reliable trigger, and _blank means every detach gets its own window
    // instead of reusing a named one.
    const win = window.open(
      `${window.location.origin}/mail/compose?detach=${nonce}`,
      '_blank',
      'width=1100,height=800',
    );
    if (!win) {
      this.error.set(
        'The browser blocked the new window. Allow pop-ups for this site, then try detaching again.',
      );
      return;
    }
    const channel = new BroadcastChannel(DETACH_CHANNEL);
    this.detachChannel = channel;
    channel.onmessage = (event: MessageEvent) => {
      const data = event.data as { type?: string; nonce?: string; state?: DetachedComposeState };
      if (data?.type !== 'detach-ready' || data.nonce !== nonce) return;
      // The new window is up: hand it everything, then stand down.
      channel.postMessage({ type: 'detach-state', nonce, state: this.detachState() });
      this.finished = true;
      // A pane composer hands the message over and then gets out of the way;
      // a page composer stays up behind a notice saying the message moved.
      if (this.paneMode) this.closed.emit();
      else this.detached.set(true);
      this.closeDetachChannel();
    };
    // If the new window never connects — closed before it loaded, or the
    // channel never reached it — give up and leave this composer working.
    this.detachTimer = setTimeout(() => {
      if (this.detachChannel === channel && !this.detached()) {
        this.closeDetachChannel();
        this.error.set('The detached window did not connect. The message is still here.');
      }
    }, 30_000);
  }

  // listenForDetachedState is the other half of the handshake: a composer
  // opened with ?detach=<nonce> announces itself and waits once for the state
  // the original window holds. A nonce that never receives anything leaves an
  // ordinary empty composer rather than a broken one.
  private listenForDetachedState(): void {
    const nonce = this.route.snapshot.queryParamMap.get('detach');
    if (!nonce || typeof BroadcastChannel === 'undefined') return;
    const channel = new BroadcastChannel(DETACH_CHANNEL);
    this.detachChannel = channel;
    channel.onmessage = (event: MessageEvent) => {
      const data = event.data as { type?: string; nonce?: string; state?: DetachedComposeState };
      if (data?.type !== 'detach-state' || data.nonce !== nonce || !data.state) return;
      this.applyDetachedState(data.state);
      this.closeDetachChannel();
      // The handshake is done. Drop the parameter so a reload opens an ordinary
      // composer instead of waiting for a message that has already been delivered.
      const url = new URL(window.location.href);
      url.searchParams.delete('detach');
      window.history.replaceState(null, '', url.toString());
    };
    channel.postMessage({ type: 'detach-ready', nonce });
    this.detachTimer = setTimeout(() => {
      if (this.detachChannel === channel) {
        this.closeDetachChannel();
        this.error.set('The message to detach could not be received in this window.');
      }
    }, 20_000);
  }

  // detachState snapshots the composer as it is right now, so edits made while
  // the handshake was in flight travel with the message.
  private detachState(): DetachedComposeState {
    return {
      from: this.from,
      mailbox: this.mailbox,
      to: this.to(),
      cc: this.cc(),
      bcc: this.bcc(),
      toInput: this.toInput,
      ccInput: this.ccInput,
      bccInput: this.bccInput,
      subject: this.subject,
      body: this.body,
      bodyHtml: this.bodyHtml(),
      format: this.format(),
      attachments: this.attachments(),
      stagedLinks: this.stagedLinks,
      inReplyTo: this.inReplyTo,
      references: this.references,
      replyLabel: this.replyLabel(),
      assistantMessageId: this.assistantMessageId,
      assistantMailbox: this.assistantMailbox,
      draftID: this.draftID,
    };
  }

  // applyDetachedState fills a freshly loaded composer with the message it was
  // opened to continue. The sender lists, signature and settings it loads on
  // its own are left to finish around it; only the message's own fields are set.
  private applyDetachedState(state: DetachedComposeState): void {
    this.receivedDetach = true;
    this.from = state.from || this.from;
    this.mailbox = state.mailbox;
    this.to.set(state.to ?? []);
    this.cc.set(state.cc ?? []);
    this.bcc.set(state.bcc ?? []);
    this.toInput = state.toInput ?? '';
    this.ccInput = state.ccInput ?? '';
    this.bccInput = state.bccInput ?? '';
    this.subject = state.subject ?? '';
    this.body = state.body ?? '';
    this.bodyHtml.set(state.bodyHtml ?? '');
    this.format.set(state.format ?? 'html');
    this.attachments.set(state.attachments ?? []);
    this.stagedLinks = state.stagedLinks ?? [];
    this.inReplyTo = state.inReplyTo ?? '';
    this.references = state.references ?? [];
    this.replyLabel.set(state.replyLabel ?? '');
    this.assistantMessageId = state.assistantMessageId;
    this.assistantMailbox = state.assistantMailbox;
    this.draftID = state.draftID ?? 0;
    // The received message is the baseline: the autosave only stores revisions
    // newer than it, so an untouched detached message is not re-saved pointlessly.
    this.savedRevision = this.draftRevision;
  }

  private closeDetachChannel(): void {
    if (this.detachTimer) {
      clearTimeout(this.detachTimer);
      this.detachTimer = null;
    }
    if (this.detachChannel) {
      this.detachChannel.close();
      this.detachChannel = null;
    }
  }

  protected cancel(): void {
    this.finished = true;
    // The window the message was detached into is a popup this app opened, so
    // closing it is a real close. A navigation here would leave the user on a
    // bare composer with the shell hidden and no way back.
    if (this.receivedDetach) {
      window.close();
      return;
    }
    this.leaveComposer();
  }

  // leaveComposer finishes the message: a pane composer tells the mail view to
  // hide it, and a page composer navigates back to the mail list.
  private leaveComposer(): void {
    if (this.paneMode) {
      this.closed.emit();
      return;
    }
    void this.router.navigate(['/mail']);
  }

  // editSignature leaves the composer for the signature editor.
  //
  // The composer is not carried over, because a signature is not part of this
  // message: coming back means starting the message again, and the draft the user
  // was working on is still in Drafts. Saving the signature is on that page
  // rather than here, so that navigating here cannot change it by accident.
  protected editSignature(): void {
    void this.router.navigate(['/mail/signature']);
  }
}
