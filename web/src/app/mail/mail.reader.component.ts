import { CommonModule } from '@angular/common';
import {
  ChangeDetectionStrategy,
  Component,
  OnDestroy,
  effect,
  inject,
  input,
  output,
  signal,
} from '@angular/core';
import { AuthService } from '../core/auth/auth.service';
import { MailApi } from '../core/mail/mail-api';
import { ComposePrefill } from '../core/mail/compose-target';
import { Address, Attachment, Folder, MessageDetail } from '../core/mail/mail.models';
import { DriveFile, DriveView, FilesApi, FileConflictError } from '../core/files/files-api';
import { FileConflictDialogComponent } from '../core/files/file-conflict-dialog.component';
import { DomSanitizer, SafeResourceUrl } from '@angular/platform-browser';
import { errorMessage } from '../core/http-error';
import {
  FLAG_FLAGGED,
  FLAG_SEEN,
  MailIcon,
  addressLabel,
  buildReplyQuote,
  formatBytes,
  formatDate,
  hasFlag,
} from '../core/mail/ui';

// MailSelection names what the reader shows. The mail view owns this signal;
// the reader renders it and reports changes that need a list refresh back.
export type MailSelection =
  | { kind: 'message'; id: number }
  | { kind: 'thread'; key: string }
  | { kind: 'none' };

// The reading pane: one message with its body, attachments and actions, or a
// whole conversation. It loads what it is told to show and degrades to the
// plain text body when there is no HTML to render.
interface AttachmentMenu {
  x: number;
  y: number;
  attachment: Attachment;
}

interface MailCraftEditor {
  file: DriveFile;
  app: string;
  src: string;
  srcTrusted: SafeResourceUrl;
  ready: boolean;
  dirty: boolean;
  failed?: boolean;
}

// A save of the mail attachment copy refused because the stored file changed
// meanwhile (another window or device saved it): the user's bytes wait on the
// modal decision.
interface MailConflictSave {
  editor: MailCraftEditor;
  blob: Blob;
}

@Component({
  selector: 'app-mail-reader',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [CommonModule, MailIcon, FileConflictDialogComponent],
  // The host is the flex item in the three-pane row. Without this it is an
  // inline element, so the section inside can grow but the pane itself does
  // not, and the empty state only fills its own content.
  host: { class: 'flex min-h-0 min-w-0 flex-1' },
  template: `
    <section class="flex min-h-0 min-w-0 flex-1 flex-col bg-white">
      @if (error()) {
        <p class="border-b border-rose-200 bg-rose-50 px-4 py-2 text-sm text-rose-800">{{ error() }}</p>
      }
      @if (savedMsg()) {
        <p class="border-b border-emerald-200 bg-emerald-50 px-4 py-2 text-sm text-emerald-800">{{ savedMsg() }}</p>
      }
      @switch (mode()) {
        @case ('none') {
          <div class="flex flex-1 items-center justify-center p-8">
            <div class="text-center text-sm text-slate-400">
              <app-mail-icon name="inbox" [size]="40" />
              <p i18n="@@mailReader.select-a-message-to-read" class="mt-3">Select a message to read it.</p>
            </div>
          </div>
        }

        @case ('thread') {
          <div class="border-b border-slate-200 px-4 py-3">
            <button class="mail-btn mb-2 md:hidden" (click)="closeReader()">
              <app-mail-icon name="chevron_left" /> <span i18n="@@mailReader.close">Close</span>
            </button>
            <h2 i18n="@@mailReader.conversation" class="text-base font-semibold text-slate-900">Conversation</h2>
            <p class="mt-0.5 text-xs text-slate-500">
              {{ thread().length }} message(s) · click one to read it
            </p>
          </div>
          <div class="min-h-0 flex-1 overflow-y-auto">
            @for (m of thread(); track m.id) {
              <button
                class="block w-full border-b border-slate-100 px-4 py-3 text-left transition hover:bg-slate-50"
                (click)="showFromThread(m)"
              >
                <div class="flex items-baseline justify-between gap-2 text-sm">
                  <span class="font-medium text-slate-900">
                    {{ (m.from ?? []).map(addressLabel).join(', ') || m.from_name }}
                  </span>
                  <span class="shrink-0 text-xs text-slate-400">{{ formatDate(m.date) }}</span>
                </div>
                <p class="mt-0.5 truncate text-sm text-slate-700">{{ m.subject }}</p>
                @if (m.text_body) {
                  <p class="mt-0.5 truncate text-xs text-slate-400">
                    {{ m.text_body | slice:0:140 }}
                  </p>
                }
              </button>
            }
          </div>
        }

        @case ('message') {
          @if (loading()) {
            <div i18n="@@mailReader.loading" class="flex flex-1 items-center justify-center text-sm text-slate-400">
              Loading…
            </div>
          } @else if (detail()) {
            <div class="flex flex-wrap items-center gap-x-1 gap-y-1 border-b border-slate-200 px-3 py-1.5">
              <button class="mail-btn md:hidden" (click)="closeReader()">
                <app-mail-icon name="chevron_left" /> <span i18n="@@mailReader.close">Close</span>
              </button>
              <button class="mail-btn" (click)="reply(false)">
                <app-mail-icon i18n="@@mailReader.reply" name="reply" /> Reply
              </button>
              <button class="mail-btn" (click)="reply(true)">
                <app-mail-icon i18n="@@mailReader.reply-all" name="users" /> Reply all
              </button>
              <button class="mail-btn" (click)="forward()">
                <app-mail-icon i18n="@@mailReader.forward" name="arrow" /> Forward
              </button>
              <button class="mail-btn" (click)="editAsNew()" [disabled]="busy()">
                <app-mail-icon name="edit" /> <span i18n="@@mailReader.edit-as-new">Edit as new</span>
              </button>
              <span class="mx-1 h-5 w-px bg-slate-200"></span>
              <select
                class="mail-select"
                aria-label="Move to folder"
                [value]="moveTarget()"
                (change)="onMoveSelect($event)"
              >
                <option i18n="@@mailReader.move-to" value="" disabled>Move to…</option>
                @for (f of folders(); track f.id) {
                  <option [value]="f.id">{{ f.name }}</option>
                }
              </select>
              <button class="mail-btn" (click)="trash()" [disabled]="busy()">
                <app-mail-icon i18n="@@mailReader.trash" name="trash" /> Trash
              </button>
              <button class="mail-btn mail-btn-danger" (click)="deleteForever($event)" [disabled]="busy()">
                <app-mail-icon i18n="@@mailReader.delete" name="x" /> Delete
              </button>
              <span class="mx-1 h-5 w-px bg-slate-200"></span>
              <button class="mail-btn" (click)="toggleRead()" [disabled]="busy()">
                <app-mail-icon name="inbox" /> @if (hasSeen()) { <span i18n="@@mailReader.unread">Unread</span> } @else { <span i18n="@@mailReader.read">Read</span> }
              </button>
              <button class="mail-btn" (click)="toggleFlag()" [disabled]="busy()">
                <app-mail-icon name="flag" /> @if (hasFlagged()) { <span i18n="@@mailReader.unflag">Unflag</span> } @else { <span i18n="@@mailReader.flag">Flag</span> }
              </button>
              <button class="mail-btn" (click)="downloadEml()" [disabled]="busy()">
                <app-mail-icon i18n="@@mailReader.eml" name="download" /> .eml
              </button>
              @if (detail()?.thread_key) {
                <button class="mail-btn ml-auto" (click)="viewConversation()">
                  <app-mail-icon i18n="@@mailReader.conversation-2" name="conversation" /> Conversation
                </button>
              }
            </div>

            <div class="border-b border-slate-200 px-4 py-3">
              <h2 class="text-base font-semibold text-slate-900">{{ detail()?.subject }}</h2>
              <div class="mt-1 flex flex-wrap items-center gap-x-2 text-sm text-slate-600">
                <span class="font-medium text-slate-900">
                  {{ (detail()?.from ?? []).map(addressLabel).join(', ') || detail()?.from_name }}
                </span>
                <span class="text-slate-300">·</span>
                <span>{{ formatDate(detail()?.date ?? '') }}</span>
              </div>
              @if ((detail()?.to?.length ?? 0) > 0) {
                <p class="mt-0.5 text-xs text-slate-500">
                  To: {{ (detail()?.to ?? []).map(addressLabel).join(', ') }}
                  @if ((detail()?.cc?.length ?? 0) > 0) {
                    &nbsp;·&nbsp; Cc: {{ (detail()?.cc ?? []).map(addressLabel).join(', ') }}
                  }
                  @if ((detail()?.bcc?.length ?? 0) > 0) {
                    &nbsp;·&nbsp; Bcc: {{ (detail()?.bcc ?? []).map(addressLabel).join(', ') }}
                  }
                </p>
              }
            </div>

            <div class="flex min-h-0 flex-1 flex-col">
              @if (detail()?.html_body) {
                <iframe
                  sandbox
                  title="message body"
                  class="min-h-0 w-full flex-1 bg-white"
                  [srcdoc]="srcdoc() ?? 'Loading…'"
                ></iframe>
              } @else if (detail()?.text_body) {
                <pre
                  class="min-h-0 w-full flex-1 overflow-y-auto whitespace-pre-wrap p-4 font-sans text-sm leading-relaxed text-slate-800"
                  >{{ detail()?.text_body }}</pre
                >
              } @else {
                <p i18n="@@mailReader.this-message-has-no-readable" class="p-4 text-sm text-slate-500">This message has no readable body.</p>
              }
            </div>

            @if ((detail()?.attachments ?? []).length > 0) {
              <div class="border-t border-slate-200 px-4 py-3">
                <h3 i18n="@@mailReader.attachments" class="text-xs font-semibold uppercase tracking-wide text-slate-400">
                  Attachments
                </h3>
                <div class="mt-2 flex flex-wrap gap-2">
                  @for (a of detail()?.attachments ?? []; track a.index) {
                    <button
                      class="flex items-center gap-2 rounded-lg border border-slate-200 bg-slate-50 px-3 py-2 text-left transition hover:bg-slate-100"
                      (click)="downloadAttachment(a)"
                      (contextmenu)="openAttachmentMenu($event, a)"
                      [title]="'Download ' + a.filename + ' (right-click for Open with)'"
                    >
                      <app-mail-icon name="clip" class="text-slate-400" />
                      <span>
                        <span class="block max-w-56 truncate text-sm font-medium text-slate-800">
                          {{ a.filename }}
                        </span>
                        <span class="block text-xs text-slate-400">
                          {{ formatBytes(a.size) }} · {{ a.mime_type }}
                        </span>
                      </span>
                    </button>
                  }
                </div>
              </div>
            }

            <details class="border-t border-slate-200 px-4 py-3">
              <summary i18n="@@mailReader.details" class="cursor-pointer text-xs font-medium text-slate-500">Details</summary>
              <dl class="mt-2 max-h-48 overflow-y-auto text-xs">
                @for (h of detail()?.headers ?? []; track h.name) {
                  <div class="flex gap-2 border-b border-slate-100 py-1">
                    <dt class="w-36 shrink-0 break-all font-mono text-slate-500">{{ h.name }}</dt>
                    <dd class="break-all text-slate-700">{{ h.value }}</dd>
                  </div>
                }
              </dl>
            </details>
          }
        }
      }

      @if (attachmentMenu(); as m) {
        <div class="fixed inset-0 z-40" (click)="closeAttachmentMenu()" (contextmenu)="closeAttachmentMenu()">
          <div class="fixed z-50 min-w-48 overflow-hidden rounded-lg border border-slate-200 bg-white py-1 shadow-xl"
            [style.left.px]="m.x" [style.top.px]="m.y" (click)="$event.stopPropagation()">
            <button i18n="@@mailReader.download" type="button" (click)="closeAttachmentMenu(); downloadAttachment(m.attachment)"
              class="block w-full px-3 py-1.5 text-left text-sm hover:bg-slate-50">Download</button>
            <button i18n="@@mailReader.save-to-files" type="button" (click)="openSaveToFiles(m.attachment)"
              class="block w-full px-3 py-1.5 text-left text-sm hover:bg-slate-50">Save to Files</button>
            @if (craftForAttachment(m.attachment.filename); as craft) {
              <button i18n="@@mailReader.open-in-craft-label" type="button" (click)="openAttachmentWithCraft(m.attachment)"
                class="block w-full px-3 py-1.5 text-left text-sm hover:bg-slate-50">Open in {{ craft.label }}</button>
            }
          </div>
        </div>
      }

      @if (saveToFilesOpen()) {
        <div class="fixed inset-0 z-40 flex items-center justify-center bg-slate-900/40 p-4" (click)="closeSaveToFiles()">
          <div class="max-h-[80vh] w-full max-w-lg overflow-auto rounded-2xl bg-white p-4 shadow-xl" (click)="$event.stopPropagation()">
            <div class="flex items-center justify-between gap-3">
              <div>
                <h2 i18n="@@mailReader.save-to-files-title" class="text-base font-semibold text-slate-900">Save to Files</h2>
                <p class="mt-0.5 truncate text-xs text-slate-500">{{ saveToFilesAttachment()?.filename }}</p>
              </div>
              <button i18n="@@mailReader.close-2" type="button" (click)="closeSaveToFiles()" class="rounded px-2 py-1 text-sm text-slate-500 hover:bg-slate-100">Close</button>
            </div>
            <div class="mt-3 flex flex-wrap items-center gap-2 border-b border-slate-100 pb-2 text-sm text-slate-600">
              <button type="button" (click)="saveToFilesUp()" class="rounded border border-slate-300 px-2 py-1 text-slate-700 hover:bg-slate-50">⬆️ Up</button>
              @if (saveToFilesView(); as view) { <span class="font-medium text-slate-900">{{ view.folder.name }}</span> }
            </div>
            @if (saveToFilesLoading()) {
              <p i18n="@@mailReader.save-to-files-loading" class="py-6 text-center text-sm text-slate-500">Loading folders…</p>
            } @else if (saveToFilesView(); as view) {
              @if (view.folders.length === 0) {
                <p i18n="@@mailReader.save-to-files-no-folders" class="py-4 text-center text-sm text-slate-400">No folders here — save to this one, or go up and make one in Files.</p>
              } @else {
                <ul class="mt-1">
                  @for (folder of view.folders; track folder.id) {
                    <li>
                      <button type="button" (click)="saveToFilesOpenFolder(folder.id)" class="flex w-full items-center gap-2 rounded py-2 pl-1 pr-2 text-left text-sm text-slate-700 hover:bg-slate-50">
                        <span aria-hidden="true">📁</span><span class="truncate">{{ folder.name }}</span>
                      </button>
                    </li>
                  }
                </ul>
              }
              <div class="mt-3 flex items-center justify-end gap-2 border-t border-slate-100 pt-3">
                <button type="button" class="rounded-lg border border-slate-300 px-3 py-1.5 text-sm text-slate-700 hover:bg-slate-50" (click)="closeSaveToFiles()" i18n="@@mailReader.cancel">Cancel</button>
                <button type="button" class="rounded-lg bg-brand-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-brand-700 disabled:opacity-50"
                  [disabled]="saveToFilesBusy() || view.level !== 'write'" (click)="saveToFilesHere()">
                  @if (saveToFilesBusy()) { <span i18n="@@mailReader.save-to-files-saving">Saving…</span> } @else { <span i18n="@@mailReader.save-to-files-here">Save here</span> }
                </button>
              </div>
            }
          </div>
        </div>
      }

      @if (craftEditor(); as ed) {
        <div class="fixed inset-0 z-50 flex flex-col bg-white">
          <header class="flex items-center justify-between gap-3 border-b border-slate-200 px-4 py-2">
            <div class="min-w-0">
              <p class="truncate text-sm font-semibold text-slate-900">{{ ed.file.name }}</p>
              <p class="text-xs text-slate-500">{{ ed.dirty ? 'unsaved changes' : 'saved' }}{{ craftMessage() ? ' · ' + craftMessage() : '' }}</p>
            </div>
            <button i18n="@@mailReader.close" type="button" (click)="closeCraft()" class="rounded-lg bg-slate-800 px-3 py-1.5 text-sm text-white hover:bg-slate-900">Close</button>
          </header>
          <div class="relative flex min-h-0 flex-1">
            <iframe data-mail-craft [src]="ed.srcTrusted" title="{{ ed.file.name }}" class="min-h-0 w-full flex-1 border-0"></iframe>
            @if (ed.app !== 'solidcraft' && !ed.ready && !ed.failed) {
              <div class="craft-loading absolute inset-0 z-10 flex flex-col items-center justify-center gap-3 bg-white/95 px-4 text-center" role="status" aria-live="polite" data-testid="craft-loading">
                <p class="text-sm font-medium text-slate-700" i18n="@@craft.loading">Loading editor…</p>
                <div class="craft-loading-track h-1.5 w-56 max-w-full overflow-hidden rounded-full bg-slate-200">
                  <div class="craft-loading-bar h-full rounded-full bg-brand-600"></div>
                </div>
              </div>
            }
          </div>
        </div>
      }
      @if (conflict(); as c) {
        <app-file-conflict-dialog
          [suggestedName]="suggestMailConflictName(c.editor.file.name)"
          (saveAs)="resolveMailConflictSaveAs($event)"
          (overwrite)="resolveMailConflictOverwrite()"
          (discard)="resolveMailConflictDiscard()"
        />
      }
    </section>
  `,
  styles: [
    `.mail-btn {
      display: inline-flex;
      align-items: center;
      gap: 6px;
      border-radius: 0.5rem;
      border: 1px solid #cbd5e1;
      padding: 6px 10px;
      font-size: 12px;
      font-weight: 500;
      color: #334155;
      transition: background 0.15s;
    }
    .mail-btn:hover { background: #f1f5f9; }
    .mail-btn:disabled { cursor: not-allowed; opacity: 0.5; }
    .mail-btn:disabled:hover { background: transparent; }
    .mail-btn-danger { border-color: #fda4af; color: #e11d48; }
    .mail-btn-danger:hover { background: #fff1f2; }
    .mail-select {
      border-radius: 0.5rem;
      border: 1px solid #cbd5e1;
      background: #fff;
      padding: 6px 8px;
      font-size: 12px;
      font-weight: 500;
      color: #334155;
    }
    .craft-loading { backdrop-filter: blur(2px); }
    :host-context([data-theme="dark"]) .craft-loading { background: rgba(15, 23, 42, 0.94); }
    .craft-loading-bar {
      width: 45%;
      animation: craft-loading-slide 1.25s ease-in-out infinite;
    }
    @keyframes craft-loading-slide {
      0% { transform: translateX(-110%); }
      100% { transform: translateX(235%); }
    }
    @media (prefers-reduced-motion: reduce) {
      .craft-loading-bar { width: 100%; animation: none; }
    }
    :host-context([data-theme="dark"]) .mail-btn {
      border-color: #334155;
      color: #cbd5e1;
    }
    :host-context([data-theme="dark"]) .mail-btn:hover { background: #334155; }
    :host-context([data-theme="dark"]) .mail-btn-danger {
      border-color: #9f1239;
      color: #fb7185;
    }
    :host-context([data-theme="dark"]) .mail-btn-danger:hover { background: #4c0519; }
    :host-context([data-theme="dark"]) .mail-select {
      border-color: #334155;
      background: #1e293b;
      color: #cbd5e1;
    }
    .mail-btn app-mail-icon { margin-top: 0; }
  `,
  ],
})
export class MailReaderComponent implements OnDestroy {
  private readonly api = inject(MailApi);
  private readonly files = inject(FilesApi);
  private readonly sanitizer = inject(DomSanitizer);
  private readonly auth = inject(AuthService);

  readonly selection = input.required<MailSelection>();
  readonly folders = input.required<Folder[]>();
  // mailboxOwner is the shared mailbox the opened message lives in. It is
  // undefined for the user's own mail, and the server ignores it then.
  readonly mailboxOwner = input<string | undefined>(undefined);
  readonly changed = output<void>();
  readonly closed = output<void>();
  // compose asks the mail view to open the composer pane prefilled with a
  // reply, forward or "edit as new" — instead of the reader navigating away to
  // a separate compose page.
  readonly compose = output<ComposePrefill>();

  protected readonly mode = signal<'none' | 'message' | 'thread'>('none');
  protected readonly detail = signal<MessageDetail | null>(null);
  protected readonly thread = signal<MessageDetail[]>([]);
  protected readonly srcdoc = signal<string | null>(null);
  protected readonly loading = signal(false);
  protected readonly busy = signal(false);
  protected readonly error = signal('');
  protected readonly moveTarget = signal('');
  protected readonly attachmentMenu = signal<AttachmentMenu | null>(null);
  // The "Save to Files" folder picker: the attachment being saved, the folder
  // currently being browsed, and the two busy flags (loading a folder, writing
  // the file).
  protected readonly saveToFilesOpen = signal(false);
  protected readonly saveToFilesLoading = signal(false);
  protected readonly saveToFilesBusy = signal(false);
  protected readonly saveToFilesView = signal<DriveView | null>(null);
  protected readonly saveToFilesAttachment = signal<Attachment | null>(null);
  protected readonly craftEditor = signal<MailCraftEditor | null>(null);
  protected readonly craftMessage = signal('');
  // savedMsg is the reader's transient success line (an attachment saved to
  // Files), shown as a banner above the message.
  protected readonly savedMsg = signal('');
  protected readonly conflict = signal<MailConflictSave | null>(null);

  protected readonly addressLabel = addressLabel;
  protected readonly formatDate = formatDate;
  protected readonly formatBytes = formatBytes;

  private loadSeq = 0;

  constructor() {
    window.addEventListener('message', this.onCraftMessage);
    effect(() => {
      const sel = this.selection();
      this.error.set('');
      this.moveTarget.set('');
      if (sel.kind === 'none') {
        this.loadSeq++;
        this.mode.set('none');
        this.detail.set(null);
        this.thread.set([]);
        this.srcdoc.set(null);
        return;
      }
      void this.load(sel);
    });
  }

  ngOnDestroy(): void {
    window.removeEventListener('message', this.onCraftMessage);
  }

  protected craftForAttachment(filename: string): { app: string; label: string } | null {
    return craftForAttachment(filename);
  }

  protected openAttachmentMenu(event: MouseEvent, attachment: Attachment): void {
    event.preventDefault();
    this.attachmentMenu.set({ x: event.clientX, y: event.clientY, attachment });
  }

  protected closeReader(): void {
    this.closed.emit();
  }

  protected closeAttachmentMenu(): void {
    this.attachmentMenu.set(null);
  }

  // --- save an attachment to Files --------------------------------------------

  // openSaveToFiles opens the folder picker on the drive's top level. The
  // attachment is kept so the save knows what to write once a folder is chosen.
  protected openSaveToFiles(attachment: Attachment): void {
    this.closeAttachmentMenu();
    this.saveToFilesAttachment.set(attachment);
    this.saveToFilesOpen.set(true);
    this.saveToFilesLoading.set(true);
    this.error.set('');
    this.files
      .home(0, 200)
      .then((view) => this.saveToFilesView.set(view))
      .catch((err) => this.error.set(errorMessage(err)))
      .finally(() => this.saveToFilesLoading.set(false));
  }

  protected closeSaveToFiles(): void {
    this.saveToFilesOpen.set(false);
    this.saveToFilesView.set(null);
    this.saveToFilesAttachment.set(null);
  }

  protected saveToFilesOpenFolder(id: number): void {
    this.saveToFilesLoading.set(true);
    this.files
      .browsePage(id, 0, 200)
      .then((view) => this.saveToFilesView.set(view))
      .catch((err) => this.error.set(errorMessage(err)))
      .finally(() => this.saveToFilesLoading.set(false));
  }

  protected saveToFilesUp(): void {
    const view = this.saveToFilesView();
    const crumbs = view?.breadcrumb ?? [];
    if (crumbs.length > 1) {
      this.saveToFilesOpenFolder(crumbs[crumbs.length - 2].id);
      return;
    }
    this.closeSaveToFiles();
  }

  // saveToFilesHere writes the attachment into the folder being browsed: the
  // bytes are fetched from the mail server and uploaded to the drive as a new
  // file, named after the attachment. A folder without write access cannot be
  // chosen, so the upload is only offered where it can succeed.
  protected async saveToFilesHere(): Promise<void> {
    const attachment = this.saveToFilesAttachment();
    const view = this.saveToFilesView();
    const detail = this.detail();
    if (!attachment || !view || !detail) return;
    this.saveToFilesBusy.set(true);
    this.error.set('');
    try {
      const blob = await this.api.attachment(detail.id, attachment.index, this.mailboxOwner());
      const file = new File([blob], attachment.filename || 'attachment', {
        type: attachment.mime_type || blob.type || 'application/octet-stream',
      });
      const saved = await this.files.upload(view.folder.id, file);
      this.closeSaveToFiles();
      this.savedMsg.set(`“${saved.name}” saved to Files.`);
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.saveToFilesBusy.set(false);
    }
  }

  protected async openAttachmentWithCraft(attachment: Attachment): Promise<void> {
    const craft = craftForAttachment(attachment.filename);
    const detail = this.detail();
    if (!craft || !detail) return;
    this.closeAttachmentMenu();
    this.busy.set(true);
    this.error.set('');
    this.craftMessage.set('');
    try {
      const copied = await this.api.attachmentToDrive(detail.id, attachment.index, this.mailboxOwner());
      const file = copied.file;
      if (!file.craft_url || file.craft_available === false) {
        this.error.set(`${craft.label} is not installed. Install the optional linchange-craft package first.`);
        return;
      }
      const backend = document.createElement('canvas').getContext('webgl2') ? 'webgl2' : 'webgpu';
      let src: string;
      if (file.craft_app === 'solidcraft') {
        const link = await this.files.craftLink(file.id);
        const params = new URLSearchParams({ webgl: '1', open: link.url });
        src = `${file.craft_url}${file.craft_url.includes('?') ? '&' : '?'}${params.toString()}`;
      } else {
        const params = new URLSearchParams({ host: 'parent', author: this.auth.user() ?? '' });
        // MarkText (Muya) is a DOM editor and takes no WebGL flag; Blender
        // chooses WebGPU itself.
        if (backend === 'webgl2' && file.craft_app !== 'marktext' && file.craft_app !== 'blender') params.set('webgl', '1');
        src = `${file.craft_url}${file.craft_url.includes('?') ? '&' : '?'}${params.toString()}`;
      }
      this.craftEditor.set({
        file,
        app: file.craft_app ?? craft.app,
        src,
        srcTrusted: this.sanitizer.bypassSecurityTrustResourceUrl(src),
        ready: false,
        dirty: false,
      });
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  protected closeCraft(): void {
    this.craftEditor.set(null);
  }

  private readonly onCraftMessage = (event: MessageEvent): void => {
    const editor = this.craftEditor();
    const frame = document.querySelector<HTMLIFrameElement>('iframe[data-mail-craft]');
    if (!editor || !frame || event.source !== frame.contentWindow) return;
    const type = String(event.data?.type ?? '');
    const prefix = `${editor.app}:`;
    if (!type.startsWith(prefix)) return;
    const action = type.slice(prefix.length);
    if (action === 'ready') {
      void this.sendAttachmentToCraft(editor, frame);
      return;
    }
    if (action === 'dirty') {
      this.craftEditor.set({ ...editor, dirty: Boolean(event.data?.dirty) });
      return;
    }
    if (action === 'save') {
      void this.saveCraftBytes(editor, event.data);
      return;
    }
    if (action === 'failed') {
      this.craftEditor.set({ ...editor, failed: true });
      this.error.set(String(event.data?.error ?? `${editor.app} could not start.`));
    }
  };

  private async sendAttachmentToCraft(editor: MailCraftEditor, frame: HTMLIFrameElement): Promise<void> {
    try {
      const blob = await this.files.download(editor.file.id);
      const bytes = await blob.arrayBuffer();
      frame.contentWindow?.postMessage(
        { type: `${editor.app}:open`, name: editor.file.name, bytes },
        window.location.origin,
        [bytes],
      );
      this.craftEditor.set({ ...editor, ready: true });
      if ((editor.app === 'latexcraft' || editor.app === 'fieldcraft' || editor.app === 'blender') && editor.file.id > 0) {
        let access: { url: string; token: string } = { url: '', token: '' };
        try {
          access = await this.files.webdavToken(editor.file.id);
        } catch {
          // referenced files are optional
        }
        frame.contentWindow?.postMessage(
          { type: `${editor.app}:webdav`, url: access.url, token: access.token },
          window.location.origin,
        );
      }
    } catch (err) {
      this.error.set(errorMessage(err));
    }
  }

  private async saveCraftBytes(editor: MailCraftEditor, data: Record<string, unknown>): Promise<void> {
    const bytes = data?.['bytes'] as ArrayBuffer | undefined;
    if (!bytes) return;
    this.busy.set(true);
    try {
      const blob = new Blob([bytes], { type: editor.file.mime || 'application/octet-stream' });
      // The save carries the revision the copy was opened at, so a copy that
      // changed meanwhile is refused instead of silently overwritten.
      const saved = await this.files.replace(editor.file.id, blob, editor.file.sha256 || undefined);
      this.craftEditor.set({ ...editor, file: saved, dirty: false });
      this.craftMessage.set('Saved to the copy in Files.');
    } catch (err) {
      if (err instanceof FileConflictError) {
        this.conflict.set({
          editor: { ...editor, file: err.current },
          blob: new Blob([bytes], { type: editor.file.mime || 'application/octet-stream' }),
        });
        return;
      }
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  // --- attachment-copy conflicts ---------------------------------------------

  // Save under another name: the user's version goes into the same folder as
  // a new file and the editor follows it, so further saves stay conditional.
  protected async resolveMailConflictSaveAs(name: string): Promise<void> {
    const c = this.conflict();
    if (!c) return;
    this.conflict.set(null);
    this.busy.set(true);
    try {
      const file = new File([c.blob], name, { type: c.blob.type });
      const saved = await this.files.upload(c.editor.file.folder_id, file);
      this.craftEditor.set({ ...c.editor, file: saved, dirty: false });
      this.craftMessage.set(`Saved “${saved.name}” to Files.`);
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  protected async resolveMailConflictOverwrite(): Promise<void> {
    const c = this.conflict();
    if (!c) return;
    this.conflict.set(null);
    this.busy.set(true);
    try {
      // No revision named: the user chose to overwrite the stored copy.
      const saved = await this.files.replace(c.editor.file.id, c.blob);
      this.craftEditor.set({ ...c.editor, file: saved, dirty: false });
      this.craftMessage.set('Saved to the copy in Files.');
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  // Discard: the local bytes are dropped and the stored version is loaded
  // back into the editor, so what the user sees is what the server holds.
  protected async resolveMailConflictDiscard(): Promise<void> {
    const c = this.conflict();
    if (!c) return;
    this.conflict.set(null);
    const frame = document.querySelector<HTMLIFrameElement>('iframe[data-mail-craft]');
    if (!frame?.contentWindow) return;
    try {
      const blob = await this.files.download(c.editor.file.id);
      const bytes = await blob.arrayBuffer();
      frame.contentWindow.postMessage(
        { type: `${c.editor.app}:open`, name: c.editor.file.name, bytes },
        window.location.origin,
        [bytes],
      );
      this.craftEditor.set({ ...c.editor, dirty: false });
      if (c.editor.app === 'latexcraft' || c.editor.app === 'fieldcraft' || c.editor.app === 'blender') {
        let access: { url: string; token: string } = { url: '', token: '' };
        try {
          access = await this.files.webdavToken(c.editor.file.id);
        } catch {
          // referenced files are optional
        }
        frame.contentWindow.postMessage(
          { type: `${c.editor.app}:webdav`, url: access.url, token: access.token },
          window.location.origin,
        );
      }
    } catch (err) {
      this.error.set(errorMessage(err));
    }
  }

  // A name for the user's version when they choose to save it aside.
  protected suggestMailConflictName(storedName: string): string {
    const dot = storedName.lastIndexOf('.');
    const base = dot > 0 ? storedName.slice(0, dot) : storedName;
    const ext = dot > 0 ? storedName.slice(dot) : '';
    return `${base} (conflicted copy)${ext}`;
  }

  protected hasSeen(): boolean {
    return hasFlag(this.detail()?.flags ?? [], FLAG_SEEN);
  }

  protected hasFlagged(): boolean {
    return hasFlag(this.detail()?.flags ?? [], FLAG_FLAGGED);
  }

  // --- selection loading -----------------------------------------------------

  private async load(sel: MailSelection): Promise<void> {
    const seq = ++this.loadSeq;
    this.loading.set(true);
    this.savedMsg.set('');
    try {
      if (sel.kind === 'message') {
        const d = await this.api.get(sel.id, this.mailboxOwner());
        if (seq !== this.loadSeq) return;
        this.detail.set(d);
        this.thread.set([]);
        this.mode.set('message');
        this.loading.set(false);
        // Opening is what marks it read; the server does not, and the list
        // learns about it through changed.
        if (!hasFlag(d.flags, FLAG_SEEN)) {
          await this.api.markRead(sel.id, true, this.mailboxOwner()).catch(() => undefined);
          this.changed.emit();
        }
        void this.renderBody(d);
      } else if (sel.kind === 'thread') {
        const res = await this.api.thread(sel.key, this.mailboxOwner());
        if (seq !== this.loadSeq) return;
        this.thread.set(res.messages);
        this.detail.set(null);
        this.srcdoc.set(null);
        this.mode.set('thread');
        this.loading.set(false);
      }
    } catch (err) {
      if (seq !== this.loadSeq) return;
      this.error.set(errorMessage(err));
      this.loading.set(false);
    }
  }

  // The body renders in a sandboxed frame: no scripts, no same-origin access,
  // no top-level form submission, so hostile markup can be looked at but do
  // nothing to the app. cid: references are swapped for the inline parts'
  // data URLs first, because the frame could never fetch them itself.
  private async renderBody(d: MessageDetail): Promise<void> {
    const seq = this.loadSeq;
    this.srcdoc.set(null);
    const html = d.html_body ?? '';
    if (!html) return;
    const images = d.inline_images ?? [];
    const swapped: Array<[string, string]> = [];
    await Promise.all(
      images.map(async (img) => {
        try {
          const blob = await this.api.inlineImage(d.id, img.content_id, this.mailboxOwner());
          swapped.push([img.content_id, await this.toDataUrl(blob)]);
        } catch {
          // A part that will not load degrades to a broken reference inside
          // the frame; the rest of the body still renders.
        }
      }),
    );
    if (seq !== this.loadSeq) return;
    let out = `<base target="_blank">\n${html}`;
    for (const [cid, dataUrl] of swapped) {
      out = out.split(`cid:${cid}`).join(dataUrl).split(`cid<${cid}>`).join(dataUrl);
    }
    this.srcdoc.set(out);
  }

  private toDataUrl(blob: Blob): Promise<string> {
    return new Promise((resolve, reject) => {
      const fr = new FileReader();
      fr.onload = () => resolve(String(fr.result));
      fr.onerror = () => reject(fr.error ?? new Error('read failed'));
      fr.readAsDataURL(blob);
    });
  }

  // --- thread view -----------------------------------------------------------

  protected showFromThread(m: MessageDetail): void {
    this.detail.set(m);
    this.srcdoc.set(null);
    this.mode.set('message');
    if (m.html_body) {
      void this.renderBody(m);
    }
  }

  protected viewConversation(): void {
    const d = this.detail();
    if (d?.thread_key) {
      void this.load({ kind: 'thread', key: d.thread_key });
    }
  }

  // --- composing from the reader ----------------------------------------------

  private header(d: MessageDetail, name: string): string {
    const n = name.toLowerCase();
    return (d.headers ?? []).find((h) => h.name.toLowerCase() === n)?.value ?? '';
  }

  protected reply(all: boolean): void {
    const d = this.detail();
    if (!d) return;
    const me = this.auth.user();
    const sender = d.reply_to?.length ? d.reply_to : d.from ?? [];
    const to = all ? this.collectRecipients(d, me) : [...sender];
    const msgId = this.header(d, 'message-id');
    const references = this.header(d, 'references')
      ? this.header(d, 'references')
          .split(/\s+/)
          .filter(Boolean)
      : [];
    if (msgId) references.push(msgId);
    const subject = /^re:/i.test(d.subject) ? d.subject : `Re: ${d.subject}`;
    const quote = buildReplyQuote(
      `On ${formatDate(d.date)}, ${(d.from ?? []).map(addressLabel).join(', ')} wrote:`,
      d.html_body ?? '',
      d.text_body ?? '',
    );
    this.compose.emit({
      to,
      subject,
      in_reply_to: msgId,
      references,
      reply_label: `in reply to ${(d.from ?? []).map(addressLabel).join(', ')}`,
      message_id: d.id,
      quoted_html: quote.quoted_html,
      quoted_text: quote.quoted_text,
      mailbox: this.mailboxOwner(),
    });
  }

  private collectRecipients(d: MessageDetail, me: string): Address[] {
    const out: Address[] = [];
    const seen = new Set<string>();
    const add = (a: Address): void => {
      const k = a.address.toLowerCase();
      if (!seen.has(k) && k !== me.toLowerCase()) {
        seen.add(k);
        out.push(a);
      }
    };
    (d.reply_to?.length ? d.reply_to : d.from ?? []).forEach(add);
    d.to?.forEach(add);
    d.cc?.forEach(add);
    return out;
  }

  protected forward(): void {
    const d = this.detail();
    if (!d) return;
    const quote = buildReplyQuote(
      `---------- Forwarded message ----------\nFrom: ${(d.from ?? []).map(addressLabel).join(', ')}\nDate: ${formatDate(d.date)}\nSubject: ${d.subject}`,
      d.html_body ?? '',
      d.text_body ?? '',
    );
    this.compose.emit({
      to: [],
      subject: /^fwd:/i.test(d.subject) ? d.subject : `Fwd: ${d.subject}`,
      reply_label: 'forwarding',
      message_id: d.id,
      // The forwarded message is read as context from the mailbox it lives
      // in, which for a forward is not where the sent copy is filed.
      context_mailbox: this.mailboxOwner(),
      quoted_html: quote.quoted_html,
      quoted_text: quote.quoted_text,
    });
  }

  // editAsNew opens the message's own content — recipients, subject and body —
  // as an editable message, without the attribution line a reply or forward
  // adds. A draft is edited in place (its id carried over, so saving replaces
  // it); any other message starts a fresh one and leaves the original alone.
  protected editAsNew(): void {
    const d = this.detail();
    if (!d) return;
    const isDraft = (d.flags ?? []).includes('\\Draft');
    this.compose.emit({
      to: d.to ?? [],
      cc: d.cc ?? [],
      subject: d.subject,
      quoted_html: d.html_body ?? '',
      quoted_text: d.text_body ?? '',
      draft_id: isDraft ? d.id : undefined,
      message_id: d.id,
      mailbox: d.from?.[0]?.address || this.mailboxOwner(),
    });
  }

  // --- message actions ---------------------------------------------------------

  protected onMoveSelect(event: Event): void {
    const value = (event.target as HTMLSelectElement).value;
    void this.moveTo(value);
  }

  protected async moveTo(folderId: string): Promise<void> {
    const d = this.detail();
    const id = Number(folderId);
    if (!d || !id) return;
    this.busy.set(true);
    this.error.set('');
    try {
      await this.api.move([d.id], id, this.mailboxOwner());
      this.moveTarget.set('');
      this.changed.emit();
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  protected async trash(): Promise<void> {
    const d = this.detail();
    if (!d) return;
    this.busy.set(true);
    this.error.set('');
    try {
      await this.api.trash([d.id], this.mailboxOwner());
      this.changed.emit();
      this.closed.emit();
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  protected async deleteForever(event: MouseEvent): Promise<void> {
    const d = this.detail();
    if (!d) return;
    // Require Shift+Click to prevent accidental deletions.
    if (!event.shiftKey) {
      alert('Hold Shift and click again to delete permanently.');
      return;
    }
    if (!confirm('Delete this message permanently? This cannot be undone.')) return;
    this.busy.set(true);
    this.error.set('');
    try {
      await this.api.delete([d.id], this.mailboxOwner());
      this.changed.emit();
      this.closed.emit();
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  protected async toggleRead(): Promise<void> {
    const d = this.detail();
    if (!d) return;
    const read = !hasFlag(d.flags, FLAG_SEEN);
    this.busy.set(true);
    this.error.set('');
    try {
      await this.api.markRead(d.id, read, this.mailboxOwner());
      this.changed.emit();
      await this.reload();
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  protected async toggleFlag(): Promise<void> {
    const d = this.detail();
    if (!d) return;
    const set = !hasFlag(d.flags, FLAG_FLAGGED);
    this.busy.set(true);
    this.error.set('');
    try {
      await this.api.setFlag(d.id, FLAG_FLAGGED, set, this.mailboxOwner());
      await this.reload();
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  private async reload(): Promise<void> {
    const d = this.detail();
    if (!d) return;
    const fresh = await this.api.get(d.id, this.mailboxOwner());
    this.detail.set(fresh);
  }

  protected async downloadEml(): Promise<void> {
    const d = this.detail();
    if (!d) return;
    this.busy.set(true);
    this.error.set('');
    try {
      await this.download(await this.api.raw(d.id, this.mailboxOwner()), `${d.subject || String(d.id)}.eml`);
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  protected async downloadAttachment(a: { index: number; filename: string }): Promise<void> {
    const d = this.detail();
    if (!d) return;
    this.busy.set(true);
    this.error.set('');
    try {
      await this.download(await this.api.attachment(d.id, a.index, this.mailboxOwner()), a.filename);
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  private download(blob: Blob, filename: string): Promise<void> {
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = filename;
    document.body.appendChild(a);
    a.click();
    a.remove();
    setTimeout(() => URL.revokeObjectURL(url), 10_000);
    return Promise.resolve();
  }
}

// craftForAttachment returns the craft app a mail attachment belongs in,
// matching the extension table the Files page and the server use.
function craftForAttachment(filename: string): { app: string; label: string } | null {
  const name = filename.toLowerCase();
  const dot = name.lastIndexOf('.');
  const ext = dot >= 0 ? name.slice(dot + 1) : '';
  const table: Record<string, { app: string; label: string }> = {
    docx: { app: 'wordcraft', label: 'WordCraft' }, doc: { app: 'wordcraft', label: 'WordCraft' },
    odt: { app: 'wordcraft', label: 'WordCraft' }, rtf: { app: 'wordcraft', label: 'WordCraft' },
    md: { app: 'marktext', label: 'MarkText' }, markdown: { app: 'marktext', label: 'MarkText' },
    txt: { app: 'wordcraft', label: 'WordCraft' },
    xlsx: { app: 'gridcraft', label: 'GridCraft' }, xls: { app: 'gridcraft', label: 'GridCraft' },
    ods: { app: 'gridcraft', label: 'GridCraft' }, csv: { app: 'gridcraft', label: 'GridCraft' },
    tsv: { app: 'gridcraft', label: 'GridCraft' },
    dxf: { app: 'cadcraft', label: 'CADCraft' }, dwg: { app: 'cadcraft', label: 'CADCraft' }, dwt: { app: 'cadcraft', label: 'CADCraft' },
    vsdx: { app: 'layoutcraft', label: 'LayoutCraft' }, vstx: { app: 'layoutcraft', label: 'LayoutCraft' },
    vsdm: { app: 'layoutcraft', label: 'LayoutCraft' }, vssx: { app: 'layoutcraft', label: 'LayoutCraft' },
    vssm: { app: 'layoutcraft', label: 'LayoutCraft' }, vstm: { app: 'layoutcraft', label: 'LayoutCraft' },
    vsd: { app: 'layoutcraft', label: 'LayoutCraft' }, vdx: { app: 'layoutcraft', label: 'LayoutCraft' },
    vss: { app: 'layoutcraft', label: 'LayoutCraft' }, vst: { app: 'layoutcraft', label: 'LayoutCraft' },
    vsx: { app: 'layoutcraft', label: 'LayoutCraft' }, vtx: { app: 'layoutcraft', label: 'LayoutCraft' },
    openpcb: { app: 'openpcb', label: 'OpenPCB' },
    pptx: { app: 'deckcraft', label: 'DeckCraft' }, ppt: { app: 'deckcraft', label: 'DeckCraft' },
    potx: { app: 'deckcraft', label: 'DeckCraft' }, ppsx: { app: 'deckcraft', label: 'DeckCraft' },
    pot: { app: 'deckcraft', label: 'DeckCraft' }, pps: { app: 'deckcraft', label: 'DeckCraft' },
    deckcraft: { app: 'deckcraft', label: 'DeckCraft' },
    pdf: { app: 'pdfcraft', label: 'PdfCraft' },
    psd: { app: 'photocraft', label: 'PhotoCraft' }, psb: { app: 'photocraft', label: 'PhotoCraft' },
    png: { app: 'photocraft', label: 'PhotoCraft' }, jpg: { app: 'photocraft', label: 'PhotoCraft' },
    jpeg: { app: 'photocraft', label: 'PhotoCraft' }, webp: { app: 'photocraft', label: 'PhotoCraft' },
    bmp: { app: 'photocraft', label: 'PhotoCraft' }, gif: { app: 'photocraft', label: 'PhotoCraft' },
    tif: { app: 'photocraft', label: 'PhotoCraft' }, tiff: { app: 'photocraft', label: 'PhotoCraft' },
    vectorcraft: { app: 'vectorcraft', label: 'VectorCraft' }, svg: { app: 'vectorcraft', label: 'VectorCraft' },
    svgz: { app: 'vectorcraft', label: 'VectorCraft' }, ai: { app: 'vectorcraft', label: 'VectorCraft' },
    eps: { app: 'vectorcraft', label: 'VectorCraft' },
    fcproj: { app: 'filmcraft', label: 'FilmCraft' }, mp4: { app: 'filmcraft', label: 'FilmCraft' },
    mov: { app: 'filmcraft', label: 'FilmCraft' }, mkv: { app: 'filmcraft', label: 'FilmCraft' },
    avi: { app: 'filmcraft', label: 'FilmCraft' }, webm: { app: 'filmcraft', label: 'FilmCraft' },
    m4v: { app: 'filmcraft', label: 'FilmCraft' }, mts: { app: 'filmcraft', label: 'FilmCraft' },
    m2ts: { app: 'filmcraft', label: 'FilmCraft' },
    lightcraft: { app: 'lightcraft', label: 'LightCraft' }, cr2: { app: 'lightcraft', label: 'LightCraft' },
    cr3: { app: 'lightcraft', label: 'LightCraft' }, nef: { app: 'lightcraft', label: 'LightCraft' },
    arw: { app: 'lightcraft', label: 'LightCraft' }, dng: { app: 'lightcraft', label: 'LightCraft' },
    orf: { app: 'lightcraft', label: 'LightCraft' }, rw2: { app: 'lightcraft', label: 'LightCraft' },
    raf: { app: 'lightcraft', label: 'LightCraft' }, raw: { app: 'lightcraft', label: 'LightCraft' },
    ecproj: { app: 'effectcraft', label: 'EffectCraft' },
    designcraft: { app: 'designcraft', label: 'DesignCraft' }, idml: { app: 'designcraft', label: 'DesignCraft' },
    figcraft: { app: 'figcraft', label: 'FigCraft' }, fig: { app: 'figcraft', label: 'FigCraft' },
    texturecraft: { app: 'texturecraft', label: 'TextureCraft' }, obj: { app: 'texturecraft', label: 'TextureCraft' },
    fbx: { app: 'texturecraft', label: 'TextureCraft' }, glb: { app: 'texturecraft', label: 'TextureCraft' },
    gltf: { app: 'texturecraft', label: 'TextureCraft' },
    sbs: { app: 'materialcraft', label: 'MaterialCraft' }, mtl: { app: 'materialcraft', label: 'MaterialCraft' },
    soundcraft: { app: 'soundcraft', label: 'SoundCraft' }, wav: { app: 'soundcraft', label: 'SoundCraft' },
    mp3: { app: 'soundcraft', label: 'SoundCraft' }, flac: { app: 'soundcraft', label: 'SoundCraft' },
    ogg: { app: 'soundcraft', label: 'SoundCraft' }, m4a: { app: 'soundcraft', label: 'SoundCraft' },
    aiff: { app: 'soundcraft', label: 'SoundCraft' }, aif: { app: 'soundcraft', label: 'SoundCraft' },
    mid: { app: 'soundcraft', label: 'SoundCraft' }, midi: { app: 'soundcraft', label: 'SoundCraft' },
    craftanything: { app: 'craft-anything', label: 'Craft Anything' },
    sc: { app: 'solidcraft', label: 'SolidCraft' },
    stl: { app: 'solidcraft', label: 'SolidCraft' }, step: { app: 'solidcraft', label: 'SolidCraft' },
    solidcraft: { app: 'solidcraft', label: 'SolidCraft' },
    scad: { app: 'scadcraft', label: 'SCADCraft' },
    mthc: { app: 'mathcraft', label: 'MathCraft' },
    ecsch: { app: 'electcraft', label: 'ElectCraft' },
    lyx: { app: 'latexcraft', label: 'LaTeXCraft' },
    fc: { app: 'fieldcraft', label: 'FieldCraft' }, fieldcraft: { app: 'fieldcraft', label: 'FieldCraft' },
    camproj: { app: 'camcraft', label: 'CamCraft' },
    blend: { app: 'blender', label: 'Blender' },
  };
  return table[ext] ?? null;
}
