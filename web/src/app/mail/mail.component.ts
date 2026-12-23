import {
  ChangeDetectionStrategy,
  Component,
  HostListener,
  OnDestroy,
  OnInit,
  computed,
  inject,
  signal,
} from '@angular/core';
import { FormsModule } from '@angular/forms';
import { RouterLink } from '@angular/router';
import { MailApi } from '../core/mail/mail-api';
import { ComposePrefill, ComposeTarget } from '../core/mail/compose-target';
import { AuthService } from '../core/auth/auth.service';
import { AiApi } from '../core/ai/ai-api';
import { AiCoverage } from '../core/ai/ai.models';
import { Cursor, Folder, MessageSummary, SharedMailbox, Thread } from '../core/mail/mail.models';
import { errorMessage } from '../core/http-error';
import {
  FLAG_FLAGGED,
  FLAG_SEEN,
  MailIcon,
  formatDate,
  folderIcon,
  hasFlag,
} from '../core/mail/ui';
import { MailReaderComponent, MailSelection } from './mail.reader.component';
import { MailComposeComponent } from './mail.compose.component';

// The three-pane mail view: mailboxes on the left, a list (messages or
// conversations, with search and batch actions) in the middle and the reading
// pane on the right. It owns the current folder and selection; the reader loads
// what it is told to show and reports changes back so the panes keep up.
interface ListData {
  messages: MessageSummary[];
  total: number;
  hasMore: boolean;
  cursor?: Cursor;
}

// MailSortKey is the column the message list can be ordered by; the server
// refuses anything else.
type MailSortKey = 'date' | 'from' | 'subject';

// rankFolder orders a folder list for display: INBOX first, then the special
// folders in the order people look for them, then everything else by name. It
// is one function because a shared mailbox's folders are shown exactly like the
// user's own, and two copies of the order would drift apart.
function rankFolder(f: Folder): number {
  const specials: Record<string, number> = {
    '\\sent': 1,
    '\\drafts': 2,
    '\\junk': 3,
    '\\trash': 4,
    '\\archive': 5,
  };
  if (f.name.toUpperCase() === 'INBOX') return 0;
  const r = specials[f.special_use ?? ''];
  return r === undefined ? 100 : r;
}

// A folder's name is its full IMAP path ("INBOX/Eventi"). The tree shows the
// leaf; the path belongs to the protocol, not to the reader.
function folderLabel(f: Folder): string {
  const cut = f.name.lastIndexOf('/');
  return cut < 0 ? f.name : f.name.slice(cut + 1);
}

// flattenFolders walks the parent_id tree and orders siblings the way the flat
// list used to be ordered: INBOX first, then the special folders, then the
// rest by name. A child is always emitted directly after its parent, however
// its full path sorts.
function flattenFolders(folders: Folder[]): Folder[] {
  const byID = new Map(folders.map((f) => [f.id, f]));
  const children = new Map<number | null, Folder[]>();
  for (const f of folders) {
    // A parent outside this list (a shared mailbox the user can read but not
    // fully list, or a deleted parent) is treated as a root rather than
    // dropped.
    const parent =
      f.parent_id !== undefined && f.parent_id !== null && byID.has(f.parent_id)
        ? f.parent_id
        : null;
    const list = children.get(parent) ?? [];
    list.push(f);
    children.set(parent, list);
  }
  for (const list of children.values()) {
    list.sort(
      (a, b) => rankFolder(a) - rankFolder(b) || folderLabel(a).localeCompare(folderLabel(b)),
    );
  }

  const out: Folder[] = [];
  const walk = (parent: number | null): void => {
    for (const f of children.get(parent) ?? []) {
      out.push(f);
      walk(f.id);
    }
  };
  walk(null);
  return out;
}

@Component({
  selector: 'app-mail',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [FormsModule, RouterLink, MailIcon, MailReaderComponent, MailComposeComponent],
  template: `
    <div class="flex h-[calc(100vh-53px)] min-h-0 overflow-hidden bg-slate-50">
      <aside class="hidden w-56 shrink-0 flex-col border-r border-slate-200 bg-white md:flex lg:w-64">
        <div class="border-b border-slate-200 p-3">
          <button
            class="flex w-full items-center justify-center gap-2 rounded-lg bg-brand-600 px-3 py-2 text-sm font-medium text-white transition hover:bg-brand-700"
            (click)="compose()"
          >
            <app-mail-icon i18n="@@mail.new-message" name="send" /> New message
          </button>
        </div>
        <nav class="min-h-0 flex-1 overflow-y-auto p-2">
          <div i18n="@@mail.mailboxes" class="px-2 py-1.5 text-xs font-semibold uppercase tracking-wide text-slate-400">
            Mailboxes
          </div>
          @for (f of sortedFolders(); track f.id) {
            <div>
              <button
                class="flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left text-sm transition"
                [class.bg-brand-50]="selectedFolderId() === f.id"
                [class.font-semibold]="selectedFolderId() === f.id"
                [class.text-brand-800]="selectedFolderId() === f.id"
                [class.text-slate-700]="selectedFolderId() !== f.id"
                [style.padding-left.px]="folderPadding(f)"
                (click)="selectFolder(f)"
              >
                <app-mail-icon [name]="folderIcon(f.special_use)" class="text-slate-400" />
                <span class="min-w-0 flex-1 truncate">{{ folderLabel(f) }}</span>
                @if (f.unread > 0) {
                  <span
                    class="rounded-full bg-brand-600 px-1.5 py-0.5 text-[11px] font-semibold text-white"
                  >
                    {{ f.unread > 999 ? '999+' : f.unread }}
                  </span>
                }
              </button>
              @if (selectedFolderId() === f.id) {
                <div
                  class="mb-1 flex flex-wrap gap-x-2 pb-1 pt-0.5"
                  [style.padding-left.px]="folderPadding(f)"
                >
                  @if (f.deletable) {
                    <button i18n="@@mail.rename"
                      class="text-[11px] font-medium text-blue-600 hover:underline"
                      (click)="renameFolder(f)"
                    >
                      Rename
                    </button>
                  }
                  @if (f.total > 0) {
                    <button i18n="@@mail.empty"
                      class="text-[11px] font-medium text-blue-600 hover:underline"
                      (click)="emptyFolder(f)"
                    >
                      Empty
                    </button>
                  }
                  @if (f.deletable) {
                    <button i18n="@@mail.delete"
                      class="text-[11px] font-medium text-rose-600 hover:underline"
                      (click)="deleteFolder(f)"
                    >
                      Delete
                    </button>
                  }
                </div>
              }
            </div>
          }
          <button
            class="mt-1 flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left text-sm text-slate-600 transition hover:bg-slate-100"
            (click)="newFolder()"
          >
            <app-mail-icon i18n="@@mail.new-folder" name="plus" /> New folder
          </button>
          @if (readableShared().length > 0) {
            <div i18n="@@mail.shared-with-you"
              class="px-2 pb-1.5 pt-4 text-xs font-semibold uppercase tracking-wide text-slate-400"
            >
              Shared with you
            </div>
            @for (s of readableShared(); track s.address) {
              <div
                class="flex w-full cursor-pointer items-center gap-2 rounded-lg px-2 py-1.5 text-left text-sm transition"
                [class.bg-brand-50]="selectedShared() === s.address"
                [class.font-semibold]="selectedShared() === s.address"
                [class.text-brand-800]="selectedShared() === s.address"
                [class.text-slate-600]="selectedShared() !== s.address"
                [title]="s.address"
                (click)="selectShared(s)"
              >
                <app-mail-icon name="users" class="text-slate-400" />
                <span class="min-w-0 flex-1 truncate">{{ s.display_name || s.address }}</span>
                <span class="text-[11px] uppercase text-slate-400">{{ s.level }}</span>
                <app-mail-icon
                  [name]="selectedShared() === s.address ? 'chevron_down' : 'chevron_right'"
                  class="text-slate-400"
                />
              </div>
              <!-- The shared mailbox is a mailbox, so it shows the same tree the
                   user's own does: every folder, subfolders indented, the unread
                   count and the folder's own actions. The grant decides which of
                   those actions exist rather than whether the folders are shown. -->
              @if (selectedShared() === s.address) {
                @for (f of sharedSortedFolders(s.address); track f.id) {
                  <div>
                    <button
                      class="flex w-full items-center gap-2 rounded-lg py-1.5 pr-2 text-left text-sm transition"
                      [style.padding-left.px]="folderPadding(f, s.address)"
                      [class.bg-brand-50]="selectedFolderId() === f.id"
                      [class.font-semibold]="selectedFolderId() === f.id"
                      [class.text-brand-800]="selectedFolderId() === f.id"
                      [class.text-slate-700]="selectedFolderId() !== f.id"
                      (click)="selectFolder(f, s.address)"
                    >
                      <app-mail-icon [name]="folderIcon(f.special_use)" class="text-slate-400" />
                      <span class="min-w-0 flex-1 truncate">{{ folderLabel(f) }}</span>
                      @if (f.unread > 0) {
                        <span
                          class="rounded-full bg-brand-600 px-1.5 py-0.5 text-[11px] font-semibold text-white"
                        >
                          {{ f.unread > 999 ? '999+' : f.unread }}
                        </span>
                      } @else if (f.total > 0) {
                        <span class="text-xs text-slate-400">{{ f.total }}</span>
                      }
                    </button>
                    @if (selectedFolderId() === f.id && s.can_manage_folders === true) {
                      <div
                        class="mb-1 flex flex-wrap gap-x-2 pb-1 pt-0.5"
                        [style.padding-left.px]="folderPadding(f, s.address)"
                      >
                        @if (f.deletable) {
                          <button i18n="@@mail.rename-2"
                            class="text-[11px] font-medium text-blue-600 hover:underline"
                            (click)="renameFolder(f)"
                          >
                            Rename
                          </button>
                        }
                        @if (f.total > 0) {
                          <button i18n="@@mail.empty-2"
                            class="text-[11px] font-medium text-blue-600 hover:underline"
                            (click)="emptyFolder(f)"
                          >
                            Empty
                          </button>
                        }
                        @if (f.deletable) {
                          <button i18n="@@mail.delete-2"
                            class="text-[11px] font-medium text-rose-600 hover:underline"
                            (click)="deleteFolder(f)"
                          >
                            Delete
                          </button>
                        }
                      </div>
                    }
                  </div>
                }
                @if (s.can_manage_folders === true) {
                  <button
                    class="ml-6 flex w-[calc(100%-1.5rem)] items-center gap-2 rounded-lg px-2 py-1 text-[13px] text-slate-500 transition hover:bg-slate-100"
                    (click)="newFolder()"
                  >
                    <app-mail-icon i18n="@@mail.new-folder-2" name="plus" /> New folder
                  </button>
                }
              }
            }
          }
        </nav>
        <div class="border-t border-slate-200 p-2">
          <a
            routerLink="/mail/rules"
            class="flex items-center gap-2 rounded-lg px-2 py-1.5 text-sm text-slate-600 transition hover:bg-slate-100"
          >
            <app-mail-icon i18n="@@mail.rules" name="sliders" /> Rules
          </a>
          <a
            routerLink="/mail/import"
            class="flex items-center gap-2 rounded-lg px-2 py-1.5 text-sm text-slate-600 transition hover:bg-slate-100"
          >
            <app-mail-icon i18n="@@mail.import-mail" name="download" /> Import mail
          </a>
        </div>
      </aside>

      <section class="flex w-full min-w-0 shrink-0 flex-col border-r border-slate-200 bg-white md:w-72 lg:w-96" [class.mail-mobile-hide]="selection().kind !== 'none' || composeOpen()">
        <div class="flex items-center gap-2 border-b border-slate-200 px-3 py-2 md:hidden">
          <select
            class="mail-select min-w-0 flex-1"
            [value]="selectedFolderId() ?? ''"
            (change)="onMobileFolderChange($event)"
            aria-label="Mailbox"
            i18n-aria-label="@@mail.mailbox"
          >
            @for (f of sortedFolders(); track f.id) {
              <option [value]="f.id">{{ folderLabel(f) }}</option>
            }
          </select>
          <button type="button" class="mail-btn shrink-0" (click)="compose()">
            <app-mail-icon name="send" /> <span i18n="@@mail.newMessage">New message</span>
          </button>
        </div>
        <div class="flex items-center gap-2 border-b border-slate-200 px-3 py-2">
          <h2 class="min-w-0 flex-1 truncate text-sm font-semibold text-slate-900">
            {{ listTitle() }}
          </h2>
          @if (selectedFolderId() && !searchQuery() && viewMode() === 'messages') {
            <!-- The sort is the folder's, not the browser's: changing it is
                 remembered and the list is re-fetched in the new order. Search
                 answers in one page and conversations have their own order, so
                 the control stays out of their way. -->
            <select
              class="mail-select max-w-36"
              [value]="sortKey() + ':' + sortDir()"
              aria-label="Sort messages"
              i18n-aria-label="@@mail.sortAria"
              data-testid="mail-sort"
              (change)="onSortChange($event)"
            >
              <option value="date:desc" i18n="@@mail.sortNewest">Newest first</option>
              <option value="date:asc" i18n="@@mail.sortOldest">Oldest first</option>
              <option value="from:asc" i18n="@@mail.sortSenderAsc">Sender A-Z</option>
              <option value="from:desc" i18n="@@mail.sortSenderDesc">Sender Z-A</option>
              <option value="subject:asc" i18n="@@mail.sortSubjectAsc">Subject A-Z</option>
              <option value="subject:desc" i18n="@@mail.sortSubjectDesc">Subject Z-A</option>
            </select>
          }
          <button class="mail-btn" title="Refresh" (click)="refreshAll()">
            <app-mail-icon name="refresh" />
          </button>
          <button
            class="mail-btn"
            [class.border-brand-600]="viewMode() === 'threads'"
            [class.bg-brand-50]="viewMode() === 'threads'"
            [class.text-brand-700]="viewMode() === 'threads'"
            title="Toggle conversation view"
            (click)="switchView(viewMode() === 'threads' ? 'messages' : 'threads')"
          >
            <app-mail-icon name="conversation" />
          </button>
        </div>

        <form class="border-b border-slate-200 p-2" (ngSubmit)="doSearch()">
          <div class="relative">
            <input
              class="w-full rounded-lg border border-slate-300 py-1.5 pl-3 pr-8 text-sm focus:border-brand-500 focus:outline-none"
              i18n-placeholder="@@mail.search-mail" placeholder="Search mail"
              name="search"
              [ngModel]="searchInput"
              (ngModelChange)="searchInput = $event"
            />
            <button
              type="submit"
              class="absolute right-2 top-1/2 -translate-y-1/2 text-slate-400"
              title="Search"
            >
              <app-mail-icon name="search" />
            </button>
          </div>
          <div class="mt-2 flex flex-wrap items-center gap-2">
            <button
              type="button"
              class="rounded-full border px-2.5 py-0.5 text-[11px] font-medium transition disabled:opacity-40"
              [class.border-brand-600]="aiSearch()"
              [class.bg-brand-600]="aiSearch()"
              [class.text-white]="aiSearch()"
              [class.border-slate-300]="!aiSearch()"
              [class.bg-white]="!aiSearch()"
              [class.text-slate-600]="!aiSearch()"
              [class.hover:bg-slate-100]="!aiSearch()"
              i18n-title="@@mail.aiSearchTitle"
              title="Search by meaning, not just by words"
              data-testid="mail-ai-toggle"
              [disabled]="!aiAvailable"
              (click)="toggleAiSearch()"
            >
              AI
            </button>
            @if (aiSearch() && aiCoverage(); as cov) {
              @if (!cov.complete) {
                <span
                  class="text-[11px] text-amber-700"
                  data-testid="mail-ai-coverage"
                >
                  {{ coverageNote(cov) }}
                </span>
              }
            }
            @if (aiFallback()) {
              <span
                class="text-[11px] text-slate-500"
                data-testid="mail-ai-fallback"
                i18n="@@mail.aiFallback"
              >
                AI search is unavailable; word search answered.
              </span>
            }
          </div>
          @if (!searchQuery()) {
            <div class="mt-2 flex flex-wrap gap-1.5">
              <button i18n="@@mail.unread"
                type="button"
                class="rounded-full border px-2.5 py-0.5 text-[11px] font-medium transition"
                [class.border-brand-600]="unreadOnly()"
                [class.bg-brand-600]="unreadOnly()"
                [class.text-white]="unreadOnly()"
                [class.border-slate-300]="!unreadOnly()"
                [class.bg-white]="!unreadOnly()"
                [class.text-slate-600]="!unreadOnly()"
                [class.hover:bg-slate-100]="!unreadOnly()"
                (click)="toggleFilter('unread')"
              >
                Unread
              </button>
              <button i18n="@@mail.flagged"
                type="button"
                class="rounded-full border px-2.5 py-0.5 text-[11px] font-medium transition"
                [class.border-brand-600]="flaggedOnly()"
                [class.bg-brand-600]="flaggedOnly()"
                [class.text-white]="flaggedOnly()"
                [class.border-slate-300]="!flaggedOnly()"
                [class.bg-white]="!flaggedOnly()"
                [class.text-slate-600]="!flaggedOnly()"
                [class.hover:bg-slate-100]="!flaggedOnly()"
                (click)="toggleFilter('flagged')"
              >
                Flagged
              </button>
            </div>
          } @else {
            <div class="mt-2 flex items-center gap-2 text-xs text-slate-500">
              <span>Results for “{{ searchQuery() }}”</span>
              <button i18n="@@mail.clear"
                type="button"
                class="ml-auto font-medium text-blue-600 hover:underline"
                (click)="clearSearch()"
              >
                Clear
              </button>
            </div>
          }
        </form>

        <div
          class="min-h-0 flex-1 select-none overflow-y-auto"
          (scroll)="onListScroll($event)"
          (mousedown)="onListMouseDown($event)"
        >
          @if (error()) {
            <p class="border-b border-rose-200 bg-rose-50 px-3 py-2 text-sm text-rose-800">
              {{ error() }}
            </p>
          }
          @if (listLoading()) {
            <p i18n="@@mail.loading" class="p-4 text-sm text-slate-400">Loading…</p>
          } @else if (viewMode() === 'threads' && !searchQuery()) {
            @if (threads().length === 0) {
              <p i18n="@@mail.no-conversations-in-this-folder" class="p-4 text-sm text-slate-400">No conversations in this folder.</p>
            } @else {
              @for (t of threads(); track t.thread_key) {
                <div
                  class="flex cursor-pointer items-center gap-2 border-b border-slate-100 px-3 py-2 transition hover:bg-slate-50"
                  [class.bg-slate-100]="isThreadOpen(t.thread_key)"
                  (click)="openThread(t)"
                >
                  <span class="min-w-0 flex-1">
                    <span
                      class="block truncate text-sm"
                      [class.font-semibold]="t.unread_count > 0"
                      [class.text-slate-900]="t.unread_count > 0"
                      [class.text-slate-600]="t.unread_count === 0"
                      >{{ t.subject }}</span
                    >
                    <span class="block text-xs text-slate-400">
                      {{ t.message_count }} message(s) · {{ formatDate(t.latest.date) }}
                    </span>
                  </span>
                  @if (t.unread_count > 0) {
                    <span
                      class="rounded-full bg-brand-600 px-1.5 py-0.5 text-[11px] font-semibold text-white"
                    >
                      {{ t.unread_count }}
                    </span>
                  }
                </div>
              }
            }
          } @else {
            @if (listData().messages.length === 0) {
              <p class="p-4 text-sm text-slate-400">
                @if (searchQuery()) { <span i18n="@@mail.no-messages-match">No messages match.</span> } @else { <span i18n="@@mail.no-messages-here">No messages here.</span> }
              </p>
            } @else {
              @for (m of listData().messages; track m.id) {
                <div
                  data-msg-row
                  [attr.data-msg-id]="m.id"
                  class="flex cursor-pointer items-start gap-2 border-b border-slate-100 px-3 py-2 transition hover:bg-slate-50"
                  [class.bg-slate-100]="isOpen(m.id)"
                  [class.bg-brand-50]="isSelected(m.id)"
                  (click)="onRowClick(m, $event)"
                  (contextmenu)="onRowContext($event, m)"
                >
                  <div class="min-w-0 flex-1">
                    <div class="flex items-baseline justify-between gap-2">
                      <span
                        class="truncate text-sm"
                        [class.font-semibold]="!hasSeen(m)"
                        [class.text-slate-900]="!hasSeen(m)"
                        [class.font-normal]="hasSeen(m)"
                        [class.text-slate-500]="hasSeen(m)"
                        >{{ m.from_name || m.from }}</span
                      >
                      <span class="shrink-0 text-xs text-slate-400">{{ formatDate(m.date) }}</span>
                    </div>
                    <div class="flex items-baseline gap-2">
                      <span
                        class="truncate text-sm"
                        [class.font-medium]="!hasSeen(m)"
                        [class.text-slate-800]="!hasSeen(m)"
                        [class.text-slate-500]="hasSeen(m)"
                        >{{ m.subject }}</span
                      >
                      <span class="min-w-0 truncate text-xs text-slate-400">{{ m.snippet }}</span>
                      @if (m.has_attachments) {
                        <app-mail-icon name="clip" class="shrink-0 text-slate-400" />
                      }
                      @if (hasFlagged(m)) {
                        <app-mail-icon name="flag" class="shrink-0 text-amber-500" />
                      }
                    </div>
                  </div>
                  <button
                    class="mt-0.5 shrink-0 text-slate-300 transition hover:text-amber-500"
                    [class.text-amber-500]="hasFlagged(m)"
                    title="Flag"
                    (click)="quickFlag(m, $event)"
                  >
                    <app-mail-icon name="flag" />
                  </button>
                </div>
              }
              @if (listData().hasMore) {
                <button
                  class="w-full py-2 text-center text-xs font-medium text-brand-600 transition hover:bg-slate-50"
                  [disabled]="moreLoading()"
                  (click)="loadOlder()"
                >
                  @if (moreLoading()) { <span i18n="@@mail.loading">Loading…</span> } @else { <span i18n="@@mail.load-older">Load older</span> }
                </button>
              }
            }
          }
        </div>
      </section>

      @if (marquee(); as mq) {
        <div
          class="pointer-events-none fixed z-30 rounded border border-brand-500 bg-brand-500/10"
          [style.left.px]="mq.x"
          [style.top.px]="mq.y"
          [style.width.px]="mq.w"
          [style.height.px]="mq.h"
        ></div>
      }

      @if (contextMenu(); as menu) {
        <div class="fixed inset-0 z-40" (click)="closeContextMenu()" (contextmenu)="closeContextMenu()">
          <div
            class="absolute w-56 overflow-hidden rounded-xl border border-slate-200 bg-white py-1 shadow-xl"
            [style.left.px]="menu.x"
            [style.top.px]="menu.y"
            role="menu"
          >
            @if (menu.message) {
              <button type="button" role="menuitem" (click)="openMessage(menu.message); closeContextMenu()" class="block w-full px-3 py-1.5 text-left text-sm hover:bg-slate-50" i18n="@@mail.open">Open</button>
              <button type="button" role="menuitem" (click)="editAsNewFromMenu()" class="block w-full px-3 py-1.5 text-left text-sm hover:bg-slate-50" i18n="@@mail.edit-as-new">Edit as new message</button>
            }
            @if (selectedIds().length > 1) {
              <button type="button" role="menuitem" (click)="exportSelected()" class="block w-full px-3 py-1.5 text-left text-sm hover:bg-slate-50" i18n="@@mail.save-selected-zip">Save selected as .zip</button>
            } @else if (selectedIds().length === 1) {
              <button type="button" role="menuitem" (click)="exportSelected()" class="block w-full px-3 py-1.5 text-left text-sm hover:bg-slate-50" i18n="@@mail.save-selected-eml">Save as .eml</button>
            }
            @if (selectedIds().length > 0) {
              <div class="my-1 border-t border-slate-100"></div>
              <p class="px-3 py-1 text-xs font-medium text-slate-400" i18n="@@mail.move-selected-to">Move selected to</p>
              @for (f of moveTargets(); track f.id) {
                <button type="button" role="menuitem" (click)="moveSelectedFromMenu(f.id)" class="block w-full truncate px-3 py-1.5 text-left text-sm hover:bg-slate-50">{{ f.name }}</button>
              }
              <div class="my-1 border-t border-slate-100"></div>
              <button type="button" role="menuitem" (click)="batch('archive'); closeContextMenu()" class="block w-full px-3 py-1.5 text-left text-sm hover:bg-slate-50" i18n="@@mail.archive-selected">Archive</button>
              <button type="button" role="menuitem" (click)="batchRead(true); closeContextMenu()" class="block w-full px-3 py-1.5 text-left text-sm hover:bg-slate-50" i18n="@@mail.mark-read">Mark read</button>
              <button type="button" role="menuitem" (click)="batchRead(false); closeContextMenu()" class="block w-full px-3 py-1.5 text-left text-sm hover:bg-slate-50" i18n="@@mail.mark-unread">Mark unread</button>
              <button type="button" role="menuitem" (click)="batchFlag(true); closeContextMenu()" class="block w-full px-3 py-1.5 text-left text-sm hover:bg-slate-50" i18n="@@mail.flag-selected">Flag</button>
              <div class="my-1 border-t border-slate-100"></div>
              <button type="button" role="menuitem" (click)="batch('trash'); closeContextMenu()" class="block w-full px-3 py-1.5 text-left text-sm hover:bg-slate-50" i18n="@@mail.move-selected-trash">Move selected to trash</button>
              <button type="button" role="menuitem" (click)="batch('delete'); closeContextMenu()" class="block w-full px-3 py-1.5 text-left text-sm text-rose-700 hover:bg-rose-50" i18n="@@mail.delete-selected">Delete selected</button>
            }
          </div>
        </div>
      }

      <div class="flex min-h-0 min-w-0 flex-1" [class.mail-mobile-hide]="selection().kind === 'none' && !composeOpen()">
        @if (composeOpen()) {
          <!-- The composer takes the right pane; the folders and the list stay.
               @defer keeps the composer's rich-text engine and its dependencies
               out of the mail view's bundle until the user actually composes, and
               the @for key recreates a clean composer when one is already open. -->
          @defer (on immediate) {
            @for (c of [composeNonce()]; track c) {
              <app-mail-compose [paneMode]="true" (closed)="composeOpen.set(false)" />
            }
          } @placeholder {
            <div class="flex min-h-0 min-w-0 flex-1 items-center justify-center text-sm text-slate-400">
              <span i18n="@@mail.compose-loading">Loading composer…</span>
            </div>
          } @error {
            <div class="flex min-h-0 min-w-0 flex-1 items-center justify-center text-sm text-rose-500">
              <span i18n="@@mail.compose-load-error">The composer could not be loaded.</span>
            </div>
          }
        } @else {
          <app-mail-reader
            [selection]="selection()"
            [folders]="moveTargets()"
            [mailboxOwner]="owner()"
            (changed)="refreshAll()"
            (closed)="onReaderClosed()"
            (compose)="openComposer($event)"
          />
        }
      </div>

      @if (folderFormOpen()) {
        <div
          class="fixed inset-0 z-50 flex items-center justify-center bg-slate-950/40 p-4"
          (click)="folderFormOpen.set(false)"
        >
          <form
            role="dialog"
            aria-label="New folder"
            class="w-full max-w-sm rounded-2xl bg-white p-5 shadow-xl ring-1 ring-slate-200"
            (click)="$event.stopPropagation()"
            (ngSubmit)="createFolder()"
          >
            <h2 i18n="@@mail.new-folder-3" class="text-lg font-semibold text-slate-900">New folder</h2>
            <label class="mt-4 block">
              <span i18n="@@mail.name" class="text-sm font-medium text-slate-700">Name</span>
              <input
                class="mt-1 w-full rounded-lg border border-slate-300 px-3 py-2 text-sm"
                name="folderName"
                [(ngModel)]="folderName"
                autofocus
                required
              />
            </label>
            <label class="mt-3 block">
              <span i18n="@@mail.inside" class="text-sm font-medium text-slate-700">Inside</span>
              <select
                class="mt-1 w-full rounded-lg border border-slate-300 px-3 py-2 text-sm"
                name="folderParent"
                [(ngModel)]="folderParent"
              >
                <option i18n="@@mail.top-level" [ngValue]="0">Top level</option>
                @for (f of currentFolders(); track f.id) {
                  <option [ngValue]="f.id">{{ f.name }}</option>
                }
              </select>
            </label>
            @if (error()) {
              <p class="mt-3 text-sm text-rose-600">{{ error() }}</p>
            }
            <div class="mt-5 flex justify-end gap-2">
              <button i18n="@@mail.cancel"
                type="button"
                class="rounded-lg border border-slate-300 px-3 py-1.5 text-sm"
                (click)="folderFormOpen.set(false)"
              >
                Cancel
              </button>
              <button i18n="@@mail.create"
                type="submit"
                [disabled]="!folderName.trim()"
                class="rounded-lg bg-brand-600 px-3 py-1.5 text-sm font-medium text-white disabled:opacity-50"
              >
                Create
              </button>
            </div>
          </form>
        </div>
      }
    </div>
  `,
  styles: [
    `
      .mail-btn {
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
      .mail-btn:hover {
        background: #f1f5f9;
      }
      .mail-btn:disabled {
        cursor: not-allowed;
        opacity: 0.5;
      }
      .mail-btn:disabled:hover {
        background: transparent;
      }
      .mail-btn-danger {
        border-color: #fda4af;
        color: #e11d48;
      }
      .mail-btn-danger:hover {
        background: #fff1f2;
      }
      .mail-select {
        border-radius: 0.5rem;
        border: 1px solid #cbd5e1;
        background: #fff;
        padding: 6px 8px;
        font-size: 12px;
        font-weight: 500;
        color: #334155;
      }
      :host-context([data-theme='dark']) .mail-btn {
        border-color: #334155;
        color: #cbd5e1;
      }
      :host-context([data-theme='dark']) .mail-btn:hover {
        background: #334155;
      }
      :host-context([data-theme='dark']) .mail-btn-danger {
        border-color: #9f1239;
        color: #fb7185;
      }
      :host-context([data-theme='dark']) .mail-btn-danger:hover {
        background: #4c0519;
      }
      :host-context([data-theme='dark']) .mail-select {
        border-color: #334155;
        background: #1e293b;
        color: #cbd5e1;
      }
      @media (max-width: 767px) {
        .mail-mobile-hide {
          display: none !important;
        }
      }
    `,
  ],
})
export class MailComponent implements OnInit, OnDestroy {
  private readonly api = inject(MailApi);
  private readonly aiApi = inject(AiApi);
  private readonly composeTarget = inject(ComposeTarget);
  private readonly auth = inject(AuthService);

  readonly folders = signal<Folder[]>([]);
  readonly shared = signal<SharedMailbox[]>([]);
  readonly sharedFolders = signal<Map<string, Folder[]>>(new Map());
  readonly selectedShared = signal<string | null>(null);
  readonly selectedFolderId = signal<number | null>(null);
  readonly folderFormOpen = signal(false);
  readonly folderParent = signal(0);
  folderName = '';
  readonly selection = signal<MailSelection>({ kind: 'none' });
  // composeOpen shows the composer in the right pane (instead of the reader);
  // composeNonce is a monotonically rising key so composing again recreates a
  // fresh composer rather than reusing the open one.
  readonly composeOpen = signal(false);
  readonly composeNonce = signal(0);
  readonly searchQuery = signal<string | null>(null);
  readonly unreadOnly = signal(false);
  readonly flaggedOnly = signal(false);
  readonly viewMode = signal<'messages' | 'threads'>('messages');
  // The column the message list is ordered by and its direction. The server
  // does the ordering — the list is paged, so a client-side sort would only
  // ever reorder the page that happens to be loaded — and the choice is
  // remembered per folder so reopening it restores the view.
  readonly sortKey = signal<MailSortKey>('date');
  readonly sortDir = signal<'asc' | 'desc'>('desc');
  readonly listData = signal<ListData>({ messages: [], total: 0, hasMore: false });
  readonly threads = signal<Thread[]>([]);
  readonly listLoading = signal(false);
  readonly moreLoading = signal(false);
  readonly batchBusy = signal(false);
  readonly selectedIds = signal<number[]>([]);
  // The right-click menu on a message row, and the drag-selection rectangle.
  // Both are viewport-positioned overlays drawn above the list.
  readonly contextMenu = signal<{ x: number; y: number; message: MessageSummary | null } | null>(null);
  readonly marquee = signal<{ x: number; y: number; w: number; h: number } | null>(null);
  readonly error = signal('');
  searchInput = '';
  // The AI search toggle: by meaning instead of by words, when the server's
  // index is there. The coverage says how much of the mail is indexed, and
  // the fallback flag says the semantic search could not run and the word
  // search answered instead.
  readonly aiSearch = signal(false);
  readonly aiCoverage = signal<AiCoverage | null>(null);
  readonly aiFallback = signal(false);
  private aiAvailable = false;

  protected readonly formatDate = formatDate;
  protected readonly folderIcon = folderIcon;
  protected readonly folderLabel = folderLabel;

  protected readonly sortedFolders = computed(() => flattenFolders(this.folders()));

  // readableShared is the shared mailboxes the caller may read: the sidebar
  // offers exactly those. An absent capability is unavailable, so a mailbox the
  // server does not list with can_read is not offered — the server's decision
  // is the one rendered, not a guess from the level label.
  protected readonly readableShared = computed(() =>
    this.shared().filter((s) => s.can_read === true),
  );

  // sharedSortedFolders is one shared mailbox's tree, ordered the way the
  // user's own is: INBOX first, then the special folders, then the rest.
  protected sharedSortedFolders(address: string): Folder[] {
    return flattenFolders(this.sharedFolders().get(address) ?? []);
  }

  // folderPadding indents a folder by its real depth, not by whether it has a
  // parent: INBOX/Eventi/2026 is two steps in, not one. The optional address
  // chooses the shared mailbox's tree; without it the indentation follows the
  // signed-in user's own folders even while a shared mailbox is selected.
  protected folderPadding(f: Folder, address?: string): number {
    const folders = address ? (this.sharedFolders().get(address) ?? []) : this.folders();
    const byID = new Map(folders.map((folder) => [folder.id, folder]));
    let depth = 0;
    let current = f;
    while (current.parent_id !== undefined && current.parent_id !== null && depth < 32) {
      const parent = byID.get(current.parent_id);
      if (!parent) break;
      depth += 1;
      current = parent;
    }
    return 8 + depth * 16;
  }

  protected readonly moveTargets = computed(() =>
    this.currentFolders().filter((f) => f.id !== this.selectedFolderId()),
  );

  // currentFolders is the set of folders the pane is looking at: the user's own
  // mailbox, or the shared mailbox that was opened from the sidebar.
  private currentFolders(): Folder[] {
    const shared = this.selectedShared();
    return shared ? (this.sharedFolders().get(shared) ?? []) : this.folders();
  }

  private listSeq = 0;
  private refreshTimer?: ReturnType<typeof setInterval>;
  private refreshing = false;
  // identityKey is the signed-in address the caches, the selection and the list
  // belong to, and identityEpoch counts the sessions this component has seen.
  // The cached folders are keyed by that identity as much as by the mailbox: a
  // response started under an earlier identity is dropped when it lands, so the
  // selected mailbox, the cached folders and the visible messages always refer
  // to the current session and its remaining permissions.
  private identityKey = '';
  private identityEpoch = 0;

  ngOnInit(): void {
    this.syncIdentity();
    void this.bootstrap();
    // The AI search toggle offers itself only when the server can answer it;
    // the status is asked once, and the toggle is disabled until then.
    void this.aiApi
      .status()
      .then((s) => {
        this.aiAvailable = s.search?.available === true;
      })
      .catch(() => {
        this.aiAvailable = false;
      });
    // Mail arrives on the server, not in this tab. Look again now and then,
    // quietly, so an Inbox left open keeps up without a manual refresh.
    this.refreshTimer = setInterval(() => void this.periodicRefresh(), 30_000);
  }

  ngOnDestroy(): void {
    if (this.refreshTimer !== undefined) clearInterval(this.refreshTimer);
  }

  @HostListener('window:focus')
  protected onWindowFocus(): void {
    void this.periodicRefresh();
  }

  @HostListener('document:visibilitychange')
  protected onVisibilityChange(): void {
    if (!document.hidden) void this.periodicRefresh();
  }

  private async periodicRefresh(): Promise<void> {
    if (this.refreshing || document.hidden) return;
    this.refreshing = true;
    try {
      if (this.syncIdentity()) {
        // The session changed under this view: rebuild it from scratch rather
        // than refresh the previous identity's caches.
        await this.bootstrap();
        return;
      }
      await Promise.all([this.refreshFolders(true), this.refreshSharedFolders(true)]);
      await this.loadList(true, true);
    } finally {
      this.refreshing = false;
    }
  }

  // syncIdentity moves the component onto the signed-in identity. It returns
  // true when the identity changed, which means every cache and the selection
  // belonged to somebody else: they are cleared here, and the caller rebuilds
  // the view. The first call always "changes" identity, from nobody to somebody.
  private syncIdentity(): boolean {
    const user = (this.auth.user() ?? '').toLowerCase();
    if (user === this.identityKey) return false;
    this.identityKey = user;
    this.identityEpoch++;
    this.folders.set([]);
    this.sharedFolders.set(new Map());
    this.shared.set([]);
    this.clearView();
    return true;
  }

  // clearView drops the selection, the list and the preview. It is what a
  // withdrawn read permission leaves behind: the affected selection, list and
  // preview are cleared rather than left showing a mailbox that is no longer
  // readable.
  private clearView(): void {
    this.selectedShared.set(null);
    this.selectedFolderId.set(null);
    this.selection.set({ kind: 'none' });
    this.listData.set({ messages: [], total: 0, hasMore: false });
    this.threads.set([]);
    this.selectedIds.set([]);
    this.searchQuery.set(null);
    this.searchInput = '';
    this.unreadOnly.set(false);
    this.flaggedOnly.set(false);
  }

  private async bootstrap(): Promise<void> {
    const epoch = this.identityEpoch;
    await this.refreshFolders();
    // The shared list is a convenience here: a failure is surfaced by the
    // periodic refresh, not by the first paint of the view.
    await this.refreshSharedFolders(true);
    if (epoch !== this.identityEpoch) return;
    const inbox = this.folders().find((f) => f.name.toUpperCase() === 'INBOX') ?? this.folders()[0];
    if (inbox) this.selectFolder(inbox);
  }

  // --- folders ---------------------------------------------------------------

  protected listTitle(): string {
    const q = this.searchQuery();
    if (q) return `Search: “${q}”`;
    const f = this.currentFolders().find((x) => x.id === this.selectedFolderId());
    const shared = this.selectedShared();
    if (shared) {
      const box = this.shared().find((s) => s.address === shared);
      const name = box?.display_name || shared;
      return `${f ? f.name : 'Mail'} — ${name}`;
    }
    return f ? f.name : 'Mail';
  }

  protected async refreshFolders(quiet = false): Promise<void> {
    const epoch = this.identityEpoch;
    try {
      const res = await this.api.listFolders();
      if (epoch !== this.identityEpoch) return;
      this.folders.set(res.folders ?? []);
    } catch (err) {
      if (!quiet && epoch === this.identityEpoch) this.error.set(errorMessage(err));
    }
  }

  // refreshSharedFolders reloads the shared mailbox list and the folders of the
  // mailbox that is open, and reconciles both with the access the server reports
  // now: a grant withdrawn under an open mailbox clears the selection, the list
  // and the preview, and the cached folders of a mailbox that is no longer
  // readable are forgotten with it. Only the mailbox in view is re-read: the
  // others stay cached until the user clicks them, and a folder count for a
  // mailbox nobody is looking at is not worth a request.
  private async refreshSharedFolders(quiet = false): Promise<void> {
    const epoch = this.identityEpoch;
    let list: SharedMailbox[];
    try {
      const res = await this.api.shared();
      if (epoch !== this.identityEpoch) return;
      list = res.shared ?? [];
    } catch (err) {
      if (!quiet && epoch === this.identityEpoch) this.error.set(errorMessage(err));
      return;
    }
    this.shared.set(list);

    // A mailbox the server no longer lists as readable — or lists without the
    // capability, which an older server does not send — is not readable here.
    const selected = this.selectedShared();
    if (
      selected &&
      !list.some((s) => s.address.toLowerCase() === selected.toLowerCase() && s.can_read === true)
    ) {
      this.forgetShared(selected);
      return;
    }

    const address = this.selectedShared();
    if (!address || !this.sharedFolders().has(address)) return;
    try {
      const res = await this.api.listFolders(address);
      if (epoch !== this.identityEpoch) return;
      this.sharedFolders.update((m) => new Map(m).set(address, res.folders ?? []));
    } catch (err) {
      if (!quiet && epoch === this.identityEpoch) this.error.set(errorMessage(err));
    }
  }

  // forgetShared drops a shared mailbox from the caches and clears the
  // selection, the list and the preview that belong to it.
  private forgetShared(address: string): void {
    this.sharedFolders.update((m) => {
      const next = new Map(m);
      next.delete(address);
      return next;
    });
    this.clearView();
  }

  protected selectFolder(f: Folder, owner?: string): void {
    this.selectedFolderId.set(f.id);
    this.selectedShared.set(owner ?? null);
    this.searchQuery.set(null);
    this.searchInput = '';
    this.unreadOnly.set(false);
    this.flaggedOnly.set(false);
    this.viewMode.set('messages');
    this.selectedIds.set([]);
    this.selection.set({ kind: 'none' });
    void this.loadSortAndList(f.id);
  }

  // loadSortAndList restores the folder's remembered sort before listing it,
  // so the first page arrives already ordered the way the user left the
  // folder. A folder switched away from while the preference is in flight is
  // not listed at all: the switch that followed owns the pane now.
  private async loadSortAndList(folderID: number): Promise<void> {
    await this.loadSortPref(folderID);
    if (this.selectedFolderId() !== folderID) return;
    await this.loadList(true);
  }

  // loadSortPref reads the sort the folder was last viewed in. A folder that
  // was never sorted — or one whose preference cannot be read — is listed
  // newest first; the preference is a convenience, never a requirement.
  private async loadSortPref(folderID: number): Promise<void> {
    this.sortKey.set('date');
    this.sortDir.set('desc');
    try {
      const res = await this.api.getFolderSort(folderID);
      if (res.key === 'date' || res.key === 'from' || res.key === 'subject') {
        this.sortKey.set(res.key);
        this.sortDir.set(res.dir === 'asc' ? 'asc' : 'desc');
      }
    } catch {
      // The list still loads with the default sort.
    }
  }

  // onSortChange re-orders the folder and remembers the choice. The save is
  // fire-and-forget with a visible error: a preference that cannot be stored
  // must not take the re-ordering down with it.
  protected onSortChange(event: Event): void {
    const [key, dir] = (event.target as HTMLSelectElement).value.split(':');
    this.sortKey.set(key as MailSortKey);
    this.sortDir.set(dir === 'asc' ? 'asc' : 'desc');
    const folderID = this.selectedFolderId();
    if (folderID) {
      void this.api
        .setFolderSort(folderID, key, this.sortDir())
        .catch((err: unknown) => this.error.set(errorMessage(err)));
    }
    void this.loadList(true);
  }

  // currentOwner is the mailbox address that should be used for operations
  // on the currently selected folder. It returns the folder's owner if one
  // is selected, otherwise falls back to the shared mailbox if one is
  // explicitly selected, otherwise undefined (meaning the user's own mailbox).
  protected currentOwner(): string | undefined {
    const folder = this.currentFolders().find((f) => f.id === this.selectedFolderId());
    if (folder?.owner) return folder.owner;
    return this.selectedShared() ?? undefined;
  }

  // owner is kept for backward compatibility with compose and other operations
  // that don't have a specific folder context.
  protected owner(): string | undefined {
    return this.selectedShared() ?? undefined;
  }

  protected async selectShared(s: SharedMailbox): Promise<void> {
    this.selectedShared.set(s.address);
    this.selectedFolderId.set(null);
    this.searchQuery.set(null);
    this.searchInput = '';
    this.unreadOnly.set(false);
    this.flaggedOnly.set(false);
    this.viewMode.set('messages');
    this.selectedIds.set([]);
    this.selection.set({ kind: 'none' });

    let folders = this.sharedFolders().get(s.address);
    if (!folders) {
      const epoch = this.identityEpoch;
      try {
        const res = await this.api.listFolders(s.address);
        if (epoch !== this.identityEpoch) return;
        folders = res.folders ?? [];
        this.sharedFolders.update((m) => new Map(m).set(s.address, folders!));
      } catch (err) {
        if (epoch !== this.identityEpoch) return;
        this.error.set(errorMessage(err));
        // The mailbox could not be opened — the grant may have gone between the
        // listing and the click. Drop the half-open selection rather than leave
        // the view sitting on a mailbox with no folders behind it.
        this.forgetShared(s.address);
        return;
      }
    }

    // Opening the mailbox means opening its inbox. Without this the shared
    // mailbox is a name in the sidebar with nothing behind it.
    const inbox = folders.find((f) => f.name.toUpperCase() === 'INBOX') ?? folders[0];
    if (inbox) this.selectedFolderId.set(inbox.id);
    void this.loadList(true);
  }

  protected switchView(mode: 'messages' | 'threads'): void {
    this.viewMode.set(mode);
    void this.loadList(true);
  }

  protected toggleFilter(which: 'unread' | 'flagged'): void {
    if (which === 'unread') this.unreadOnly.update((v) => !v);
    else this.flaggedOnly.update((v) => !v);
    void this.loadList(true);
  }

  protected doSearch(): void {
    this.searchQuery.set(this.searchInput.trim() || null);
    this.selectedIds.set([]);
    void this.loadList(true);
  }

  // toggleAiSearch flips the by-meaning toggle and re-runs the search when
  // one is on: the same words, answered a different way.
  protected toggleAiSearch(): void {
    this.aiSearch.update((v) => !v);
    this.aiCoverage.set(null);
    this.aiFallback.set(false);
    if (this.searchQuery()) void this.loadList(true);
  }

  // coverageNote warns when the index holds less than everything: a search
  // over an incomplete index can only return what it holds.
  protected coverageNote(cov: AiCoverage): string {
    const pct = cov.total > 0 ? Math.round((cov.indexed / cov.total) * 100) : 0;
    return $localize`:@@mail.aiCoverageNote:Only ${pct}% of your mail is indexed — results may be incomplete.`;
  }

  protected clearSearch(): void {
    this.searchInput = '';
    this.searchQuery.set(null);
    this.selectedIds.set([]);
    void this.loadList(true);
  }

  protected onMobileFolderChange(event: Event): void {
    const id = Number((event.target as HTMLSelectElement).value);
    const folder = this.sortedFolders().find((f) => f.id === id);
    if (folder) this.selectFolder(folder);
  }

  protected openMessage(m: MessageSummary): void {
    // A draft is a message still being written, so opening it means editing it,
    // not reading a frozen copy. Anything else opens in the reader.
    if ((m.flags ?? []).includes('\\Draft')) {
      void this.openComposerFrom(m);
      return;
    }
    this.selection.set({ kind: 'message', id: m.id });
  }

  protected openThread(t: Thread): void {
    this.selection.set({ kind: 'thread', key: t.thread_key });
  }

  protected onReaderClosed(): void {
    this.selection.set({ kind: 'none' });
  }

  // --- folder operations -------------------------------------------------------

  protected newFolder(): void {
    // Start inside the selected folder, which is what "new folder" means in a
    // tree: the user can still choose Top level in the dialog.
    this.folderParent.set(this.selectedFolderId() ?? 0);
    this.folderName = '';
    this.error.set('');
    this.folderFormOpen.set(true);
  }

  protected async createFolder(): Promise<void> {
    const name = this.folderName.trim();
    if (!name) return;
    try {
      const parent = this.folderParent() || undefined;
      await this.api.createFolder(name, this.currentOwner(), parent);
      this.folderFormOpen.set(false);
      await this.refreshFolders();
      await this.refreshSharedFolders();
    } catch (err) {
      this.error.set(errorMessage(err));
    }
  }

  protected async renameFolder(f: Folder): Promise<void> {
    const name = prompt('Rename folder', folderLabel(f));
    if (!name || !name.trim() || name.trim() === folderLabel(f)) return;
    try {
      await this.api.renameFolder(f.id, name.trim(), f.owner);
      await this.refreshFolders();
      await this.refreshSharedFolders();
    } catch (err) {
      this.error.set(errorMessage(err));
    }
  }

  protected async emptyFolder(f: Folder): Promise<void> {
    if (!confirm(`Empty "${f.name}"? Its ${f.total} message(s) move to Trash.`)) return;
    try {
      await this.api.emptyFolder(f.id, f.owner);
      await this.refreshFolders();
      await this.refreshSharedFolders();
    } catch (err) {
      this.error.set(errorMessage(err));
    }
  }

  protected async deleteFolder(f: Folder): Promise<void> {
    if (!confirm(`Delete folder "${f.name}" and its ${f.total} message(s)?`)) return;
    try {
      await this.api.deleteFolder(f.id, f.owner);
      await this.refreshFolders();
      await this.refreshSharedFolders();
      if (this.selectedFolderId() === f.id) {
        const next = this.currentFolders()[0];
        if (next) {
          this.selectFolder(next, next.owner);
        } else {
          this.selectedFolderId.set(null);
          this.selection.set({ kind: 'none' });
          this.listData.set({ messages: [], total: 0, hasMore: false });
        }
      }
    } catch (err) {
      this.error.set(errorMessage(err));
    }
  }

  protected compose(): void {
    // Composing from an open shared mailbox starts the From field on that
    // address, so a new message written in the team mailbox is a team message.
    this.openComposer({ mailbox: this.owner() });
  }

  // openComposer shows the composer pane prefilled with `pre`. The prefill is
  // handed to the composer through the ComposeTarget service, which the freshly
  // (re)created composer reads once on init; the nonce makes sure a composer
  // that is already open is replaced by a clean one.
  private openComposer(pre: ComposePrefill): void {
    this.composeTarget.set(pre);
    this.composeNonce.update((n) => n + 1);
    this.composeOpen.set(true);
  }
  // --- list loading ------------------------------------------------------------

  protected async refreshAll(): Promise<void> {
    await Promise.all([this.refreshFolders(), this.refreshSharedFolders(), this.loadList(true)]);
  }

  protected loadOlder(): void {
    void this.loadList(false);
  }

  // onListScroll is the infinite scroll of the message list: reaching the
  // bottom loads the next page without a button press, a little before the
  // very bottom so the next page is there when the reader arrives. The manual
  // button stays for the case where the page does not overflow and cannot be
  // scrolled to. Search answers in one page and the conversation view has no
  // cursor pagination, so only the folder list scrolls into its next page.
  protected onListScroll(event: Event): void {
    const el = event.target as HTMLElement | null;
    if (!el) return;
    if (el.scrollTop + el.clientHeight < el.scrollHeight - 120) return;
    if (this.listLoading() || this.moreLoading()) return;
    if (this.searchQuery() || this.viewMode() !== 'messages') return;
    if (!this.listData().hasMore) return;
    void this.loadOlder();
  }

  private async loadList(reset: boolean, quiet = false): Promise<void> {
    const seq = ++this.listSeq;
    const q = this.searchQuery();
    const folderId = this.selectedFolderId();
    const done = (fn: () => void): void => {
      if (seq === this.listSeq) fn();
    };

    if (q) {
      if (!quiet) {
        this.listLoading.set(true);
        this.error.set('');
      }
      try {
        const res = await this.api.search(
          q,
          folderId ?? 0,
          50,
          this.currentOwner(),
          this.aiSearch(),
        );
        const messages = res.messages ?? [];
        this.aiCoverage.set(res.coverage ?? null);
        this.aiFallback.set(this.aiSearch() && res.ai_requested === true);
        done(() => this.listData.set({ messages, total: messages.length, hasMore: false }));
      } catch (err) {
        if (!quiet) done(() => this.error.set(errorMessage(err)));
      } finally {
        if (!quiet) done(() => this.listLoading.set(false));
      }
      return;
    }

    if (!folderId) {
      this.listData.set({ messages: [], total: 0, hasMore: false });
      this.threads.set([]);
      return;
    }

    if (this.viewMode() === 'threads') {
      if (!quiet) {
        this.listLoading.set(true);
        this.error.set('');
      }
      try {
        const res = await this.api.listThreads(folderId, 50, this.currentOwner());
        done(() => this.threads.set(res.threads ?? []));
      } catch (err) {
        if (!quiet) done(() => this.error.set(errorMessage(err)));
      } finally {
        if (!quiet) done(() => this.listLoading.set(false));
      }
      return;
    }

    const opts = {
      unread: this.unreadOnly() || undefined,
      flagged: this.flaggedOnly() || undefined,
      sort: this.sortKey(),
      dir: this.sortDir(),
      owner: this.currentOwner(),
    };

    if (!reset) {
      const cur = this.listData();
      if (!cur.hasMore || !cur.cursor) return;
      this.moreLoading.set(true);
      try {
        const res = await this.api.listMessages(folderId, { ...opts, cursor: cur.cursor });
        done(() =>
          this.listData.set({
            messages: [...cur.messages, ...(res.messages ?? [])],
            total: res.total,
            hasMore: res.has_more,
            cursor: res.next_cursor,
          }),
        );
      } catch (err) {
        done(() => this.error.set(errorMessage(err)));
      } finally {
        done(() => this.moreLoading.set(false));
      }
      return;
    }

    if (!quiet) {
      this.listLoading.set(true);
      this.error.set('');
    }
    try {
      const res = await this.api.listMessages(folderId, opts);
      done(() =>
        this.listData.set({
          messages: res.messages ?? [],
          total: res.total,
          hasMore: res.has_more,
          cursor: res.next_cursor,
        }),
      );
    } catch (err) {
      if (!quiet) done(() => this.error.set(errorMessage(err)));
    } finally {
      if (!quiet) done(() => this.listLoading.set(false));
    }
  }

  // --- rows and batch actions ---------------------------------------------------

  protected hasSeen(m: MessageSummary): boolean {
    return hasFlag(m.flags, FLAG_SEEN);
  }

  protected hasFlagged(m: MessageSummary): boolean {
    return hasFlag(m.flags, FLAG_FLAGGED);
  }

  protected isOpen(id: number): boolean {
    const s = this.selection();
    return s.kind === 'message' && s.id === id;
  }

  protected isThreadOpen(key: string): boolean {
    const s = this.selection();
    return s.kind === 'thread' && s.key === key;
  }

  protected isSelected(id: number): boolean {
    return this.selectedIds().includes(id);
  }

  // --- multi-selection and the row menu ---------------------------------------

  // A plain click opens the message; ctrl/cmd adds or removes it from the
  // selection, and shift extends from the last row the user clicked. The
  // anchor is what shift measures from, so clicking around and then shift-
  // clicking extends from the most recent plain or ctrl click.
  protected onRowClick(m: MessageSummary, event: MouseEvent): void {
    if (this.suppressClick) return;
    if (event.ctrlKey || event.metaKey) {
      this.toggleSelectId(m.id);
      this.anchorId = m.id;
      return;
    }
    if (event.shiftKey && this.anchorId) {
      this.selectRange(this.anchorId, m.id);
      return;
    }
    this.anchorId = m.id;
    this.openMessage(m);
  }

  // Right-clicking a row selects it unless it is already part of the
  // selection, so the menu's actions apply to what the user pointed at — and
  // to the rest of the selection when they pointed at a member of it.
  protected onRowContext(event: MouseEvent, m: MessageSummary): void {
    event.preventDefault();
    if (!this.isSelected(m.id)) {
      this.selectedIds.set([m.id]);
      this.anchorId = m.id;
    }
    const width = 224;
    const height = 360;
    this.contextMenu.set({
      x: Math.max(8, Math.min(event.clientX, window.innerWidth - width)),
      y: Math.max(8, Math.min(event.clientY, window.innerHeight - height)),
      message: m,
    });
  }

  protected closeContextMenu(): void {
    this.contextMenu.set(null);
  }

  private toggleSelectId(id: number): void {
    const cur = this.selectedIds();
    this.selectedIds.set(cur.includes(id) ? cur.filter((x) => x !== id) : [...cur, id]);
  }

  // selectRange replaces the selection with everything between the anchor and
  // the clicked row, in list order — the standard shift-click behaviour.
  private selectRange(anchorId: number, endId: number): void {
    const msgs = this.listData().messages;
    const a = msgs.findIndex((m) => m.id === anchorId);
    const b = msgs.findIndex((m) => m.id === endId);
    if (a < 0 || b < 0) return;
    const [lo, hi] = a <= b ? [a, b] : [b, a];
    this.selectedIds.set(msgs.slice(lo, hi + 1).map((m) => m.id));
  }

  // Drag selection: pressing in the list and dragging draws a rectangle; on
  // release every row it touches becomes the selection. A press that never
  // moves is an ordinary click and is left to the row handler.
  private marqueeStart: { x: number; y: number } | null = null;
  private marqueeActive = false;
  private suppressClick = false;
  private anchorId = 0;

  protected onListMouseDown(event: MouseEvent): void {
    if (event.button !== 0) return;
    const target = event.target as HTMLElement | null;
    // Buttons, checkboxes and links keep their own click behaviour; the
    // marquee must not steal it.
    if (target?.closest('button, input, select, a')) return;
    const start = { x: event.clientX, y: event.clientY };
    this.marqueeStart = start;
    this.marqueeActive = false;
    const move = (e: MouseEvent): void => {
      if (!this.marqueeStart) return;
      const dx = Math.abs(e.clientX - this.marqueeStart.x);
      const dy = Math.abs(e.clientY - this.marqueeStart.y);
      if (!this.marqueeActive && dx + dy < 6) return;
      this.marqueeActive = true;
      this.marquee.set(this.rectFrom(this.marqueeStart.x, this.marqueeStart.y, e.clientX, e.clientY));
    };
    const up = (e: MouseEvent): void => {
      window.removeEventListener('mousemove', move);
      window.removeEventListener('mouseup', up);
      this.marqueeStart = null;
      this.marquee.set(null);
      if (this.marqueeActive) {
        this.selectInRect(this.rectFrom(start.x, start.y, e.clientX, e.clientY));
        // The click that follows a drag must not open a message.
        this.suppressClick = true;
        setTimeout(() => (this.suppressClick = false), 0);
      }
      this.marqueeActive = false;
    };
    window.addEventListener('mousemove', move);
    window.addEventListener('mouseup', up);
  }

  private rectFrom(x1: number, y1: number, x2: number, y2: number): { x: number; y: number; w: number; h: number } {
    return {
      x: Math.min(x1, x2),
      y: Math.min(y1, y2),
      w: Math.abs(x2 - x1),
      h: Math.abs(y2 - y1),
    };
  }

  private selectInRect(rect: { x: number; y: number; w: number; h: number }): void {
    const rows = document.querySelectorAll<HTMLElement>('[data-msg-row]');
    const ids: number[] = [];
    rows.forEach((row) => {
      const id = Number(row.dataset['msgId']);
      if (!id) return;
      const r = row.getBoundingClientRect();
      const touches =
        r.bottom >= rect.y && r.top <= rect.y + rect.h && r.right >= rect.x && r.left <= rect.x + rect.w;
      if (touches) ids.push(id);
    });
    this.selectedIds.set(ids);
    if (ids.length) this.anchorId = ids[ids.length - 1];
  }

  // --- row menu actions --------------------------------------------------------

  // Save the selection: one message becomes an .eml, several become a zip the
  // server builds from the same raw bytes a single export serves.
  protected async exportSelected(): Promise<void> {
    const ids = this.selectedIds();
    if (!ids.length) return;
    this.closeContextMenu();
    this.batchBusy.set(true);
    this.error.set('');
    try {
      if (ids.length === 1) {
        const blob = await this.api.raw(ids[0], this.currentOwner());
        this.saveBlob(blob, this.messageFileName(ids[0]));
      } else {
        const blob = await this.api.exportMessages(ids, this.currentOwner());
        this.saveBlob(blob, 'messages.zip');
      }
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.batchBusy.set(false);
    }
  }

  // messageFileName names a single export after the message's subject, with
  // the characters no file name may carry replaced.
  private messageFileName(id: number): string {
    const m = this.listData().messages.find((x) => x.id === id);
    const subject = (m?.subject || '').replace(/[\\/:*?"<>|\r\n]/g, '-').trim().slice(0, 80);
    return `${subject || `message-${id}`}.eml`;
  }

  private saveBlob(blob: Blob, name: string): void {
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = name;
    document.body.appendChild(a);
    a.click();
    a.remove();
    setTimeout(() => URL.revokeObjectURL(url), 10_000);
  }

  protected moveSelectedFromMenu(folderId: number): void {
    this.closeContextMenu();
    void this.moveSelected(folderId);
  }

  // editAsNewFromMenu opens the right-clicked message as an editable message.
  // A draft is edited in place; anything else starts a fresh copy of its
  // content. The list only holds summaries, so the full message is fetched
  // first.
  protected async editAsNewFromMenu(): Promise<void> {
    const m = this.contextMenu()?.message;
    if (!m) return;
    this.closeContextMenu();
    await this.openComposerFrom(m);
  }

  // openComposerFrom fills the composer with a message's recipients, subject
  // and body. Drafts keep their id so saving replaces them; other messages
  // open as new ones.
  private async openComposerFrom(m: MessageSummary): Promise<void> {
    this.error.set('');
    try {
      const d = await this.api.get(m.id, this.currentOwner());
      const isDraft = (d.flags ?? []).includes('\\Draft');
      this.openComposer({
        to: d.to ?? [],
        cc: d.cc ?? [],
        subject: d.subject,
        quoted_html: d.html_body ?? '',
        quoted_text: d.text_body ?? '',
        draft_id: isDraft ? d.id : undefined,
        message_id: d.id,
        mailbox: d.from?.[0]?.address || this.currentOwner(),
      });
    } catch (err) {
      this.error.set(errorMessage(err));
    }
  }

  protected async quickFlag(m: MessageSummary, event: Event): Promise<void> {
    event.stopPropagation();
    const set = !hasFlag(m.flags, FLAG_FLAGGED);
    try {
      await this.api.setFlag(m.id, FLAG_FLAGGED, set, this.currentOwner());
      this.listData.update((cur) => ({
        ...cur,
        messages: cur.messages.map((x) =>
          x.id === m.id
            ? {
                ...x,
                flags: set ? [...x.flags, FLAG_FLAGGED] : x.flags.filter((f) => f !== FLAG_FLAGGED),
              }
            : x,
        ),
      }));
    } catch (err) {
      this.error.set(errorMessage(err));
    }
  }

  private async moveSelected(folderId: number): Promise<void> {
    const ids = this.selectedIds();
    if (!ids.length || !folderId) return;
    this.batchBusy.set(true);
    this.error.set('');
    try {
      await this.api.move(ids, folderId, this.currentOwner());
      this.selectedIds.set([]);
      await this.refreshAll();
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.batchBusy.set(false);
    }
  }

  protected async batch(kind: 'archive' | 'trash' | 'delete'): Promise<void> {
    const ids = this.selectedIds();
    if (!ids.length) return;
    if (
      kind === 'delete' &&
      !confirm(`Permanently delete ${ids.length} message(s)? This cannot be undone.`)
    ) {
      return;
    }
    this.batchBusy.set(true);
    this.error.set('');
    try {
      if (kind === 'archive') await this.api.archive(ids, this.currentOwner());
      else if (kind === 'trash') await this.api.trash(ids, this.currentOwner());
      else await this.api.delete(ids, this.currentOwner());
      this.selectedIds.set([]);
      await this.refreshAll();
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.batchBusy.set(false);
    }
  }

  protected async batchRead(read: boolean): Promise<void> {
    const ids = this.selectedIds();
    this.batchBusy.set(true);
    this.error.set('');
    try {
      await Promise.all(ids.map((id) => this.api.markRead(id, read, this.currentOwner())));
      await this.refreshAll();
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.batchBusy.set(false);
    }
  }

  protected async batchFlag(set: boolean): Promise<void> {
    const ids = this.selectedIds();
    this.batchBusy.set(true);
    this.error.set('');
    try {
      await Promise.all(
        ids.map((id) => this.api.setFlag(id, FLAG_FLAGGED, set, this.currentOwner())),
      );
      await this.refreshAll();
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.batchBusy.set(false);
    }
  }
}
