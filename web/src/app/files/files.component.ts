import { AfterViewInit, ChangeDetectionStrategy, Component, ElementRef, OnDestroy, OnInit, inject, signal, viewChild } from '@angular/core';
import { ActivatedRoute, Router } from '@angular/router';
import { Subscription } from 'rxjs';
import { DomSanitizer, SafeResourceUrl } from '@angular/platform-browser';
import { FormsModule } from '@angular/forms';
import { AuthService } from '../core/auth/auth.service';
import { errorMessage } from '../core/http-error';
import { DriveFile, DriveFolder, DriveShare, DriveView, DriveVersion, DriveVersions, DriveTrash, FilesApi, FileConflictError, WritableFolder } from '../core/files/files-api';
import { CRAFT_DOCUMENTS, CraftApp } from '../core/files/craft-apps';
import { FileConflictDialogComponent } from '../core/files/file-conflict-dialog.component';
import { AiApi } from '../core/ai/ai-api';
import { AiCoverage } from '../core/ai/ai.models';
import { OrganizationApi, OrganizationGroup } from '../core/organization/organization-api';
import { ProfileApi } from '../core/profile/profile-api';
import { ContactsApi } from '../core/contacts/contacts-api';
import { Suggestion } from '../core/contacts/contacts.models';
import { VideoPlayerComponent } from './video-player.component';

interface FilePreview {
  file: DriveFile;
  kind: 'text' | 'image' | 'video' | 'pdf' | 'other';
  text?: string;
  url?: string;
  // PDFs run in an iframe, a resource URL context Angular insists on trusting.
  trustedUrl?: SafeResourceUrl;
}

// SharePerson is one recipient picked in the share tag input.
interface SharePerson {
  address: string;
  name: string;
}

// SortKey is a list-view column the server orders a folder by.
type SortKey = 'name' | 'type' | 'size' | 'modified';

interface CraftEditor {
  file: DriveFile;
  app: CraftApp;
  src: string;
  // Sanitized once: binding a fresh SafeResourceUrl on every change-detection
  // cycle reloads the editor iframe and restarts the craft app.
  srcTrusted: SafeResourceUrl;
  dirty: boolean;
  ready: boolean;
  // True after the app reported that it failed to start, so the loading
  // overlay does not mask the host's error message.
  failed?: boolean;
  // A new document: create the drive file first, but let the craft app start
  // blank instead of asking it to parse an empty placeholder.
  fresh: boolean;
  // Bytes handed to the editor for an unsaved document opened from Apps (a
  // blank template, without a drive file behind it yet).
  initialBytes?: ArrayBuffer;
}

interface CraftDestination {
  ed: CraftEditor;
  blob: Blob;
  name: string;
}

// A save refused because the stored file changed meanwhile: the user's bytes
// and the stored revision, waiting on the modal decision.
interface ConflictSave {
  ed: CraftEditor;
  blob: Blob;
  storedName: string;
  current: DriveFile;
}

interface ContextMenu {
  x: number;
  y: number;
  folder?: DriveFolder;
  file?: DriveFile;
}

// A file or folder read from a drag-and-drop FileSystemEntry, kept as a tree
// so a dropped folder can be recreated before its contents are uploaded.
interface DroppedNode {
  name: string;
  file?: File;
  children?: DroppedNode[];
}

@Component({
  selector: 'app-files',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [FormsModule, VideoPlayerComponent, FileConflictDialogComponent],
  template: `
    <main class="mx-auto max-w-6xl px-4 py-8 sm:px-6">
      @if (craftStandalone() && !editor()) {
        <div class="fixed inset-0 z-30 flex flex-col items-center justify-center gap-3 bg-slate-50 p-6 text-center">
          @if (error()) {
            <p class="max-w-lg rounded-lg bg-rose-50 px-4 py-3 text-sm text-rose-700" data-testid="craft-standalone-error">{{ error() }}</p>
          } @else {
            <p class="text-sm text-slate-500">Opening editor…</p>
          }
          <button type="button" (click)="goApps()" class="rounded-lg border border-slate-300 bg-white px-3 py-1.5 text-sm font-medium text-slate-700 hover:bg-slate-50">← Back to Apps</button>
        </div>
      }
      <header class="mb-5 flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 class="text-2xl font-semibold tracking-tight text-slate-900" i18n="@@files.title">Files</h1>
          <p class="mt-1 text-sm text-slate-500" i18n="@@files.intro">
            Your drive. Files share the mailbox quota with mail and can be shared with
            people, groups or a public link.
          </p>
        </div>
        <span class="rounded-full bg-slate-100 px-3 py-1 text-xs text-slate-600">
          <span i18n="@@files.hint">Right-click for actions · drag files or folders here to upload</span>
        </span>
      </header>

      @if (error()) { <p class="mb-4 rounded-lg bg-rose-50 px-3 py-2 text-sm text-rose-700">{{ error() }}</p> }
      @if (ok()) {
        <div class="mb-4 flex items-center justify-between gap-3 rounded-lg bg-emerald-50 px-3 py-2 text-sm text-emerald-700">
          <span>{{ ok() }}</span>
          @if (okEditFile()) {
            <button i18n="@@files.edit" type="button" class="shrink-0 rounded bg-emerald-600 px-2 py-1 text-xs font-medium text-white hover:bg-emerald-700"
              (click)="editNotedFile()">Edit</button>
          }
        </div>
      }
      @if (warnCraft()) {
        <p class="mb-4 rounded-lg bg-amber-50 px-3 py-2 text-sm text-amber-800">
          {{ warnCraft() }}
        </p>
      }

      <div class="flex flex-col gap-4 lg:flex-row lg:items-start">
        <aside class="w-full shrink-0 rounded-2xl bg-white shadow-sm ring-1 ring-slate-200 lg:w-64">
          <div class="px-3 py-3">
            <h2 class="text-xs font-semibold uppercase tracking-wide text-slate-500" i18n="@@files.favorites">Favorites</h2>
            <ul class="mt-1 space-y-0.5">
              <li class="rounded px-1 py-1 hover:bg-slate-50">
                <button type="button" (click)="goHome()" class="flex w-full min-w-0 cursor-pointer items-center gap-1 text-left text-sm text-slate-700">
                  <span aria-hidden="true">🏠</span><span class="truncate" i18n="@@files.home">Home</span>
                </button>
              </li>
              @for (folder of (view()?.favorite_folders ?? []); track folder.id) {
                <li class="flex items-center justify-between gap-1 rounded px-1 py-1 hover:bg-slate-50">
                  <button type="button" (click)="open(folder.id)" class="flex min-w-0 cursor-pointer items-center gap-1 text-left text-sm text-slate-700">
                    <span aria-hidden="true">📁</span>
                    <span class="truncate">{{ folder.name }}</span>
                  </button>
                  <button type="button" (click)="toggleFavoriteFolder(folder)" title="Remove from favorites"
                    class="rounded px-1 text-slate-400 hover:text-slate-700">★</button>
                </li>
              }
              @for (file of (view()?.favorite_files ?? []); track file.id) {
                <li class="flex items-center justify-between gap-1 rounded px-1 py-1 hover:bg-slate-50">
                  <button type="button" (click)="openFile(file)" class="flex min-w-0 cursor-pointer items-center gap-1 text-left text-sm text-slate-700">
                    <span aria-hidden="true">{{ fileIcon(file) }}</span>
                    <span class="truncate">{{ file.name }}</span>
                  </button>
                  <button type="button" (click)="toggleFavoriteFile(file)" title="Remove from favorites"
                    class="rounded px-1 text-slate-400 hover:text-slate-700">★</button>
                </li>
              }
              @if (favoritesEmpty()) { <li class="px-1 py-1 text-xs text-slate-400" i18n="@@files.starHint">Star a folder or file to keep it here.</li> }
            </ul>
          </div>
          <div class="border-t border-slate-100 px-3 py-3">
            <h2 class="text-xs font-semibold uppercase tracking-wide text-slate-500" i18n="@@files.shared">Shared with me</h2>
            <ul class="mt-1 space-y-1">
              @for (folder of (view()?.shared ?? []); track folder.id) {
                <li class="rounded px-1 py-1 hover:bg-slate-50">
                  <button type="button" (click)="open(folder.id)" class="flex w-full min-w-0 cursor-pointer items-center gap-1 text-left text-sm text-slate-700">
                    <span aria-hidden="true">📁</span>
                    <span class="min-w-0 flex-1 truncate">{{ folder.name }}</span>
                    <span class="rounded bg-slate-100 px-1 text-[10px] uppercase text-slate-500">{{ folder.level }}</span>
                  </button>
                  <p class="ml-5 truncate text-xs text-slate-400">{{ folder.owner }}</p>
                </li>
              }
              @if (sharedEmpty()) { <li class="px-1 py-1 text-xs text-slate-400" i18n="@@files.sharedEmpty">Nothing shared with you yet.</li> }
            </ul>
          </div>
          <div class="border-t border-slate-100 px-3 py-3">
            <button type="button" (click)="showTrash()"
              class="flex w-full cursor-pointer items-center gap-2 rounded px-1 py-1 text-left text-sm text-slate-700 hover:bg-slate-50"
              [class.bg-brand-50]="trashMode()">
              <span aria-hidden="true">🗑️</span><span i18n="@@files.trash">Trash</span>
            </button>
          </div>
        </aside>
        <div class="min-w-0 flex-1">
          @if (trashMode()) {
            @if (loading()) {
              <p i18n="@@files.loading-trash" class="text-sm text-slate-500">Loading trash…</p>
            } @else if (trash(); as t) {
              <section class="rounded-2xl bg-white shadow-sm ring-1 ring-slate-200">
                <div class="flex flex-wrap items-center justify-between gap-3 border-b border-slate-100 px-4 py-3">
                  <div>
                    <h2 class="text-base font-semibold text-slate-900" i18n="@@files.trashTitle">Trash</h2>
                    <p class="mt-1 text-xs text-slate-500">
                      <span i18n="@@files.trashRetention">Items stay here for {{ t.retain_days }} days, then they are permanently removed.</span>
                    </p>
                  </div>
                  <div class="flex items-center gap-2">
                    <button type="button" (click)="leaveTrash()" class="rounded-lg border border-slate-300 px-3 py-1.5 text-sm text-slate-700 hover:bg-slate-50" i18n="@@files.backToFiles">Back to files</button>
                    <button type="button" (click)="emptyTrash()" [disabled]="busy() || ((t.folders?.length ?? 0) + (t.files?.length ?? 0)) === 0"
                      class="rounded-lg bg-slate-800 px-3 py-1.5 text-sm text-white hover:bg-slate-900 disabled:opacity-50" i18n="@@files.emptyTrash">Empty trash</button>
                  </div>
                </div>
                @if ((t.folders?.length ?? 0) + (t.files?.length ?? 0) === 0) {
                  <p class="px-4 py-8 text-center text-sm text-slate-400" i18n="@@files.trashEmpty">The trash is empty.</p>
                } @else {
                  <table class="w-full">
                    <thead class="border-b border-slate-100 bg-slate-50">
                      <tr>
                        <th class="px-4 py-2 text-left text-xs font-semibold uppercase text-slate-500" i18n="@@files.name">Name</th>
                        <th class="px-4 py-2 text-left text-xs font-semibold uppercase text-slate-500" i18n="@@files.type">Type</th>
                        <th class="px-4 py-2 text-left text-xs font-semibold uppercase text-slate-500" i18n="@@files.deleted">Deleted</th>
                        <th class="px-4 py-2 text-right text-xs font-semibold uppercase text-slate-500" i18n="@@files.actions">Actions</th>
                      </tr>
                    </thead>
                    <tbody class="divide-y divide-slate-100">
                      @for (folder of (t.folders ?? []); track folder.id) {
                        <tr class="hover:bg-slate-50">
                          <td class="px-4 py-2"><span class="flex items-center gap-2 text-sm font-medium text-slate-800"><span aria-hidden="true">📁</span>{{ folder.name }}</span></td>
                          <td class="px-4 py-2 text-sm text-slate-500" i18n="@@files.folder">Folder</td>
                          <td class="px-4 py-2 text-sm text-slate-500">{{ modifiedLabel(folder.trashed_at ?? folder.updated_at) }}</td>
                          <td class="px-4 py-2 text-right text-sm">
                            <button type="button" (click)="restoreFolder(folder)" [disabled]="busy()" class="rounded border border-slate-300 px-2 py-1 text-slate-700 hover:bg-slate-50 disabled:opacity-50" i18n="@@files.restore">Restore</button>
                            <button type="button" (click)="purgeFolder(folder)" [disabled]="busy()" class="ml-1 rounded border border-rose-300 px-2 py-1 text-rose-700 hover:bg-rose-50 disabled:opacity-50" i18n="@@files.deletePermanently">Delete permanently</button>
                          </td>
                        </tr>
                      }
                      @for (file of (t.files ?? []); track file.id) {
                        <tr class="hover:bg-slate-50">
                          <td class="px-4 py-2"><span class="flex items-center gap-2 text-sm font-medium text-slate-800"><span aria-hidden="true">{{ fileIcon(file) }}</span>{{ file.name }}</span></td>
                          <td class="px-4 py-2 text-sm text-slate-500">{{ fileTypeLabel(file) }}</td>
                          <td class="px-4 py-2 text-sm text-slate-500">{{ modifiedLabel(file.trashed_at ?? file.updated_at) }}</td>
                          <td class="px-4 py-2 text-right text-sm">
                            <button i18n="@@files.restore" type="button" (click)="restoreFile(file)" [disabled]="busy()" class="rounded border border-slate-300 px-2 py-1 text-slate-700 hover:bg-slate-50 disabled:opacity-50">Restore</button>
                            <button i18n="@@files.delete-permanently" type="button" (click)="purgeFile(file)" [disabled]="busy()" class="ml-1 rounded border border-rose-300 px-2 py-1 text-rose-700 hover:bg-rose-50 disabled:opacity-50">Delete permanently</button>
                          </td>
                        </tr>
                      }
                    </tbody>
                  </table>
                }
              </section>
            }
          } @else if (loading()) {
        <p class="text-sm text-slate-500" i18n="@@files.loading">Loading files…</p>
      } @else if (view(); as v) {
        <section
          class="relative rounded-2xl bg-white shadow-sm ring-1 ring-slate-200"
          (dragover)="onDragOver($event)"
          (dragenter)="onDragOver($event)"
          (dragleave)="onDragLeave($event)"
          (drop)="onDrop($event)">
          @if (dropActive()) {
            <div class="pointer-events-none absolute inset-0 z-10 flex flex-col items-center justify-center gap-2 rounded-2xl border-2 border-dashed border-brand-500 bg-brand-50/85">
              <span class="text-3xl" aria-hidden="true">📥</span>
              <p i18n="@@files.drop-files-or-folders-to" class="text-sm font-medium text-brand-800">Drop files or folders to upload</p>
            </div>
          }
          @if (dropBusy()) {
            <p class="border-b border-slate-100 bg-brand-50 px-4 py-2 text-xs text-brand-800">
              Uploading {{ dropProgress() }} of {{ dropTotal() }} files…
            </p>
          }
          <div class="flex flex-wrap items-center justify-between gap-3 border-b border-slate-100 px-4 py-3">
            <nav class="flex flex-wrap items-center gap-1 text-sm text-slate-600">
              @if (searchQuery()) {
                <span class="px-2 py-1 font-medium text-slate-900">Search results for “{{ searchQuery() }}”</span>
                <button i18n="@@files.clear" type="button" (click)="clearSearch()" class="rounded px-2 py-1 text-brand-700 hover:bg-slate-100">Clear</button>
                @if (aiSearch() && aiCoverage(); as cov) {
                  @if (!cov.complete) {
                    <span class="text-[11px] text-amber-700" data-testid="files-ai-coverage">{{ coverageNote(cov) }}</span>
                  }
                }
              } @else {
                @for (crumb of parentCrumbs(v.breadcrumb); track crumb.id) {
                  <button type="button" (click)="open(crumb.id)" class="rounded px-2 py-1 hover:bg-slate-100">{{ crumb.name }}</button>
                  <span class="text-slate-300">/</span>
                }
                <span class="px-2 py-1 font-medium text-slate-900">{{ v.folder.name }}</span>
              }
            </nav>
            <div class="flex flex-wrap items-center gap-2">
              <input
                name="driveSearch"
                [ngModel]="searchText"
                (ngModelChange)="onSearchInput($event)"
                i18n-placeholder="@@files.search-drive" placeholder="Search drive"
                class="w-56 rounded-lg border border-slate-300 px-3 py-1.5 text-sm"
              />
              <button
                type="button"
                class="rounded-lg border px-2.5 py-1.5 text-xs font-medium transition disabled:opacity-40"
                [class.border-brand-600]="aiSearch()"
                [class.bg-brand-600]="aiSearch()"
                [class.text-white]="aiSearch()"
                [class.border-slate-300]="!aiSearch()"
                [class.bg-white]="!aiSearch()"
                [class.text-slate-600]="!aiSearch()"
                [class.hover:bg-slate-100]="!aiSearch()"
                i18n-title="@@files.aiSearchTitle"
                title="Search by meaning, not just by words"
                data-testid="files-ai-toggle"
                [disabled]="!aiAvailable"
                (click)="toggleAI()"
              >
                AI
              </button>
              @if (aiSearch()) {
                <label
                  class="cursor-pointer rounded-lg border border-slate-300 bg-white px-2.5 py-1.5 text-xs font-medium text-slate-600 hover:bg-slate-100"
                  i18n-title="@@files.aiImageTitle"
                  title="Search by a picture"
                >
                  <input type="file" accept="image/*" class="hidden" data-testid="files-ai-image"
                    (change)="onAIImage($event)" />
                  {{ aiImage() ? aiImage()!.name : aiImageLabel }}
                </label>
                @if (aiImage()) {
                  <button type="button" class="text-xs text-slate-400 hover:text-rose-600"
                    i18n="@@files.aiImageClear" (click)="clearAIImage()">×</button>
                }
              }
              <div class="inline-flex overflow-hidden rounded-lg border border-slate-300">
                <button type="button" (click)="viewMode.set('list')" class="px-2 py-1.5 text-sm" [class.bg-brand-50]="viewMode() === 'list'" i18n="@@files.list">List</button>
                <button type="button" (click)="viewMode.set('grid')" class="px-2 py-1.5 text-sm" [class.bg-brand-50]="viewMode() === 'grid'" i18n="@@files.grid">Grid</button>
              </div>
              <div class="relative">
                <button type="button" (click)="newMenu.update((open) => !open)" [disabled]="busy() || v.level !== 'write'"
                  class="rounded-lg border border-slate-300 px-3 py-1.5 text-sm text-slate-700 hover:bg-slate-50 disabled:opacity-50" i18n="@@files.new">New ▾</button>
                @if (newMenu()) {
                  <div class="fixed inset-0 z-10" (click)="newMenu.set(false)"></div>
                  <div class="absolute left-0 z-20 mt-1 max-h-80 w-60 overflow-auto rounded-lg border border-slate-200 bg-white py-1 shadow-xl">
                    <button type="button" (click)="newMenu.set(false); createFolder()" class="flex w-full items-center gap-2 px-3 py-1.5 text-left text-sm hover:bg-slate-50"><span aria-hidden="true">📁</span> Folder</button>
                    @for (doc of craftMenu; track doc.app) {
                      <button type="button" (click)="newMenu.set(false); createCraft(doc.app)" class="flex w-full items-center gap-2 px-3 py-1.5 text-left text-sm hover:bg-slate-50"><span aria-hidden="true">{{ doc.icon }}</span> {{ doc.label }}</button>
                    }
                  </div>
                }
              </div>
              <label class="cursor-pointer rounded-lg bg-brand-700 px-3 py-1.5 text-sm font-medium text-white hover:bg-brand-800"
                [class.opacity-50]="busy() || v.level !== 'write'">
                <span i18n="@@files.upload">Upload</span>
                <input type="file" class="hidden" (change)="upload($event)" [disabled]="busy() || v.level !== 'write'" />
              </label>
              <button type="button" (click)="toggleShare(v.folder)" class="rounded-lg border border-slate-300 px-3 py-1.5 text-sm text-slate-700 hover:bg-slate-50">
                <span>@if (shareOpen()) { <span i18n="@@files.hide-shares">Hide shares</span> } @else { <span i18n="@@files.share">Share</span> }</span>
              </button>
            </div>
          </div>

          @if (shareOpen() && shareTarget()) {
            <div class="fixed inset-0 z-40 flex items-center justify-center bg-slate-900/40 p-4" (click)="closeShareModal()">
              <div class="max-h-[85vh] w-full max-w-lg overflow-auto rounded-2xl bg-white p-4 shadow-xl" (click)="$event.stopPropagation()">
                <div class="mb-2 flex items-start justify-between gap-3">
                  <h2 class="text-sm font-semibold text-slate-800">Share “{{ shareTarget()!.name }}”</h2>
                  <button i18n="@@files.close" type="button" class="rounded px-2 py-1 text-sm text-slate-500 hover:bg-slate-100" (click)="closeShareModal()">Close</button>
                </div>
                <p i18n="@@files.a-share-covers-this-folder" class="mt-1 text-xs text-slate-500">A share covers this folder and everything under it. Public links are read-only.</p>
              <ul class="mt-3 divide-y divide-slate-200">
                @for (share of shares(); track share.id) {
                  <li class="flex flex-wrap items-center justify-between gap-2 py-2 text-sm">
                    <span class="text-slate-700">
                      @if (share.subject_kind === 'user') { person: <span class="font-medium">{{ share.subject }}</span> }
                      @else if (share.subject_kind === 'group') { group #{{ share.group_id }} }
                      @else { public link <a [href]="share.url" class="ml-2 text-brand-700 hover:underline">{{ share.url }}</a> }
                      <span class="ml-2 text-xs text-slate-500">{{ share.level }}</span>
                    </span>
                    <span class="flex items-center gap-2">
                      @if (share.url) { <button i18n="@@files.copy-link" type="button" (click)="copyLink(share.url)" class="text-xs text-brand-700 hover:underline">Copy link</button> }
                      <button i18n="@@files.remove" type="button" (click)="removeShare(share)" class="text-xs text-rose-600 hover:underline">Remove</button>
                    </span>
                  </li>
                } @empty { <li i18n="@@files.not-shared-yet" class="py-2 text-sm text-slate-500">Not shared yet.</li> }
              </ul>
              <div class="mt-3 flex flex-wrap items-end gap-2">
                <div class="block">
                  <span i18n="@@files.people" class="mb-1 block text-xs font-medium text-slate-600">People</span>
                  <div class="relative w-80">
                    <div class="flex min-h-9 flex-wrap items-center gap-1 rounded-lg border border-slate-300 bg-white px-2 py-1">
                      @for (p of sharePeople(); track p.address; let i = $index) {
                        <span class="flex max-w-full items-center gap-1 rounded-full bg-slate-100 px-2 py-0.5 text-xs text-slate-700">
                          <span class="truncate">{{ p.name || p.address }}</span>
                          <button type="button" class="text-slate-400 hover:text-rose-600" (click)="removeSharePerson(i)"
                            [attr.aria-label]="'Remove ' + p.address">×</button>
                        </span>
                      }
                      <input [(ngModel)]="shareDraft" name="shareDraft" i18n-placeholder="@@files.add-a-person" placeholder="add a person…"
                        class="min-w-24 flex-1 border-0 bg-transparent p-0 text-sm outline-none"
                        (input)="onShareDraft()" (keydown)="onShareDraftKey($event)" />
                    </div>
                    @if (shareSuggestions().length) {
                      <ul class="absolute z-20 mt-1 max-h-56 w-full overflow-auto rounded-lg border border-slate-200 bg-white shadow-lg">
                        @for (s of shareSuggestions(); track s.address) {
                          <li>
                            <button type="button" class="block w-full px-3 py-1.5 text-left text-sm hover:bg-slate-50"
                              (click)="pickSuggestion(s)">
                              <span class="font-medium text-slate-800">{{ s.displayName || s.address }}</span>
                              <span class="block truncate text-xs text-slate-500">{{ s.address }}</span>
                            </button>
                          </li>
                        }
                      </ul>
                    }
                  </div>
                </div>
                <label class="block">
                  <span i18n="@@files.access" class="mb-1 block text-xs font-medium text-slate-600">Access</span>
                  <select [(ngModel)]="shareLevel" name="shareLevel" class="rounded-lg border border-slate-300 px-2 py-1.5 text-sm">
                    <option i18n="@@files.read" value="read">Read</option><option i18n="@@files.read-and-write" value="write">Read and write</option>
                  </select>
                </label>
                <button i18n="@@files.share-with-people" type="button" (click)="sharePerson()" [disabled]="busy() || !sharePeople().length"
                  class="rounded-lg bg-slate-800 px-3 py-1.5 text-sm text-white disabled:opacity-50">Share with people</button>
                @if (groups().length) {
                  <label class="block">
                    <span i18n="@@files.group" class="mb-1 block text-xs font-medium text-slate-600">Group</span>
                    <select [(ngModel)]="shareGroupID" name="shareGroupID" class="rounded-lg border border-slate-300 px-2 py-1.5 text-sm">
                      <option i18n="@@files.choose-a-group" [ngValue]="0">Choose a group</option>
                      @for (g of groups(); track g.id) { <option [ngValue]="g.id">{{ g.everyone ? 'Everyone' : g.name }}</option> }
                    </select>
                  </label>
                  <button i18n="@@files.share-with-group" type="button" (click)="shareGroup()" [disabled]="busy() || !shareGroupID"
                    class="rounded-lg bg-slate-800 px-3 py-1.5 text-sm text-white disabled:opacity-50">Share with group</button>
                }
                <button i18n="@@files.create-public-link" type="button" (click)="createLink()" [disabled]="busy()"
                  class="rounded-lg border border-slate-300 px-3 py-1.5 text-sm text-slate-700 hover:bg-white disabled:opacity-50">Create public link</button>
              </div>
              </div>
            </div>
          }

          @if (displayFolders().length === 0 && displayFiles().length === 0 && !parentFolder(v)) {
            <p class="px-4 py-8 text-center text-sm text-slate-400">
              <span>@if (searchQuery()) { <span i18n="@@files.no-match-in-this-drive">No match in this drive.</span> } @else { <span i18n="@@files.this-folder-is-empty-upload">This folder is empty. Upload a file or create a folder.</span> }</span>
            </p>
          } @else if (viewMode() === 'list') {
            <div class="overflow-x-auto">
            <table #fileList class="w-full min-w-[36rem] table-fixed" [class.select-none]="dragging()"
              (click)="clearSelectionFromSurface($event)"
              (pointerdown)="startDragSelect($event)"
              (pointermove)="dragSelect($event)"
              (pointerup)="endDragSelect($event)"
              (pointercancel)="endDragSelect($event)">
              <thead class="border-b border-slate-100 bg-slate-50">
                <tr>
                  <th class="w-10 px-2 py-2 text-left text-xs font-semibold uppercase text-slate-500">
                    <span i18n="@@files.select" class="sr-only">Select</span>
                  </th>
                  <th class="px-4 py-2 text-left text-xs font-semibold uppercase text-slate-500">
                    <button type="button" class="inline-flex items-center gap-1 hover:text-slate-800" (click)="setSort('name')">
                      <span i18n="@@files.name">Name</span><span class="text-[10px]">{{ sortIndicator('name') }}</span>
                    </button>
                  </th>
                  <th class="w-32 px-4 py-2 text-left text-xs font-semibold uppercase text-slate-500">
                    <button type="button" class="inline-flex items-center gap-1 hover:text-slate-800" (click)="setSort('type')">
                      <span i18n="@@files.type">Type</span><span class="text-[10px]">{{ sortIndicator('type') }}</span>
                    </button>
                  </th>
                  <th class="w-20 px-4 py-2 text-left text-xs font-semibold uppercase text-slate-500">
                    <button type="button" class="inline-flex items-center gap-1 hover:text-slate-800" (click)="setSort('size')">
                      <span i18n="@@files.size">Size</span><span class="text-[10px]">{{ sortIndicator('size') }}</span>
                    </button>
                  </th>
                  <th class="w-40 px-4 py-2 text-left text-xs font-semibold uppercase text-slate-500">
                    <button type="button" class="inline-flex items-center gap-1 hover:text-slate-800" (click)="setSort('modified')">
                      <span i18n="@@files.modified">Modified</span><span class="text-[10px]">{{ sortIndicator('modified') }}</span>
                    </button>
                  </th>
                  <th class="w-28 px-4 py-2 text-right text-xs font-semibold uppercase text-slate-500" i18n="@@files.actions">Actions</th>
                </tr>
              </thead>
              <tbody class="divide-y divide-slate-100">
                @if (parentFolder(v); as up) {
                  <tr class="cursor-pointer hover:bg-slate-50" (click)="open(up.id)" (dblclick)="open(up.id)">
                    <td class="px-2 py-2"></td>
                    <td class="px-4 py-2">
                      <span class="flex items-center gap-2 text-left text-sm font-medium text-slate-800">
                        <span aria-hidden="true">⬆️</span> ..
                      </span>
                    </td>
                    <td class="px-4 py-2 text-sm text-slate-500" i18n="@@files.upperLevel">Upper level</td>
                    <td class="px-4 py-2 text-sm text-slate-400">—</td>
                    <td class="px-4 py-2 text-sm text-slate-400">—</td>
                    <td class="px-4 py-2 text-sm text-slate-400">{{ up.name }}</td>
                  </tr>
                }
                @for (folder of displayFolders(); track folder.id) {
                  <tr class="cursor-pointer hover:bg-slate-50" [class.bg-brand-50]="isFolderSelected(folder.id)"
                    data-select-kind="folder" [attr.data-select-id]="folder.id"
                    (click)="clickFolder($event, folder)" (dblclick)="folderDoubleClick($event, folder)"
                    (contextmenu)="openContext($event, folder, undefined)">
                    <td class="px-2 py-2">
                      <input type="checkbox" [checked]="isFolderSelected(folder.id)" aria-label="Select {{ folder.name }}"
                        (click)="$event.stopPropagation()" (change)="toggleFolderSelection(folder)"
                        class="drive-select" />
                    </td>
                    <td class="px-4 py-2">
                      <span class="flex items-center gap-2 overflow-hidden text-left text-sm font-medium text-slate-800">
                        <span aria-hidden="true">📁</span>
                        <span class="min-w-0 flex-1 truncate" (mouseenter)="nameHover($event, folder.name)" (mouseleave)="nameLeave()">{{ folder.name }}</span>
                      </span>
                    </td>
                    <td i18n="@@files.folder" class="px-4 py-2 text-sm text-slate-500">Folder</td>
                    <td class="px-4 py-2 text-sm text-slate-400">—</td>
                    <td class="px-4 py-2 text-sm text-slate-500">{{ modifiedLabel(folder.updated_at) }}</td>
                    <td class="px-4 py-2 text-right text-sm">
                      <button i18n="@@files.actions" type="button" (click)="$event.stopPropagation(); openActionMenu($event, folder, undefined)"
                        class="inline-flex cursor-pointer items-center gap-1 whitespace-nowrap rounded-lg border border-slate-300 px-2 py-1 text-sm text-slate-600 hover:bg-slate-50">Actions <span aria-hidden="true">▾</span></button>
                    </td>
                  </tr>
                }
                @for (file of displayFiles(); track file.id) {
                  <tr class="cursor-pointer hover:bg-slate-50" [class.bg-brand-50]="isFileSelected(file.id)"
                    data-select-kind="file" [attr.data-select-id]="file.id"
                    (click)="clickFile($event, file)" (dblclick)="fileDoubleClick($event, file)"
                    (contextmenu)="openContext($event, undefined, file)">
                    <td class="px-2 py-2">
                      <input type="checkbox" [checked]="isFileSelected(file.id)" aria-label="Select {{ file.name }}"
                        (click)="$event.stopPropagation()" (change)="toggleFileSelection(file)"
                        class="drive-select" />
                    </td>
                    <td class="px-4 py-2">
                      <span class="flex items-center gap-2 overflow-hidden text-left text-sm text-slate-800">
                        <span aria-hidden="true">{{ fileIcon(file) }}</span>
                        <span class="min-w-0 flex-1 truncate" (mouseenter)="nameHover($event, file.name)" (mouseleave)="nameLeave()">{{ file.name }}</span>
                      </span>
                    </td>
                    <td class="px-4 py-2 text-sm text-slate-500">{{ fileTypeLabel(file) }}</td>
                    <td class="px-4 py-2 text-sm text-slate-500">{{ human(file.size) }}</td>
                    <td class="px-4 py-2 text-sm text-slate-500">{{ modifiedLabel(file.updated_at) }}</td>
                    <td class="px-4 py-2 text-right text-sm">
                      <button i18n="@@files.actions-2" type="button" (click)="$event.stopPropagation(); openActionMenu($event, undefined, file)"
                        class="inline-flex cursor-pointer items-center gap-1 whitespace-nowrap rounded-lg border border-slate-300 px-2 py-1 text-sm text-slate-600 hover:bg-slate-50">Actions <span aria-hidden="true">▾</span></button>
                    </td>
                  </tr>
                }
              </tbody>
            </table>
            </div>
          } @else {
            <div #fileGrid class="relative grid grid-cols-3 gap-2 p-3 sm:grid-cols-4 lg:grid-cols-6"
              [class.select-none]="dragging()"
              (click)="clearSelectionFromSurface($event)"
              (pointerdown)="startDragSelect($event)"
              (pointermove)="dragSelect($event)"
              (pointerup)="endDragSelect($event)"
              (pointercancel)="endDragSelect($event)">
              @if (parentFolder(v); as up) {
                <div role="button" tabindex="0" (click)="open(up.id)"
                  class="flex min-h-28 w-full cursor-pointer flex-col items-center justify-center gap-1 rounded-xl border border-slate-200 bg-white p-2 text-center hover:border-brand-300 hover:bg-brand-50/40">
                  <span class="text-2xl" aria-hidden="true">⬆️</span>
                  <span class="line-clamp-2 w-full max-w-full break-words text-sm font-medium leading-tight text-slate-800 [overflow-wrap:anywhere]">..</span>
                  <span i18n="@@files.upper-level" class="w-full max-w-full text-xs text-slate-500 [overflow-wrap:anywhere]">Upper level</span>
                </div>
              }
              @for (folder of displayFolders(); track folder.id) {
                <div role="button" tabindex="0" data-select-kind="folder" [attr.data-select-id]="folder.id"
                  [class.bg-brand-50]="isFolderSelected(folder.id)"
                  class="relative flex min-h-28 w-full cursor-pointer flex-col items-center justify-center gap-1 rounded-xl border border-slate-200 bg-white p-2 pt-7 text-center hover:border-brand-300 hover:bg-brand-50/40"
                  (click)="clickFolder($event, folder)" (dblclick)="folderDoubleClick($event, folder)"
                  (contextmenu)="openContext($event, folder, undefined)">
                  <input type="checkbox" [checked]="isFolderSelected(folder.id)" aria-label="Select {{ folder.name }}"
                    (click)="$event.stopPropagation()" (change)="toggleFolderSelection(folder)"
                    class="drive-select absolute right-2 top-2" />
                  <span class="text-2xl" aria-hidden="true">📁</span>
                  <span class="line-clamp-2 w-full max-w-full break-words text-sm font-medium leading-tight text-slate-800 [overflow-wrap:anywhere]" (mouseenter)="nameHover($event, folder.name)" (mouseleave)="nameLeave()">{{ folder.name }}</span>
                  <span class="w-full max-w-full text-xs text-slate-500 [overflow-wrap:anywhere]">Folder · {{ modifiedLabel(folder.updated_at) }}</span>
                </div>
              }
              @for (file of displayFiles(); track file.id) {
                <div role="button" tabindex="0" data-select-kind="file" [attr.data-select-id]="file.id"
                  [class.bg-brand-50]="isFileSelected(file.id)"
                  class="relative flex min-h-28 w-full cursor-pointer flex-col items-center justify-center gap-1 rounded-xl border border-slate-200 bg-white p-2 pt-7 text-center hover:border-brand-300 hover:bg-brand-50/40"
                  (click)="clickFile($event, file)" (dblclick)="fileDoubleClick($event, file)"
                  (contextmenu)="openContext($event, undefined, file)">
                  <input type="checkbox" [checked]="isFileSelected(file.id)" aria-label="Select {{ file.name }}"
                    (click)="$event.stopPropagation()" (change)="toggleFileSelection(file)"
                    class="drive-select absolute right-2 top-2" />
                  <span class="text-2xl" aria-hidden="true">{{ fileIcon(file) }}</span>
                  <span class="line-clamp-2 w-full max-w-full break-words text-sm font-medium leading-tight text-slate-800 [overflow-wrap:anywhere]" (mouseenter)="nameHover($event, file.name)" (mouseleave)="nameLeave()">{{ file.name }}</span>
                  <span class="w-full max-w-full text-xs text-slate-500 [overflow-wrap:anywhere]">{{ human(file.size) }} · {{ modifiedLabel(file.updated_at) }}</span>
                </div>
              }
            </div>
          }

          @if (nameTooltip(); as tip) {
            <div class="pointer-events-none fixed z-50 max-w-80 break-words rounded-lg bg-slate-900 px-3 py-2 text-xs text-white shadow-lg"
              [style.left.px]="tip.x" [style.top.px]="tip.y">{{ tip.text }}</div>
          }
          @if (dragRect(); as r) {
            <div class="pointer-events-none fixed z-50 rounded border border-brand-500 bg-brand-500/10"
              [style.left.px]="r.x" [style.top.px]="r.y" [style.width.px]="r.w" [style.height.px]="r.h"></div>
          }
          @if (moreLoading()) {
            <p class="px-4 py-3 text-center text-xs text-slate-400" i18n="@@files.loadingMore">Loading more files…</p>
          } @else if (!searchQuery() && displayFiles().length < filesTotal()) {
            <p class="px-4 py-3 text-center text-xs text-slate-400">
              <span i18n="@@files.showingMore">Showing {{ displayFiles().length }} of {{ filesTotal() }} files. Scroll for more.</span>
            </p>
          }

          <div class="border-t border-slate-100 px-4 py-3">
            @if (v.quota; as q) {
              <div class="flex items-center justify-between gap-3 text-xs text-slate-500">
                <span i18n="@@files.quotaLabel">Storage shared with mail</span>
                <span>
                  {{ human(q.used_bytes) }} of {{ q.limit_bytes > 0 ? human(q.limit_bytes) : 'unlimited' }}
                  @if (q.limit_bytes > 0) { <span class="ml-1 font-medium text-slate-700">{{ quotaPercent(q) }}%</span> }
                </span>
              </div>
              @if (q.limit_bytes > 0) {
                <div class="mt-2 h-2.5 overflow-hidden rounded-full bg-slate-200 ring-1 ring-inset ring-slate-300/60">
                  <div class="h-full rounded-full transition-all" [class]="quotaClass(q)" [style.width.%]="quotaBarWidth(q)"></div>
                </div>
              }
            }
            <p class="mt-2 text-xs text-slate-500">
              <span i18n="@@files.webdavHint">WebDAV: connect with your account address and an application password at</span>
              <code class="rounded bg-slate-100 px-1">/webdav</code>.
            </p>
          </div>
        </section>
          }
        </div>
      </div>

      @if (contextMenu(); as menu) {
        <div class="fixed inset-0 z-40" (click)="closeContext()" (contextmenu)="closeContext()">
          <div class="fixed z-50 min-w-44 overflow-hidden rounded-lg border border-slate-200 bg-white py-1 shadow-xl"
            [style.left.px]="menu.x" [style.top.px]="menu.y" (click)="$event.stopPropagation()">
            @if (selectionCount() > 0) {
              <div class="border-b border-slate-100 px-3 py-1.5 text-xs font-semibold text-slate-500" i18n="@@files.selected">{{ selectionCount() }} selected</div>
              <button type="button" (click)="downloadSelectedZip(); closeContext()" class="block w-full px-3 py-1.5 text-left text-sm hover:bg-slate-50" i18n="@@files.downloadSelectedZip">Download selected as ZIP</button>
              <button type="button" (click)="deleteSelected(); closeContext()" class="block w-full px-3 py-1.5 text-left text-sm text-rose-700 hover:bg-rose-50" i18n="@@files.deleteSelected">Delete selected</button>
            }
            @if (menu.folder) {
              <button type="button" (click)="open(menu.folder.id); closeContext()" class="block w-full px-3 py-1.5 text-left text-sm hover:bg-slate-50" i18n="@@files.open">Open</button>
              @if (searchQuery() && menu.folder.parent_id) {
                <button type="button" (click)="openContainingFolder(menu.folder.parent_id)" class="block w-full px-3 py-1.5 text-left text-sm hover:bg-slate-50" i18n="@@files.openContainingFolder">Open containing folder</button>
              }
              <button type="button" (click)="zipFolder(menu.folder); closeContext()" class="block w-full px-3 py-1.5 text-left text-sm hover:bg-slate-50" i18n="@@files.downloadZip">Download as ZIP</button>
              <button type="button" (click)="toggleFavoriteFolder(menu.folder); closeContext()" class="block w-full px-3 py-1.5 text-left text-sm hover:bg-slate-50">
                @if (menu.folder.favorite) { <span i18n="@@files.remove-from-favorites">Remove from favorites</span> } @else { <span i18n="@@files.add-to-favorites">Add to favorites</span> }
              </button>
              <button type="button" (click)="shareFolder(menu.folder); closeContext()" class="block w-full px-3 py-1.5 text-left text-sm hover:bg-slate-50" i18n="@@files.share">Share</button>
              <button type="button" (click)="renameFolder(menu.folder); closeContext()" class="block w-full px-3 py-1.5 text-left text-sm hover:bg-slate-50" i18n="@@files.rename">Rename</button>
              <button type="button" (click)="deleteFolder(menu.folder); closeContext()" class="block w-full px-3 py-1.5 text-left text-sm text-rose-700 hover:bg-rose-50" i18n="@@files.delete">Delete</button>
            }
            @if (menu.file) {
              <button type="button" (click)="preview(menu.file); closeContext()" class="block w-full px-3 py-1.5 text-left text-sm hover:bg-slate-50" i18n="@@files.preview">Preview</button>
              <button i18n="@@files.download" type="button" (click)="download(menu.file); closeContext()" class="block w-full px-3 py-1.5 text-left text-sm hover:bg-slate-50">Download</button>
              @if (searchQuery()) {
                <button i18n="@@files.open-containing-folder" type="button" (click)="openContainingFolder(menu.file.folder_id)" class="block w-full px-3 py-1.5 text-left text-sm hover:bg-slate-50">Open containing folder</button>
              }
              <button type="button" (click)="showVersions(menu.file); closeContext()" class="block w-full px-3 py-1.5 text-left text-sm hover:bg-slate-50" i18n="@@files.versionHistory">Version history</button>
              <button type="button" (click)="toggleFavoriteFile(menu.file); closeContext()" class="block w-full px-3 py-1.5 text-left text-sm hover:bg-slate-50">
                @if (menu.file.favorite) { <span i18n="@@files.remove-from-favorites-2">Remove from favorites</span> } @else { <span i18n="@@files.add-to-favorites-2">Add to favorites</span> }
              </button>
              @if (menu.file.craft_app) {
                <button type="button" (click)="openCraft(menu.file); closeContext()" class="block w-full px-3 py-1.5 text-left text-sm hover:bg-slate-50">Open in {{ craftLabel(menu.file) }}</button>
                <button type="button" (click)="openCraftNewWindow(menu.file); closeContext()" class="block w-full px-3 py-1.5 text-left text-sm hover:bg-slate-50">Open in {{ craftLabel(menu.file) }} in new window</button>
              }
              @if (menu.file.gantt_file || menu.file.name.toLowerCase().endsWith('.lingantt')) {
                <button type="button" data-testid="open-gantt-file" (click)="openFile(menu.file); closeContext()" class="block w-full px-3 py-1.5 text-left text-sm hover:bg-slate-50">Open in Gantt Charts</button>
              }
              <button i18n="@@files.share" type="button" (click)="shareFolderFor(menu.file.folder_id); closeContext()" class="block w-full px-3 py-1.5 text-left text-sm hover:bg-slate-50">Share</button>
              <button i18n="@@files.rename" type="button" (click)="renameFile(menu.file); closeContext()" class="block w-full px-3 py-1.5 text-left text-sm hover:bg-slate-50">Rename</button>
              <button type="button" (click)="duplicateFile(menu.file); closeContext()" class="block w-full px-3 py-1.5 text-left text-sm hover:bg-slate-50" i18n="@@files.duplicate">Duplicate</button>
              <button i18n="@@files.delete" type="button" (click)="deleteFile(menu.file); closeContext()" class="block w-full px-3 py-1.5 text-left text-sm text-rose-700 hover:bg-rose-50">Delete</button>
            }
          </div>
        </div>
      }

      @if (previewFile(); as preview) {
        <div class="fixed inset-0 z-40 flex items-center justify-center bg-slate-900/40 p-4" (click)="previewFile.set(null)">
          <div class="max-h-[85vh] w-full max-w-4xl overflow-auto rounded-2xl bg-white p-4 shadow-xl" (click)="$event.stopPropagation()">
            <div class="mb-3 flex items-center justify-between gap-3">
              <h2 class="text-base font-semibold text-slate-900">{{ preview.file.name }}</h2>
              <div class="flex items-center gap-2">
                @if (preview.file.craft_app && preview.file.craft_available) {
                  <button type="button" (click)="openCraftFromPreview(preview.file)"
                    class="rounded-lg bg-brand-700 px-3 py-1.5 text-sm font-medium text-white hover:bg-brand-800">Open in {{ craftLabel(preview.file) }}</button>
                }
                <button i18n="@@files.close-2" type="button" (click)="previewFile.set(null)" class="rounded px-2 py-1 text-sm text-slate-500 hover:bg-slate-100">Close</button>
              </div>
            </div>
            @if (preview.kind === 'text') { <pre class="whitespace-pre-wrap rounded-lg bg-slate-50 p-3 text-sm text-slate-800">{{ preview.text }}</pre> }
            @else if (preview.kind === 'image') { <img [src]="preview.url" alt="{{ preview.file.name }}" class="mx-auto max-h-[70vh] object-contain" /> }
            @else if (preview.kind === 'video') { <app-video-player [src]="preview.url!" /> }
            @else if (preview.kind === 'pdf') { <iframe [src]="preview.trustedUrl" title="{{ preview.file.name }}" class="h-[70vh] w-full rounded-lg border border-slate-200"></iframe> }
            @else {
              <p class="text-sm text-slate-500">No inline preview for this file. Download it@if (preview.file.craft_app) {, or edit it in {{ craftLabel(preview.file) }} }.</p>
              @if (preview.file.craft_app && preview.file.craft_available) {
                <button type="button" (click)="openCraftFromPreview(preview.file)"
                  class="mt-3 rounded-lg bg-brand-700 px-3 py-1.5 text-sm font-medium text-white hover:bg-brand-800">Open in {{ craftLabel(preview.file) }}</button>
              }
            }
          </div>
        </div>
      }

      @if (versionsFile(); as vf) {
        <div class="fixed inset-0 z-50 flex items-center justify-center bg-slate-900/40 p-4" (click)="closeVersions()">
          <div class="max-h-[80vh] w-full max-w-2xl overflow-auto rounded-2xl bg-white p-4 shadow-xl" (click)="$event.stopPropagation()">
            <div class="mb-3 flex items-center justify-between gap-3">
              <div>
                <h2 class="text-base font-semibold text-slate-900" i18n="@@files.versionHistory">Version history</h2>
                <p class="mt-0.5 text-xs text-slate-500" i18n="@@files.versionDescription">{{ vf.name }} · only replaced copies are shown; the current file is always available.</p>
              </div>
              <button i18n="@@files.close-3" type="button" (click)="closeVersions()" class="rounded px-2 py-1 text-sm text-slate-500 hover:bg-slate-100">Close</button>
            </div>
            @if (versionsLoading()) {
              <p class="text-sm text-slate-500" i18n="@@files.loadingVersions">Loading versions…</p>
            } @else {
              <table class="w-full">
                <thead class="border-b border-slate-100 bg-slate-50">
                  <tr>
                    <th i18n="@@files.version" class="px-3 py-2 text-left text-xs font-semibold uppercase text-slate-500">Version</th>
                    <th i18n="@@files.saved" class="px-3 py-2 text-left text-xs font-semibold uppercase text-slate-500">Saved</th>
                    <th i18n="@@files.size" class="px-3 py-2 text-left text-xs font-semibold uppercase text-slate-500">Size</th>
                    <th i18n="@@files.actions-3" class="px-3 py-2 text-right text-xs font-semibold uppercase text-slate-500">Actions</th>
                  </tr>
                </thead>
                <tbody class="divide-y divide-slate-100">
                  <tr class="bg-emerald-50/40">
                    <td class="px-3 py-2 text-sm font-medium text-slate-800" i18n="@@files.current">Current</td>
                    <td class="px-3 py-2 text-sm text-slate-500">{{ modifiedLabel(vf.updated_at) }}</td>
                    <td class="px-3 py-2 text-sm text-slate-500">{{ human(vf.size) }}</td>
                    <td class="px-3 py-2 text-right text-sm">
                      <button type="button" (click)="download(vf)" class="rounded border border-slate-300 px-2 py-1 text-slate-700 hover:bg-slate-50" i18n="@@files.download">Download</button>
                    </td>
                  </tr>
                  @for (version of versions(); track version.id) {
                    <tr class="hover:bg-slate-50">
                      <td class="px-3 py-2 text-sm text-slate-700">#{{ version.id }}</td>
                      <td class="px-3 py-2 text-sm text-slate-500">{{ modifiedLabel(version.created_at) }}</td>
                      <td class="px-3 py-2 text-sm text-slate-500">{{ human(version.size) }}</td>
                      <td class="px-3 py-2 text-right text-sm">
                        <button i18n="@@files.download-2" type="button" (click)="downloadVersion(vf, version)" [disabled]="busy()" class="rounded border border-slate-300 px-2 py-1 text-slate-700 hover:bg-slate-50 disabled:opacity-50">Download</button>
                        <button type="button" (click)="restoreVersion(vf, version)" [disabled]="busy()" class="ml-1 rounded border border-brand-300 px-2 py-1 text-brand-700 hover:bg-brand-50 disabled:opacity-50" i18n="@@files.restore">Restore</button>
                      </td>
                    </tr>
                  } @empty {
                    <tr><td colspan="4" class="px-3 py-4 text-center text-sm text-slate-400" i18n="@@files.noVersions">No replaced versions yet. Saving a new copy of this file keeps the previous one here.</td></tr>
                  }
                </tbody>
              </table>
            }
          </div>
        </div>
      }

      @if (editor(); as ed) {
        <div class="fixed inset-0 z-50 flex flex-col bg-white">
          <header class="flex items-center justify-between gap-3 border-b border-slate-200 px-4 py-2">
            <div class="min-w-0">
              <p class="truncate text-sm font-semibold text-slate-900">{{ ed.file.name }}</p>
              <p class="text-xs text-slate-500">{{ craftName(ed.app) }} · {{ ed.dirty ? 'unsaved changes' : 'saved' }}</p>
            </div>
            <div class="flex items-center gap-2">
              <button i18n="@@files.open-in-new-window" type="button" (click)="openEditorNewWindow()" class="rounded-lg border border-slate-300 px-3 py-1.5 text-sm text-slate-700 hover:bg-slate-50">Open in new window</button>
              <button i18n="@@files.close-4" type="button" (click)="closeEditor()" class="rounded-lg bg-slate-800 px-3 py-1.5 text-sm text-white hover:bg-slate-900">Close</button>
            </div>
          </header>
          <!-- The craft apps are same-origin, trusted pages and talk to the host
               through the bridge, so they are not sandboxed. A sandbox with both
               allow-scripts and allow-same-origin is pointless anyway and only
               produces a browser warning. -->
          <div class="relative flex min-h-0 flex-1">
            <iframe
              #craftFrame
              [src]="ed.srcTrusted"
              title="{{ craftName(ed.app) }}"
              class="h-full w-full flex-1 border-0"
              allow="fullscreen; clipboard-read; clipboard-write"
            ></iframe>
            @if (ed.app !== 'solidcraft' && !ed.ready && !ed.failed) {
              <div class="craft-loading absolute inset-0 z-10 flex flex-col items-center justify-center gap-3 bg-white/95 px-4 text-center" role="status" aria-live="polite" data-testid="craft-loading">
                <p class="text-sm font-medium text-slate-700" i18n="@@craft.loading">Loading editor…</p>
                <p class="text-xs text-slate-500">{{ craftName(ed.app) }}</p>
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
          [suggestedName]="suggestConflictName(c.storedName)"
          (saveAs)="resolveConflictSaveAs($event)"
          (overwrite)="resolveConflictOverwrite()"
          (discard)="resolveConflictDiscard()"
        />
      }
      @if (craftDestination(); as dest) {
        <div class="fixed inset-0 z-[70] flex items-center justify-center bg-slate-900/40 p-4" role="dialog" aria-modal="true" data-testid="craft-save-dialog">
          <div class="w-full max-w-md rounded-2xl bg-white p-5 shadow-xl ring-1 ring-slate-200">
            <h2 class="text-base font-semibold text-slate-900">Where do you want to save?</h2>
            <p class="mt-1 text-xs text-slate-500">{{ craftName(dest.ed.app) }} · unsaved document</p>
            <label class="mt-4 block text-xs font-medium text-slate-600">File name
              <input type="text" [value]="destinationName()" (input)="destinationName.set($any($event.target).value)" class="mt-1 w-full rounded-lg border border-slate-300 px-3 py-2 text-sm" />
            </label>
            <label class="mt-3 block text-xs font-medium text-slate-600">Folder in Files
              <select [value]="destinationFolderId()" (change)="destinationFolderId.set(+$any($event.target).value)" class="mt-1 w-full rounded-lg border border-slate-300 bg-white px-3 py-2 text-sm">
                @for (folder of writableFolders(); track folder.id) {
                  <option [value]="folder.id">{{ folder.path }}</option>
                }
              </select>
            </label>
            <div class="mt-4 flex flex-wrap justify-end gap-2">
              <button type="button" (click)="cancelCraftDestination()" class="rounded-lg border border-slate-300 px-3 py-1.5 text-sm text-slate-700 hover:bg-slate-50">Cancel</button>
              <button type="button" data-testid="craft-save-pc" (click)="saveDestinationToPC()" [disabled]="busy()" class="rounded-lg border border-slate-300 px-3 py-1.5 text-sm font-medium text-slate-700 hover:bg-slate-50 disabled:opacity-50">Save to my PC</button>
              <button type="button" data-testid="craft-save-files" (click)="saveDestinationToFiles()" [disabled]="busy()" class="rounded-lg bg-brand-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-brand-700 disabled:opacity-50">Save to Files</button>
            </div>
          </div>
        </div>
      }
    </main>
  `,
  styles: [`
    .drive-select {
      appearance: none;
      width: 1.15rem;
      height: 1.15rem;
      flex: none;
      border: 1.5px solid #cbd5e1;
      border-radius: 0.4rem;
      background: #ffffff;
      cursor: pointer;
      transition: border-color 0.15s, background-color 0.15s, box-shadow 0.15s;
    }
    .drive-select:hover { border-color: #94a3b8; }
    .drive-select:focus {
      outline: none;
      box-shadow: 0 0 0 3px rgba(37, 99, 235, 0.18);
    }
    .drive-select:checked {
      border-color: #1d4ed8;
      background-color: #1d4ed8;
      background-image: url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 16 16'%3E%3Cpath fill='none' stroke='white' stroke-width='2' stroke-linecap='round' stroke-linejoin='round' d='M3.5 8.5l3 3 6-7'/%3E%3C/svg%3E");
      background-size: 72%;
      background-position: center;
      background-repeat: no-repeat;
    }
    :host-context([data-theme="dark"]) .drive-select {
      background-color: #1e293b;
      border-color: #475569;
    }
    :host-context([data-theme="dark"]) .drive-select:hover { border-color: #94a3b8; }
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
  `],
})
export class FilesComponent implements OnInit, AfterViewInit, OnDestroy {
  private readonly api = inject(FilesApi);
  private readonly aiApi = inject(AiApi);
  private readonly orgApi = inject(OrganizationApi);
  private readonly profileApi = inject(ProfileApi);
  private readonly contacts = inject(ContactsApi);
  private readonly auth = inject(AuthService);
  private readonly craftFrame = viewChild<ElementRef<HTMLIFrameElement>>('craftFrame');
  private readonly sanitizer = inject(DomSanitizer);
  private readonly router = inject(Router);
  private readonly route = inject(ActivatedRoute);

  protected readonly view = signal<DriveView | null>(null);
  protected readonly searchView = signal<DriveView | null>(null);
  protected readonly searchQuery = signal('');
  // The AI search toggle: by meaning instead of by words, with an optional
  // image — the same vector space answers a picture and the words on it. The
  // coverage says how much of the drive is indexed, and the image is the
  // picture the search asks about.
  protected readonly aiSearch = signal(false);
  protected readonly aiCoverage = signal<AiCoverage | null>(null);
  protected readonly aiImage = signal<File | null>(null);
  protected readonly aiImageLabel = $localize`:@@files.aiImage:With image`;
  private aiAvailable = false;
  protected readonly shares = signal<DriveShare[]>([]);
  protected readonly shareTarget = signal<DriveFolder | null>(null);
  protected readonly groups = signal<OrganizationGroup[]>([]);
  protected readonly loading = signal(true);
  protected readonly busy = signal(false);
  protected readonly error = signal('');
  protected readonly ok = signal('');
  protected readonly warnCraft = signal('');
  protected readonly shareOpen = signal(false);
  protected readonly previewFile = signal<FilePreview | null>(null);
  protected readonly editor = signal<CraftEditor | null>(null);
  protected readonly conflict = signal<ConflictSave | null>(null);
  protected readonly craftStandalone = signal(false);
  protected readonly craftDestination = signal<CraftDestination | null>(null);
  protected readonly writableFolders = signal<WritableFolder[]>([]);
  protected readonly destinationFolderId = signal(0);
  protected readonly destinationName = signal('');
  private pendingStandaloneApp: CraftApp | null = null;
  protected readonly contextMenu = signal<ContextMenu | null>(null);
  protected readonly viewMode = signal<'list' | 'grid'>('list');
  protected readonly filesTotal = signal(0);
  protected readonly moreLoading = signal(false);
  protected readonly selectedFiles = signal<number[]>([]);
  protected readonly selectedFolders = signal<number[]>([]);
  protected readonly trashMode = signal(false);
  protected readonly trash = signal<DriveTrash | null>(null);
  protected readonly versionsFile = signal<DriveFile | null>(null);
  protected readonly versions = signal<DriveVersion[]>([]);
  protected readonly versionsLoading = signal(false);
  protected readonly dragRect = signal<{ x: number; y: number; w: number; h: number } | null>(null);
  protected readonly dragging = signal(false);
  protected readonly clickSelects = signal(false);
  private readonly fileGrid = viewChild<ElementRef<HTMLDivElement>>('fileGrid');
  private readonly fileList = viewChild<ElementRef<HTMLTableElement>>('fileList');
  private loadOffset = 0;
  private dragStart: { x: number; y: number } | null = null;
  private dragMoved = false;
  private ignoreClickUntil = 0;
  // selectionAnchor is the item Shift-click extends from. It follows the last
  // deliberate single selection, not whatever the rectangle happened to touch.
  private selectionAnchor: { kind: 'folder' | 'file'; id: number } | null = null;
  // solidcraftPathReady marks that the opened design has been given a save
  // path, so its own Save button writes somewhere we can capture. The first
  // download after that setup is the setup's own save and is suppressed.
  private solidPathReady = false;
  private suppressSolidDownload = false;
  // nameTooltip is the delayed hover tooltip for a truncated file or folder
  // name; the timer keeps a short hover from flashing it.
  protected readonly nameTooltip = signal<{ x: number; y: number; text: string } | null>(null);
  private nameTooltipTimer: ReturnType<typeof setTimeout> | null = null;
  protected readonly dropActive = signal(false);
  protected readonly dropBusy = signal(false);
  protected readonly dropProgress = signal(0);
  protected readonly dropTotal = signal(0);
  protected readonly newMenu = signal(false);
  protected readonly craftMenu: Array<{ app: CraftApp; label: string; icon: string }> = Object.entries(CRAFT_DOCUMENTS).map(
    ([app, spec]) => ({ app: app as CraftApp, label: spec.label, icon: spec.icon }),
  );

  protected searchText = '';
  private searchTimer: ReturnType<typeof setTimeout> | null = null;
  private autosaveTimer: ReturnType<typeof setInterval> | null = null;
  private refreshWatchTimer: ReturnType<typeof setInterval> | null = null;
  private solidSaveTimer: ReturnType<typeof setInterval> | null = null;

  private routeSub?: Subscription;
  // -1 forces the first query-param emission to load the route folder.
  private currentFolderID = -1;

  protected sharePeople = signal<SharePerson[]>([]);
  protected shareDraft = '';
  protected shareSuggestions = signal<Suggestion[]>([]);
  private shareSearchTimer: ReturnType<typeof setTimeout> | null = null;
  protected readonly sortKey = signal<SortKey>('name');
  protected readonly sortDir = signal<'asc' | 'desc'>('asc');
  protected readonly okEditFile = signal<DriveFile | null>(null);
  protected shareLevel: 'read' | 'write' = 'read';
  protected shareGroupID = 0;

  async ngOnInit(): Promise<void> {
    const standaloneApp = this.route.snapshot.paramMap.get('app');
    if (standaloneApp && standaloneApp in CRAFT_DOCUMENTS) {
      this.pendingStandaloneApp = standaloneApp as CraftApp;
      this.craftStandalone.set(true);
    }
    // The folder is in the URL (?folder=ID), so reload, back/forward and a
    // shared link all land on the same folder. The subscription is the only
    // loader, which avoids loading twice on the first emission.
    this.routeSub = this.route.queryParamMap.subscribe((params) => {
      const folderID = Number(params.get('folder') ?? 0);
      if (folderID === this.currentFolderID) return;
      this.currentFolderID = folderID;
      void this.applyFolder(folderID);
    });
    void this.orgApi
      .groups()
      .then((res) => this.groups.set(res.groups ?? []))
      .catch(() => undefined);
    void this.loadDrivePreference();
    // The AI search toggle offers itself only when the server can answer it.
    void this.aiApi
      .status()
      .then((s) => {
        this.aiAvailable = s.search?.available === true;
      })
      .catch(() => {
        this.aiAvailable = false;
      });
    window.addEventListener('message', this.onEditorMessage);
  }

  ngAfterViewInit(): void {
    // A large folder loads in pages of 200; the window scroll position asks
    // for the next page before the user reaches the bottom.
    window.addEventListener('scroll', this.onWindowScroll, { passive: true });
  }

  ngOnDestroy(): void {
    window.removeEventListener('message', this.onEditorMessage);
    this.routeSub?.unsubscribe();
    this.stopAutosave();
    window.removeEventListener('scroll', this.onWindowScroll);
    if (this.nameTooltipTimer) clearTimeout(this.nameTooltipTimer);
    if (this.searchTimer) clearTimeout(this.searchTimer);
  }

  private async applyFolder(folderID: number): Promise<void> {
    this.clearSelection();
    this.trashMode.set(false);
    if (folderID > 0) {
      await this.run(() => this.api.browse(folderID));
      return;
    }
    await this.loadHome();
  }

  protected async loadHome(): Promise<void> {
    await this.run(() => this.api.home(0, 200));
  }

  private async run(load: () => Promise<DriveView>): Promise<void> {
    this.loading.set(true);
    this.error.set('');
    try {
      const loaded = await load();
      this.loadOffset = loaded.files?.length ?? 0;
      this.filesTotal.set(loaded.files_total ?? this.loadOffset);
      this.view.set(loaded);
      // The server already ordered the page; load the saved sort so the list
      // headers can mark the active column.
      void this.loadSortPref(loaded.folder.id);
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.loading.set(false);
      if (this.pendingStandaloneApp) {
        const app = this.pendingStandaloneApp;
        this.pendingStandaloneApp = null;
        void this.openStandaloneCraft(app);
      }
    }
  }

  // openStandaloneCraft opens a blank document from the Apps page. The user
  // is asked where to save when the editor first saves: into Files or to
  // their own computer.
  private async openStandaloneCraft(app: CraftApp): Promise<void> {
    const spec = CRAFT_DOCUMENTS[app];
    this.busy.set(true);
    this.error.set('');
    try {
      const backend = app === 'marktext' ? 'webgl2' : await this.gpuBackend();
      if (backend === 'none') {
        this.error.set(`${spec.label} needs WebGL2 or WebGPU, but this browser refused both.`);
        return;
      }
      const availability = await this.api.craftAvailable(app);
      if (!availability.available) {
        this.error.set(`${spec.label} is not installed. Install the optional linchange-craft package first.`);
        return;
      }
      try {
        const folders = await this.api.writableFolders();
        this.writableFolders.set(folders.folders ?? []);
        const preferred = this.view()?.folder.id ?? this.writableFolders()[0]?.id ?? 0;
        this.destinationFolderId.set(this.writableFolders().some((f) => f.id === preferred)
          ? preferred : (this.writableFolders()[0]?.id ?? 0));
      } catch {
        this.writableFolders.set([]);
      }
      await this.applyCraftSettings(app);
      let initialBytes: ArrayBuffer | undefined;
      let fresh = true;
      if (spec.template) {
        const template = await this.api.template(spec.template);
        initialBytes = await template.arrayBuffer();
        fresh = false;
      }
      const now = new Date().toISOString();
      const file: DriveFile = {
        id: 0,
        folder_id: this.destinationFolderId() || this.view()?.folder.id || 0,
        name: spec.defaultName,
        mime: spec.mime,
        size: 0,
        created_at: now,
        updated_at: now,
        download_url: '',
        craft_app: app,
        craft_url: availability.url,
        craft_available: true,
        sha256: '',
      };
      let src: string;
      if (app === 'solidcraft') {
        src = await this.solidCraftURL(file, true);
      } else {
        src = this.craftEditorURL(file, 'parent', backend);
      }
      this.editor.set({
        file,
        app,
        src,
        srcTrusted: this.sanitizer.bypassSecurityTrustResourceUrl(src),
        dirty: false,
        ready: false,
        fresh,
        initialBytes,
      });
      if (app === 'solidcraft') {
        this.solidPathReady = false;
        this.suppressSolidDownload = false;
        window.setTimeout(() => this.installSolidBridge(), 800);
      }
      this.startAutosave();
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  protected async goApps(): Promise<void> {
    await this.router.navigateByUrl('/apps');
  }

  protected async refresh(): Promise<void> {
    const current = this.searchQuery() ? this.searchView() : this.view();
    if (!current) {
      await this.loadHome();
      return;
    }
    if (this.searchQuery()) {
      await this.search(this.searchQuery());
      return;
    }
    await this.run(() => this.api.browsePage(current.folder.id, 0, 200));
  }

  // loadSortPref marks the column the folder was last sorted by; the ordering
  // itself is applied server-side when the folder is listed.
  private async loadSortPref(folderID: number): Promise<void> {
    try {
      const res = await this.api.getSort(folderID);
      if (res.key === 'name' || res.key === 'type' || res.key === 'size' || res.key === 'modified') {
        this.sortKey.set(res.key);
        this.sortDir.set(res.dir === 'desc' ? 'desc' : 'asc');
      } else {
        this.sortKey.set('name');
        this.sortDir.set('asc');
      }
    } catch {
      // a failed preference read leaves the current indicator in place
    }
  }

  // setSort changes the folder's sort: it is saved for this account+folder and
  // the folder is re-listed ordered by it.
  protected setSort(key: SortKey): void {
    const dir = this.sortKey() === key && this.sortDir() === 'asc' ? 'desc' : 'asc';
    this.sortKey.set(key);
    this.sortDir.set(dir);
    const folderID = this.view()?.folder?.id;
    if (folderID) {
      void this.api.setSort(folderID, key, dir).then(() => this.refresh());
    }
  }

  protected sortIndicator(key: SortKey): string {
    if (this.sortKey() !== key) return '';
    return this.sortDir() === 'asc' ? '▲' : '▼';
  }

  // setOk shows the green notification; passing a file adds an Edit button that
  // opens it, so a freshly created file can be edited straight from the toast.
  private setOk(message: string, file?: DriveFile): void {
    this.ok.set(message);
    this.okEditFile.set(file ?? null);
  }

  protected editNotedFile(): void {
    const file = this.okEditFile();
    if (file) this.openFile(file);
  }

  // open navigates rather than loading directly: the URL becomes the folder
  // and the query subscription performs the load. The root has no query so
  // /files stays the clean home address.
  protected async open(folderID: number): Promise<void> {
    this.shareOpen.set(false);
    const rootID = this.view()?.breadcrumb?.[0]?.id;
    if (rootID === folderID) {
      await this.router.navigate(['/files']);
      return;
    }
    await this.router.navigate(['/files'], { queryParams: { folder: folderID } });
  }

  protected async goHome(): Promise<void> {
    await this.router.navigate(['/files']);
  }

  // --- search ---------------------------------------------------------------

  protected onSearchInput(value: string): void {
    this.searchText = value;
    const q = value.trim();
    if (this.searchTimer) clearTimeout(this.searchTimer);
    if (!q) {
      this.clearSearch();
      return;
    }
    this.searchTimer = setTimeout(() => void this.search(q), 250);
  }

  private async search(q: string): Promise<void> {
    this.loading.set(true);
    this.error.set('');
    try {
      // With the toggle on, the search asks for the semantic one: an image
      // when one was chosen, the words by meaning otherwise. The endpoint
      // answers with the word search when the index is not there.
      const res = this.aiSearch()
        ? this.aiImage()
          ? await this.api.searchAI(q, this.aiImage()!)
          : await this.api.search(q, true)
        : await this.api.search(q);
      this.searchQuery.set(q);
      this.searchView.set(res);
      this.aiCoverage.set(this.aiSearch() ? (res.ai_coverage ?? null) : null);
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.loading.set(false);
    }
  }

  // toggleAI flips the by-meaning toggle and re-runs the search when one is
  // on: the same words, answered a different way.
  protected toggleAI(): void {
    this.aiSearch.update((v) => !v);
    this.aiCoverage.set(null);
    const q = this.searchQuery();
    if (q) void this.search(q);
  }

  // onAIImage takes the picture the search asks about: chosen while a search
  // is on, it runs the search again with the image; chosen before, it waits
  // for the search.
  protected onAIImage(event: Event): void {
    const input = event.target as HTMLInputElement | null;
    const file = input?.files?.[0] ?? null;
    this.aiImage.set(file);
    if (input) input.value = '';
    const q = this.searchQuery();
    if (file && this.aiSearch() && q) void this.search(q);
  }

  // clearAIImage drops the picture the search asks about.
  protected clearAIImage(): void {
    this.aiImage.set(null);
    const q = this.searchQuery();
    if (this.aiSearch() && q) void this.search(q);
  }

  // coverageNote warns when the index holds less than everything: a search
  // over an incomplete index can only return what it holds.
  protected coverageNote(cov: AiCoverage): string {
    const pct = cov.total > 0 ? Math.round((cov.indexed / cov.total) * 100) : 0;
    return $localize`:@@files.aiCoverageNote:Only ${pct}% of your files are indexed — results may be incomplete.`;
  }

  protected clearSearch(): void {
    this.searchText = '';
    this.searchQuery.set('');
    this.searchView.set(null);
    this.aiCoverage.set(null);
    if (this.searchTimer) {
      clearTimeout(this.searchTimer);
      this.searchTimer = null;
    }
    if (this.route.snapshot.queryParamMap.has('folder')) {
      void this.router.navigate(['/files']);
      return;
    }
    void this.loadHome();
  }

  protected displayFolders(): DriveFolder[] {
    return this.searchQuery() ? (this.searchView()?.folders ?? []) : (this.view()?.folders ?? []);
  }

  protected displayFiles(): DriveFile[] {
    return this.searchQuery() ? (this.searchView()?.files ?? []) : (this.view()?.files ?? []);
  }

  // --- quota ----------------------------------------------------------------

  protected quotaPercent(q: { used_bytes: number; limit_bytes: number }): number {
    if (q.limit_bytes <= 0) return 0;
    return Math.min(100, Math.round((q.used_bytes / q.limit_bytes) * 100));
  }

  // quotaBarWidth keeps a used quota visible even when it is only a tiny
  // share of a large limit: a 0% bar looked like no quota at all.
  protected quotaBarWidth(q: { used_bytes: number; limit_bytes: number }): number {
    if (q.used_bytes <= 0 || q.limit_bytes <= 0) return 0;
    return Math.max(3, this.quotaPercent(q));
  }

  protected parentCrumbs(crumbs: DriveFolder[]): DriveFolder[] {
    // The breadcrumb includes the folder being shown; it is the trailing label.
    return crumbs.slice(0, -1);
  }

  // parentFolder is the "Upper level" row in the list: the folder above this
  // one. It is hidden in search and on a tree shared from another drive, where
  // the parent is not necessarily reachable.
  protected parentFolder(v: DriveView): DriveFolder | null {
    if (this.searchQuery() || v.breadcrumb.length < 2) return null;
    if ((this.auth.user() ?? '').toLowerCase() !== v.owner.toLowerCase()) return null;
    return v.breadcrumb[v.breadcrumb.length - 2] ?? null;
  }

  protected quotaClass(q: { used_bytes: number; limit_bytes: number }): string {
    const pct = this.quotaPercent(q);
    if (pct >= 90) return 'bg-rose-600';
    if (pct >= 70) return 'bg-amber-500';
    return 'bg-brand-600';
  }

  // --- folder/file operations ------------------------------------------------

  // createCraft creates an empty drive file with the craft app's extension
  // and opens the app on its start screen. The first Save writes the real
  // document back into that file.
  protected async createCraft(app: CraftApp): Promise<void> {
    const current = this.view();
    if (!current) return;
    const spec = CRAFT_DOCUMENTS[app];
    const name = window.prompt(`New ${spec.label} name`, spec.defaultName);
    if (!name?.trim()) return;
    this.busy.set(true);
    this.error.set('');
    try {
      const backend = app === 'marktext' ? 'webgl2' : await this.gpuBackend();
      if (backend === 'none') {
        this.error.set(
          `${spec.label} needs WebGL2 or WebGPU, but this browser refused both. Enable hardware acceleration (or try a browser with WebGL2) first.`,
        );
        return;
      }
      const availability = await this.api.craftAvailable(app);
      if (!availability.available) {
        this.error.set(
          `${spec.label} is not installed. Install the optional linchange-craft package first.`,
        );
        return;
      }
      if (spec.template) {
        // A valid blank document ships with linchange; the app opens it as a
        // real file, so its first Save keeps the name the user chose.
        const blob = await this.api.template(spec.template);
        const file = new File([blob], name.trim(), { type: spec.mime });
        const created = await this.api.upload(current.folder.id, file);
        await this.refresh();
        this.setOk(`“${created.name}” created.`, created);
        return;
      }
      // No placeholder file: the document only reaches the drive when the
      // craft app saves valid bytes. id 0 marks this unsaved document.
      const now = new Date().toISOString();
      const file: DriveFile = {
        id: 0,
        folder_id: current.folder.id,
        name: name.trim(),
        mime: spec.mime,
        size: 0,
        created_at: now,
        updated_at: now,
        download_url: '',
        craft_app: app,
        craft_url: availability.url,
        craft_available: true,
        sha256: '',
      };
      await this.openCraft(file, true);
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  protected async createFolder(): Promise<void> {
    const current = this.view();
    if (!current) return;
    const name = window.prompt('Folder name', 'New folder');
    if (!name?.trim()) return;
    this.busy.set(true);
    this.error.set('');
    try {
      await this.api.createFolder(current.folder.id, name.trim());
      this.setOk(`Folder “${name.trim()}” created.`);
      await this.refresh();
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  protected async upload(event: Event): Promise<void> {
    const current = this.view();
    const input = event.target as HTMLInputElement;
    const file = input.files?.[0];
    input.value = '';
    if (!current || !file) return;
    this.busy.set(true);
    this.error.set('');
    this.setOk('');
    try {
      const created = await this.api.upload(current.folder.id, file);
      this.setOk(`“${file.name}” uploaded.`, created);
      await this.refresh();
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  // --- drag and drop --------------------------------------------------------

  protected onDragOver(event: DragEvent): void {
    if (!this.currentFolderWritable()) return;
    const types = event.dataTransfer?.types;
    if (!types || !Array.from(types).includes('Files')) return;
    event.preventDefault();
    this.dropActive.set(true);
  }

  protected onDragLeave(event: DragEvent): void {
    event.preventDefault();
    this.dropActive.set(false);
  }

  protected async onDrop(event: DragEvent): Promise<void> {
    event.preventDefault();
    this.dropActive.set(false);
    const current = this.view();
    const transfer = event.dataTransfer;
    if (!current || !transfer) return;
    if (current.level !== 'write') {
      this.error.set('This folder is read-only; you cannot upload here.');
      return;
    }
    const roots: DroppedNode[] = [];
    // DataTransfer entries and files are only readable while the drop event is
    // dispatching, so collect every entry/file synchronously first and resolve
    // them to nodes afterwards. Awaiting inside the collection loop would leave
    // every item after the first reporting no entry, uploading a single file.
    const pending: Array<FileSystemEntry | File> = [];
    const items = Array.from(transfer.items).filter((item) => item.kind === 'file');
    if (items.length > 0) {
      for (const item of items) {
        const withEntry = item as DataTransferItem & {
          webkitGetAsEntry?: () => FileSystemEntry | null;
        };
        const entry = withEntry.webkitGetAsEntry?.();
        if (entry) {
          pending.push(entry);
        } else {
          const file = item.getAsFile();
          if (file) pending.push(file);
        }
      }
    } else {
      for (const file of Array.from(transfer.files)) pending.push(file);
    }
    for (const item of pending) {
      if (item instanceof File) {
        roots.push({ name: item.name, file: item });
      } else {
        const node = await this.readDropEntry(item);
        if (node) roots.push(node);
      }
    }
    if (roots.length === 0) return;

    const total = this.countDropFiles(roots);
    this.error.set('');
    this.setOk('');
    this.busy.set(true);
    this.dropBusy.set(true);
    this.dropProgress.set(0);
    this.dropTotal.set(total);
    try {
      for (const node of roots) {
        await this.uploadDropNode(node, current.folder.id);
      }
      this.setOk(`Uploaded ${total} file${total === 1 ? '' : 's'} and their folders to “${current.folder.name}”.`);
      await this.refresh();
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
      this.dropBusy.set(false);
    }
  }

  private currentFolderWritable(): boolean {
    return this.view()?.level === 'write';
  }

  private async readDropEntry(entry: FileSystemEntry): Promise<DroppedNode | null> {
    if (entry.isFile) {
      const fileEntry = entry as FileSystemFileEntry;
      return new Promise((resolve) => {
        fileEntry.file(
          (file) => resolve({ name: file.name || entry.name, file }),
          () => resolve(null),
        );
      });
    }
    if (entry.isDirectory) {
      const dir = entry as FileSystemDirectoryEntry;
      const children: DroppedNode[] = [];
      const reader = dir.createReader();
      const readBatch = () =>
        new Promise<FileSystemEntry[]>((resolve, reject) => reader.readEntries(resolve, reject));
      for (;;) {
        const batch = await readBatch();
        if (batch.length === 0) break;
        for (const child of batch) {
          const node = await this.readDropEntry(child);
          if (node) children.push(node);
        }
      }
      return { name: entry.name, children };
    }
    return null;
  }

  private countDropFiles(nodes: DroppedNode[]): number {
    return nodes.reduce(
      (count, node) => count + (node.file ? 1 : this.countDropFiles(node.children ?? [])),
      0,
    );
  }

  private async uploadDropNode(node: DroppedNode, parentID: number): Promise<void> {
    if (node.file) {
      await this.api.upload(parentID, node.file);
      this.dropProgress.update((n) => n + 1);
      return;
    }
    if (!node.children) return;
    const folderID = await this.ensureDropFolder(parentID, node.name);
    for (const child of node.children) {
      await this.uploadDropNode(child, folderID);
    }
  }

  // ensureDropFolder reuses a folder of that name already in the target
  // instead of failing the whole drop on a duplicate.
  private async ensureDropFolder(parentID: number, name: string): Promise<number> {
    try {
      const folder = await this.api.createFolder(parentID, name);
      return folder.id;
    } catch (err) {
      const parent = await this.api.browse(parentID);
      const existing = parent.folders.find(
        (folder) => folder.name.toLowerCase() === name.toLowerCase(),
      );
      if (existing) return existing.id;
      throw err;
    }
  }

  protected human(size: number): string {
    if (size < 1024) return `${size} B`;
    if (size < 1 << 20) return `${(size / 1024).toFixed(1)} KiB`;
    if (size < 1 << 30) return `${(size / (1 << 20)).toFixed(1)} MiB`;
    return `${(size / (1 << 30)).toFixed(2)} GiB`;
  }

  // fileTypeLabel names a file the way a person says it, instead of showing
  // the raw MIME value. Extensions win over the MIME header because a .docx
  // saved with a generic content type is still a Word document.
  protected fileTypeLabel(file: DriveFile): string {
    const name = file.name.toLowerCase();
    const dot = name.lastIndexOf('.');
    const extension = dot >= 0 ? name.slice(dot + 1) : '';
    const byExtension = FILE_TYPES[extension];
    if (byExtension) return byExtension;

    const mime = file.mime.toLowerCase().split(';')[0].trim();
    const byMime = MIME_TYPES[mime];
    if (byMime) return byMime;
    if (mime.startsWith('image/')) return `${mime.slice(6).toUpperCase()} image`;
    if (mime.startsWith('audio/')) return 'Audio';
    if (mime.startsWith('video/')) return 'Video';
    if (mime.startsWith('text/')) return 'Text document';
    return 'File';
  }

  protected fileIcon(file: DriveFile): string {
    if (file.gantt_file || file.name.toLowerCase().endsWith('.lingantt')) return '📅';
    if (file.craft_app) return craftAppIcon(file.craft_app);
    if (file.mime.startsWith('image/')) return '🖼️';
    if (file.mime.startsWith('video/')) return '🎬';
    if (file.mime.includes('pdf')) return '📕';
    return '📄';
  }

  protected craftLabel(file: DriveFile): string {
    return this.craftName(file.craft_app);
  }

  protected craftName(app?: string): string {
    switch (app) {
      case 'wordcraft': return 'WordCraft';
      case 'gridcraft': return 'GridCraft';
      case 'cadcraft': return 'CADCraft';
      case 'deckcraft': return 'DeckCraft';
      case 'pdfcraft': return 'PdfCraft';
      case 'photocraft': return 'PhotoCraft';
      case 'vectorcraft': return 'VectorCraft';
      case 'filmcraft': return 'FilmCraft';
      case 'lightcraft': return 'LightCraft';
      case 'effectcraft': return 'EffectCraft';
      case 'designcraft': return 'DesignCraft';
      case 'figcraft': return 'FigCraft';
      case 'texturecraft': return 'TextureCraft';
      case 'materialcraft': return 'MaterialCraft';
      case 'soundcraft': return 'SoundCraft';
      case 'craft-anything': return 'Craft Anything';
      case 'solidcraft': return 'SolidCraft';
      case 'scadcraft': return 'SCADCraft';
      case 'mathcraft': return 'MathCraft';
      case 'electcraft': return 'ElectCraft';
      case 'latexcraft': return 'LaTeXCraft';
      case 'fieldcraft': return 'FieldCraft';
      case 'camcraft': return 'CamCraft';
      case 'layoutcraft': return 'LayoutCraft';
      case 'openpcb': return 'OpenPCB';
      case 'marktext': return 'MarkText';
      case 'blender': return 'Blender';
    }
    return 'Craft';
  }

  // openFile previews videos, photos and PDFs inline in the browser by default;
  // their craft editors stay one explicit right-click ("Open in …") away. Every
  // other craft document opens in its editor when the optional package is
  // installed, and everything else falls back to the inline preview.
  protected openFile(file: DriveFile): void {
    if (file.gantt_file || file.name.toLowerCase().endsWith('.lingantt')) {
      void this.router.navigate(['/apps/gantt/file', file.id]);
      return;
    }
    const kind = previewKind(file);
    if (kind === 'image' || kind === 'video' || kind === 'pdf') {
      void this.preview(file);
      return;
    }
    if (file.craft_app && file.craft_available) {
      this.openCraft(file);
      return;
    }
    void this.preview(file);
  }

  protected openCraftFromPreview(file: DriveFile): void {
    this.previewFile.set(null);
    this.openCraft(file);
  }

  protected async download(file: DriveFile): Promise<void> {
    this.error.set('');
    try {
      const blob = await this.api.download(file.id);
      this.saveBlob(blob, file.name);
    } catch (err) {
      this.error.set(errorMessage(err));
    }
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

  protected async zipFolder(folder: DriveFolder): Promise<void> {
    this.busy.set(true);
    this.error.set('');
    this.setOk('');
    try {
      const blob = await this.api.folderZip(folder.id);
      this.saveBlob(blob, `${folder.name}.zip`);
      this.setOk(`“${folder.name}.zip” downloaded.`);
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  protected async preview(file: DriveFile): Promise<void> {
    this.error.set('');
    try {
      const kind = previewKind(file);
      if (kind === 'video') {
        // Stream from a short-lived capability URL so the player buffers and seeks
        // on demand instead of waiting for the whole file to download first.
        const { url } = await this.api.streamLink(file.id);
        this.previewFile.set({ file, kind, url });
        return;
      }
      const blob = await this.api.download(file.id);
      const url = URL.createObjectURL(blob);
      if (kind === 'text') {
        this.previewFile.set({ file, kind, text: await blob.text() });
        return;
      }
      this.previewFile.set({
        file,
        kind,
        url,
        trustedUrl: kind === 'pdf' ? this.sanitizer.bypassSecurityTrustResourceUrl(url) : undefined,
      });
    } catch (err) {
      this.error.set(errorMessage(err));
    }
  }

  // --- craft editors --------------------------------------------------------

  // solidCraftURL is SolidCraft's own opening contract: it has no postMessage
  // host bridge, but it fetches `?open=<same-origin URL>` itself. A fresh
  // document starts on its normal page.
  private async solidCraftURL(file: DriveFile, fresh: boolean): Promise<string> {
    const params = new URLSearchParams();
    params.set('webgl', '1');
    if (!fresh) {
      const link = await this.api.craftLink(file.id);
      params.set('open', link.url);
      // The full app keeps File › Save available; its edits download locally.
      // The embed=editor mode has no save UI in SolidCraft's web build.
    }
    const separator = file.craft_url?.includes('?') ? '&' : '?';
    return `${file.craft_url}${separator}${params.toString()}`;
  }

  // craftEditorURL builds the craft app address. StoryTold builds take `?webgl=1`
  // to use WebGL2 instead of the experimental WebGPU backend. SolidCraft is
  // handled separately above.
  private craftEditorURL(file: DriveFile, hostMode: 'parent' | 'window', backend: 'webgl2' | 'webgpu'): string {
    const params = new URLSearchParams();
    if (hostMode === 'parent') params.set('host', 'parent');
    // OpenPCB's sidecar runs on its own origin: name the hosting origin so its
    // bridge accepts the parent window (the other craft apps are same-origin).
    if (file.craft_app === 'openpcb') params.set('hostOrigin', window.location.origin);
    // URLSearchParams encodes the value once; encoding it here as well would
    // store the escaped form as the author name in the craft app.
    params.set('author', this.auth.user() ?? '');
    // MarkText (Muya) is a DOM editor and has no WebGL/WebGPU backend; Blender
    // selects WebGPU on its own and ignores the StoryTold webgl flag.
    if (backend === 'webgl2' && file.craft_app !== 'solidcraft' &&
        file.craft_app !== 'marktext' && file.craft_app !== 'blender') {
      params.set('webgl', '1');
    }
    const separator = file.craft_url?.includes('?') ? '&' : '?';
    return `${file.craft_url}${separator}${params.toString()}`;
  }

  // gpuBackend reports which surface backend the craft WASM apps can use.
  // WebGL2 is the stable choice; WebGPU is only taken when it has a real
  // adapter, because a browser can expose navigator.gpu and still fail to
  // create a surface (the craft app then falls back to GL on a canvas that is
  // already in use).
  private async gpuBackend(): Promise<'webgl2' | 'webgpu' | 'none'> {
    try {
      if (document.createElement('canvas').getContext('webgl2')) return 'webgl2';
    } catch {
      // denied or disabled: no WebGL2
    }
    const gpu = (navigator as unknown as { gpu?: { requestAdapter?: () => Promise<unknown> } }).gpu;
    if (gpu?.requestAdapter) {
      try {
        if (await gpu.requestAdapter()) return 'webgpu';
      } catch {
        // no adapter
      }
    }
    return 'none';
  }

  protected async openCraft(file: DriveFile, fresh = false): Promise<void> {
    if (!file.craft_app) return;
    if (!file.craft_url || !file.craft_available) {
      this.error.set(
        `${this.craftName(file.craft_app)} is not installed. Install the optional linchange-craft package to edit this file.`,
      );
      return;
    }
    const backend = file.craft_app === 'marktext' ? 'webgl2' : await this.gpuBackend();
    if (backend === 'none') {
      this.error.set(
        `${this.craftName(file.craft_app)} needs WebGL2 or WebGPU, but this browser refused both. Enable hardware acceleration (or try a browser with WebGL2) to edit the file, or download it and use the desktop app.`,
      );
      return;
    }
    await this.applyCraftSettings(file.craft_app as CraftApp);
    let src: string;
    if (file.craft_app === 'solidcraft') {
      src = await this.solidCraftURL(file, fresh);
    } else {
      src = this.craftEditorURL(file, 'parent', backend);
    }
    this.editor.set({
      file,
      app: file.craft_app as CraftEditor['app'],
      src,
      srcTrusted: this.sanitizer.bypassSecurityTrustResourceUrl(src),
      dirty: false,
      ready: false,
      fresh,
    });
    if (file.craft_app === 'solidcraft') {
      this.solidPathReady = false;
      this.suppressSolidDownload = false;
      window.setTimeout(() => this.installSolidBridge(), 800);
    }
    this.startAutosave();
  }

  protected openCraftNewWindow(file: DriveFile): void {
    if (!file.craft_app) return;
    if (!file.craft_url || !file.craft_available) {
      this.error.set(
        `${this.craftName(file.craft_app)} is not installed. Install the optional linchange-craft package first.`,
      );
      return;
    }
    const backend = file.craft_app === 'marktext'
      ? 'webgl2'
      : (document.createElement('canvas').getContext('webgl2') ? 'webgl2' : 'webgpu');
    window.open(this.craftEditorURL(file, 'window', backend), '_blank', 'noopener');
  }

  protected openEditorNewWindow(): void {
    const ed = this.editor();
    if (!ed) return;
    window.open(ed.src.replace('host=parent&', ''), '_blank', 'noopener');
  }

  protected async closeEditor(): Promise<void> {
    const ed = this.editor();
    if (!ed) return;
    if (this.craftStandalone() && ed.file.id === 0 && ed.dirty) {
      if (!window.confirm('Close without saving? This document has not been saved yet.')) return;
    } else if (ed.dirty) {
      // Closing with unsaved changes saves them into the drive first. The app
      // posts its bytes through the host bridge after the save command returns,
      // so the editor stays open until the dirty flag clears.
      const requested = await this.requestCraftSave(ed);
      if (requested) {
        const saved = await this.waitForEditorSave();
        if (!saved && !window.confirm('The editor reports unsaved changes and the save did not finish. Close anyway?')) {
          return;
        }
      } else if (!window.confirm('The editor reports unsaved changes. Close anyway?')) {
        return;
      }
    }
    this.persistCraftSettings(ed.app);
    this.stopAutosave();
    this.editor.set(null);
    this.craftDestination.set(null);
    if (this.craftStandalone()) {
      this.craftStandalone.set(false);
      await this.router.navigateByUrl('/apps');
    }
  }

  // waitForEditorSave waits until the editor reports itself saved. The craft
  // apps flip dirty through the host bridge after saveFromEditor stored the
  // bytes; a broken app is released after fifteen seconds at most.
  private async waitForEditorSave(): Promise<boolean> {
    const deadline = Date.now() + 15_000;
    while (Date.now() < deadline) {
      const ed = this.editor();
      if (!ed || !ed.dirty) return true;
      await new Promise((resolve) => setTimeout(resolve, 150));
    }
    return this.editor()?.dirty === false;
  }

  private startAutosave(): void {
    this.stopAutosave();
    this.startRefreshWatch();
    // The craft app's own control channel saves the active document; the host
    // bridge then writes the bytes back into the drive. SolidCraft is polled
    // separately: its control API reports `dirty`, and a save is triggered on
    // the same 30-second cadence as the other apps.
    this.autosaveTimer = setInterval(() => {
      const ed = this.editor();
      if (!ed) return;
      if (this.craftStandalone() && ed.file.id === 0) return;
      if (this.craftDestination()) return;
      this.persistCraftSettings(ed.app);
      if (ed.app === 'solidcraft') {
        if (!ed.ready) this.installSolidBridge();
        void this.refreshSolidCraftDirty(ed);
        return;
      }
      if (ed.dirty) void this.requestCraftSave(ed);
    }, 2_000);
    this.solidSaveTimer = setInterval(() => {
      const ed = this.editor();
      if (ed?.app === 'solidcraft' && ed.dirty) void this.requestCraftSave(ed);
    }, 30_000);
  }

  private stopAutosave(): void {
    if (this.autosaveTimer) {
      clearInterval(this.autosaveTimer);
      this.autosaveTimer = null;
    }
    if (this.solidSaveTimer) {
      clearInterval(this.solidSaveTimer);
      this.solidSaveTimer = null;
    }
    this.stopRefreshWatch();
  }

  // The silent refresh: while the editor holds a saved copy, the server is
  // asked every 20 seconds whether the file's revision moved. When it did,
  // the stored version is loaded into the editor without asking — far fewer
  // conflicts, because the editor's base stays current until the user edits.
  private startRefreshWatch(): void {
    this.stopRefreshWatch();
    this.refreshWatchTimer = setInterval(() => void this.checkRemoteChange(), 20_000);
    window.addEventListener('focus', this.onRefreshWatchFocus);
  }

  private stopRefreshWatch(): void {
    if (this.refreshWatchTimer) {
      clearInterval(this.refreshWatchTimer);
      this.refreshWatchTimer = null;
    }
    window.removeEventListener('focus', this.onRefreshWatchFocus);
  }

  private readonly onRefreshWatchFocus = (): void => {
    void this.checkRemoteChange();
  };

  // checkRemoteChange compares the stored revision with the editor's base.
  // Only a clean editor refreshes silently: unsaved work is left alone and
  // the next save surfaces the conflict dialog instead.
  private async checkRemoteChange(): Promise<void> {
    const ed = this.editor();
    if (!ed || ed.dirty || ed.file.id === 0 || this.conflict()) return;
    try {
      const meta = await this.api.fileMeta(ed.file.id);
      if (!meta || meta.sha256 === ed.file.sha256) return;
      await this.reloadEditorFromServer(meta);
    } catch {
      // A failed poll is silent: the conditional save is the safety net.
    }
  }

  // installSolidBridge patches the SolidCraft frame's URL.createObjectURL so
  // a save marked by us hands its Blob to the host instead of downloading it.
  // The patch lives in the frame and is lost on every reload, so opening and
  // every inspect poll install it again; it is idempotent.
  private installSolidBridge(): void {
    const frame = this.craftFrame()?.nativeElement;
    const win = frame?.contentWindow as unknown as Record<string, unknown> | null;
    if (!win || win['__linchangeSolidBridge']) return;
    try {
      // The bridge runs in the frame's own realm. It records the Blob behind
      // every object URL and forwards design downloads to the host instead of
      // letting the browser save a second, disconnected copy. The host decides
      // whether a download replaces the drive file or is an export.
      const code = `(function(){
        if (window.__linchangeSolidBridge) return;
        var lastBlob = null;
        var origCreate = URL.createObjectURL.bind(URL);
        URL.createObjectURL = function(blob) { lastBlob = blob; return origCreate(blob); };
        var origClick = HTMLAnchorElement.prototype.click;
        HTMLAnchorElement.prototype.click = function() {
          if (this.download && lastBlob) {
            window.parent.postMessage({type:'solidcraft:download', name:this.download, blob:lastBlob}, location.origin);
            return;
          }
          return origClick.apply(this, arguments);
        };
        window.__linchangeSolidBridge = true;
      })();`;
      const w = win as unknown as Window & { document: Document };
      const script = w.document.createElement('script');
      script.textContent = code;
      w.document.documentElement.appendChild(script);
      script.remove();
    } catch {
      // A frame that is not same-origin cannot be bridged; SolidCraft is served
      // from /craft on the same origin, so this is only a defensive fallback.
    }
  }

  private async refreshSolidCraftDirty(ed: CraftEditor): Promise<void> {
    const frame = this.craftFrame()?.nativeElement;
    const api = (frame?.contentWindow as unknown as { solidcraft?: { inspect?: () => Promise<{ dirty?: boolean }>; execute?: (cmd: string, params: object) => Promise<unknown> } } | null)?.solidcraft;
    if (!api?.inspect) return;
    try {
      const info = await api.inspect?.();
      const dirty = Boolean(info.dirty);
      const current = this.editor();
      if (current && current.dirty !== dirty) this.editor.set({ ...current, dirty });
      // Give the design a concrete save path once, so the app's own Save button
      // has somewhere to write. The setup save is suppressed below.
      if (current && current.app === 'solidcraft' && !this.solidPathReady) {
        this.solidPathReady = true;
        this.suppressSolidDownload = true;
        try {
          await api.execute?.('file.save_as', { path: `/downloads/${current.file.name}`, overwrite: true });
        } catch {
          this.solidPathReady = false;
          this.suppressSolidDownload = false;
        }
      }
    } catch {
      // The app may still be loading; the next poll tries again.
    }
  }

  // Craft apps keep their preferences in localStorage under `<app>.` keys.
  // The Files page bridges those keys to the signed-in account's profile so
  // the same user gets the same layout on another browser, while a different
  // user on this browser starts from their own saved set.
  private async applyCraftSettings(app: CraftApp): Promise<void> {
    try {
      const saved = await this.api.craftSettings(app);
      const prefix = `${app}.`;
      for (const key of Object.keys(localStorage)) {
        if (key === app || key.startsWith(prefix)) localStorage.removeItem(key);
      }
      for (const [key, value] of Object.entries(saved ?? {})) {
        if (typeof value === 'string' && (key === app || key.startsWith(prefix))) {
          localStorage.setItem(key, value);
        }
      }
    } catch {
      // Preferences are a convenience; failing to load them must not stop the
      // document from opening.
    }
  }

  private persistCraftSettings(app: string): void {
    const prefix = `${app}.`;
    const settings: Record<string, string> = {};
    for (const key of Object.keys(localStorage)) {
      if (key === app || key.startsWith(prefix)) {
        const value = localStorage.getItem(key);
        if (value !== null) settings[key] = value;
      }
    }
    void this.api.saveCraftSettings(app, settings).catch(() => undefined);
  }

  // requestCraftSave asks the app to save through its control channel. The
  // save message then reaches saveFromEditor, which stores it in the drive.
  private async requestCraftSave(ed: CraftEditor): Promise<boolean> {
    const frame = this.craftFrame()?.nativeElement;
    if (!frame?.contentWindow) return false;
    if (ed.app === 'solidcraft') {
      const win = frame.contentWindow as unknown as { solidcraft?: { execute?: (cmd: string, params: object) => Promise<unknown> }; __linchangeSaveCapture?: boolean };
      if (!win.solidcraft?.execute) return false;
      this.installSolidBridge();
      try {
        await win.solidcraft.execute('file.save', {
          path: `/downloads/${ed.file.name}`,
          format: 'container',
        });
        return true;
      } catch {
        return false;
      }
    }
    const api = (frame.contentWindow as unknown as Record<string, { execute?: (command: string, params: object) => Promise<unknown> } | undefined>)[ed.app];
    if (!api?.execute) return false;
    try {
      await api.execute('file.save', {});
      return true;
    } catch {
      return false;
    }
  }

  // handleSolidDownload receives every Blob SolidCraft turns into a download.
  // A design extension replaces the drive file (or creates one for Save As);
  // anything else is an export and is handed back to the browser as a normal
  // download. After a design save the app's own recovery copy is discarded so a
  // reopen does not offer to restore work that is already in the drive.
  private async handleSolidDownload(ed: CraftEditor, blob: Blob, name: string): Promise<void> {
    if (this.suppressSolidDownload) {
      this.suppressSolidDownload = false;
      return;
    }
    const lower = name.toLowerCase();
    const isDesign = lower.endsWith('.sc') || lower.endsWith('.solidcraft');
    if (!isDesign) {
      this.saveBlob(blob, name || 'solidcraft-export');
      return;
    }
    const bytes = await blob.arrayBuffer();
    if (this.craftStandalone()) {
      // A document opened from Apps asks for its destination in saveFromEditor.
      await this.saveFromEditor(ed, {
        name,
        bytes,
        saveAs: lower !== ed.file.name.toLowerCase(),
      });
      return;
    }
    if (lower === ed.file.name.toLowerCase()) {
      await this.saveFromEditor(ed, { name, bytes });
    } else {
      // Save As with a new name: create a sibling file and follow it.
      const file = new File([bytes], name, { type: blob.type || 'application/octet-stream' });
      const created = await this.api.upload(ed.file.folder_id, file);
      const current = this.editor();
      if (current) this.editor.set({ ...current, file: created, dirty: false });
      this.setOk(`“${created.name}” saved to the drive.`);
      await this.refresh();
    }
    const frame = this.craftFrame()?.nativeElement;
    const api = (frame?.contentWindow as unknown as { solidcraft?: { execute?: (cmd: string, params: object) => Promise<unknown> } } | null)?.solidcraft;
    try {
      await api?.execute?.('doc.recovery_discard', {});
    } catch {
      // A missing recovery copy is not an error; the save already succeeded.
    }
  }

  private readonly onEditorMessage = (event: MessageEvent): void => {
    const ed = this.editor();
    const frame = this.craftFrame()?.nativeElement;
    if (!ed || !frame || event.source !== frame.contentWindow) return;
    const type = String(event.data?.type ?? '');
    const prefix = `${ed.app}:`;
    if (!type.startsWith(prefix)) return;
    const action = type.slice(prefix.length);
    switch (action) {
      case 'ready':
        void this.sendFileToEditor(ed);
        if (ed.app === 'latexcraft' || ed.app === 'fieldcraft' || ed.app === 'blender') void this.sendCraftWebDAV(ed);
        break;
      case 'save':
        void this.saveFromEditor(ed, event.data);
        break;
      case 'dirty': {
        const current = this.editor();
        if (current) this.editor.set({ ...current, dirty: Boolean(event.data?.dirty) });
        break;
      }
      case 'download': {
        const blob = event.data?.blob as Blob | undefined;
        const name = String(event.data?.name ?? '');
        if (blob) void this.handleSolidDownload(ed, blob, name);
        break;
      }
      case 'failed': {
        const current = this.editor();
        if (current && current.app === ed.app && current.file.id === ed.file.id) {
          this.editor.set({ ...current, failed: true });
        }
        this.error.set(String(event.data?.error ?? `${this.craftName(ed.app)} could not start.`));
        break;
      }
    }
  };

  // sendCraftWebDAV gives the craft editor a read-only WebDAV capability
  // scoped to the open document's folder. LaTeXCraft loads referenced
  // graphics/includes for zip export; FieldCraft preloads the design and mesh
  // files its .fc model names; Blender lists the folder for File > Open.
  // The token travels over the same-origin host bridge, never in the URL.
  private async sendCraftWebDAV(ed: CraftEditor): Promise<void> {
    if ((ed.app !== 'latexcraft' && ed.app !== 'fieldcraft' && ed.app !== 'blender') || ed.file.id <= 0) return;
    let access: { url: string; token: string } = { url: '', token: '' };
    try {
      access = await this.api.webdavToken(ed.file.id);
    } catch {
      // Referenced files are optional; an empty capability lets the editor open without them.
    }
    const current = this.editor();
    const frame = this.craftFrame()?.nativeElement;
    if (!current || current.app !== ed.app || current.file.id !== ed.file.id || !frame?.contentWindow) return;
    frame.contentWindow.postMessage(
      { type: `${ed.app}:webdav`, url: access.url, token: access.token },
      window.location.origin,
    );
  }

  private async sendFileToEditor(ed: CraftEditor): Promise<void> {
    const frame = this.craftFrame()?.nativeElement;
    if (!frame || !frame.contentWindow) return;
    if (ed.fresh) {
      // The app shows its start screen and creates its own blank document.
      // Blender needs an explicit new-document signal before it starts its
      // expensive WebAssembly runtime.
      if (ed.app === 'blender' && frame.contentWindow) {
        frame.contentWindow.postMessage(
          { type: 'blender:new', name: ed.file.name },
          window.location.origin,
        );
      }
      const current = this.editor();
      if (current) this.editor.set({ ...current, ready: true });
      return;
    }
    try {
      let bytes: ArrayBuffer;
      if (ed.initialBytes) {
        bytes = ed.initialBytes;
      } else {
        const blob = await this.api.download(ed.file.id);
        bytes = await blob.arrayBuffer();
      }
      frame.contentWindow.postMessage(
        { type: `${ed.app}:open`, name: ed.file.name, bytes },
        window.location.origin,
        [bytes],
      );
      const current = this.editor();
      if (current) this.editor.set({ ...current, ready: true });
    } catch (err) {
      this.error.set(errorMessage(err));
    }
  }

  // saveFromEditor writes a file the craft app saved. The same folder is the
  // destination: a Save replaces the document opened, and a Save As with a new
  // name creates a new file rather than overwriting the old one.
  //
  // A Save carries the revision the editor opened the file at, so a document
  // that changed on the server meanwhile is refused with a conflict the user
  // resolves — never overwritten silently.
  private async saveFromEditor(ed: CraftEditor, data: Record<string, unknown>): Promise<void> {
    const name = String(data?.['name'] ?? ed.file.name);
    const bytes = data?.['bytes'] as ArrayBuffer | undefined;
    const saveAs = Boolean(data?.['saveAs']);
    if (!bytes) return;
    // A Save keeps the drive file's name, including a document created in the
    // New menu; only Save As takes the app's new name. The app's default name
    // (Untitled, Design.figcraft…) must not rename the document otherwise.
    const storedName = ed.file.id === 0 || !saveAs ? ed.file.name : name;
    const blob = new Blob([bytes], { type: mimeFor(storedName) });
    if (this.craftStandalone() && (ed.file.id === 0 || saveAs)) {
      const spec = CRAFT_DOCUMENTS[ed.app];
      const suggested = ed.file.id === 0 ? storedName : (name || storedName);
      this.destinationName.set(ensureCraftExtension(suggested, spec.defaultName));
      if (this.writableFolders().length === 0) {
        try {
          this.writableFolders.set((await this.api.writableFolders()).folders ?? []);
        } catch {
          // The user can still save to their PC.
        }
      }
      if (!this.writableFolders().some((f) => f.id === this.destinationFolderId())) {
        this.destinationFolderId.set(this.writableFolders()[0]?.id ?? 0);
      }
      this.craftDestination.set({ ed, blob, name: storedName });
      return;
    }
    this.busy.set(true);
    this.error.set('');
    try {
      const current = this.view();
      const candidates = (current?.files ?? []).filter((f) => f.name.toLowerCase() === name.toLowerCase());
      let saved: DriveFile;
      const sameName = candidates.find((f) => f.id !== ed.file.id);
      if (ed.file.id === 0) {
        const file = new File([blob], storedName, { type: blob.type });
        saved = await this.api.upload(ed.file.folder_id, file);
      } else if (!saveAs && storedName.toLowerCase() === ed.file.name.toLowerCase()) {
        saved = await this.api.replace(ed.file.id, blob, ed.file.sha256 || undefined);
      } else if (sameName) {
        // Save As onto an existing name: an explicit choice of target, so the
        // write goes through as the user asked.
        saved = await this.api.replace(sameName.id, blob);
      } else {
        const file = new File([blob], name, { type: blob.type });
        saved = await this.api.upload(ed.file.folder_id, file);
      }
      const updated = this.editor();
      if (updated) this.editor.set({ ...updated, file: { ...saved, name: storedName }, dirty: false });
      this.setOk(`“${saved.name}” saved to the drive.`);
      await this.refresh();
    } catch (err) {
      if (err instanceof FileConflictError) {
        this.conflict.set({ ed, blob, storedName, current: err.current });
        return;
      }
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  protected cancelCraftDestination(): void {
    this.craftDestination.set(null);
  }

  protected async saveDestinationToFiles(): Promise<void> {
    const dest = this.craftDestination();
    if (!dest || this.busy()) return;
    const spec = CRAFT_DOCUMENTS[dest.ed.app];
    const name = ensureCraftExtension(this.destinationName().trim() || dest.ed.file.name, spec.defaultName);
    const folderID = this.destinationFolderId();
    if (!folderID) {
      this.error.set('Choose a folder in Files.');
      return;
    }
    this.busy.set(true);
    this.error.set('');
    try {
      const blobWithType = new Blob([dest.blob], { type: mimeFor(name) });
      const file = new File([blobWithType], name, { type: blobWithType.type });
      const saved = await this.api.upload(folderID, file);
      const ed = this.editor();
      if (ed) this.editor.set({ ...ed, file: { ...saved, name: saved.name }, dirty: false });
      if (dest.ed.app === 'solidcraft') this.solidPathReady = false;
      if (dest.ed.app === 'latexcraft' || dest.ed.app === 'fieldcraft' || dest.ed.app === 'blender') {
        const current = this.editor();
        if (current) void this.sendCraftWebDAV(current);
      }
      this.craftDestination.set(null);
      this.setOk(`“${saved.name}” saved to Files.`);
      await this.refresh();
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  protected async saveDestinationToPC(): Promise<void> {
    const dest = this.craftDestination();
    if (!dest || this.busy()) return;
    const spec = CRAFT_DOCUMENTS[dest.ed.app];
    const name = ensureCraftExtension(this.destinationName().trim() || dest.ed.file.name, spec.defaultName);
    this.busy.set(true);
    this.error.set('');
    try {
      const saved = await this.saveBlobToPC(dest.blob, name);
      if (!saved) return;
      const ed = this.editor();
      if (ed) this.editor.set({ ...ed, file: { ...ed.file, name }, dirty: false });
      this.craftDestination.set(null);
      this.setOk(`“${name}” saved to your computer.`);
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  private async saveBlobToPC(blob: Blob, name: string): Promise<boolean> {
    const picker = (window as unknown as {
      showSaveFilePicker?: (opts: { suggestedName?: string }) => Promise<{
        createWritable: () => Promise<{ write: (data: Blob) => Promise<void>; close: () => Promise<void> }>;
      }>;
    }).showSaveFilePicker;
    if (picker) {
      try {
        const handle = await picker({ suggestedName: name });
        const writable = await handle.createWritable();
        await writable.write(blob);
        await writable.close();
        return true;
      } catch (err) {
        if ((err as { name?: string })?.name === 'AbortError') return false;
        // Fall back to a normal download when the picker is unavailable.
      }
    }
    this.saveBlob(blob, name);
    return true;
  }

  // --- conflicts --------------------------------------------------------------

  // The three ways out of a refused save, offered as a modal while the user's
  // bytes wait in the signal. Saving under another name is the default the
  // dialog focuses; overwriting is the user's call to make knowingly;
  // discarding reloads the stored version into the editor.
  protected async resolveConflictSaveAs(name: string): Promise<void> {
    const c = this.conflict();
    if (!c) return;
    this.conflict.set(null);
    this.busy.set(true);
    try {
      const file = new File([c.blob], name, { type: c.blob.type });
      const saved = await this.api.upload(c.ed.file.folder_id, file);
      const updated = this.editor();
      if (updated) this.editor.set({ ...updated, file: saved, dirty: false });
      this.setOk(`“${saved.name}” saved to the drive.`);
      await this.refresh();
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  protected async resolveConflictOverwrite(): Promise<void> {
    const c = this.conflict();
    if (!c) return;
    this.conflict.set(null);
    this.busy.set(true);
    try {
      // No revision named: the user chose to overwrite the stored version.
      const saved = await this.api.replace(c.ed.file.id, c.blob);
      const updated = this.editor();
      if (updated) this.editor.set({ ...updated, file: saved, dirty: false });
      this.setOk(`“${saved.name}” saved to the drive.`);
      await this.refresh();
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  protected async resolveConflictDiscard(): Promise<void> {
    const c = this.conflict();
    if (!c) return;
    this.conflict.set(null);
    // The local bytes are dropped; the stored version is loaded into the
    // editor in their place.
    await this.reloadEditorFromServer(c.current);
  }

  // A name for the user's version when they choose to save it aside: the
  // document's own name with a marker, made unique against the folder.
  private suggestConflictName(storedName: string): string {
    const taken = new Set((this.view()?.files ?? []).map((f) => f.name.toLowerCase()));
    const dot = storedName.lastIndexOf('.');
    const base = dot > 0 ? storedName.slice(0, dot) : storedName;
    const ext = dot > 0 ? storedName.slice(dot) : '';
    for (let i = 1; i <= 1000; i++) {
      const candidate =
        i === 1 ? `${base} (conflicted copy)${ext}` : `${base} (conflicted copy ${i})${ext}`;
      if (!taken.has(candidate.toLowerCase())) return candidate;
    }
    return `${base} (conflicted copy ${Date.now()})${ext}`;
  }

  // reloadEditorFromServer puts a stored version into the open editor: the
  // bytes are fetched and handed to the craft app again, and the editor's
  // notion of the file — its revision included — moves to the stored one.
  private async reloadEditorFromServer(file: DriveFile): Promise<void> {
    const ed = this.editor();
    if (!ed) return;
    if (ed.app === 'solidcraft') {
      // SolidCraft has no host bridge: re-opening rebuilds its open link and
      // reloads the frame onto the stored document.
      await this.openCraft(file);
      return;
    }
    const frame = this.craftFrame()?.nativeElement;
    if (!frame?.contentWindow) return;
    try {
      const blob = await this.api.download(file.id);
      const bytes = await blob.arrayBuffer();
      frame.contentWindow.postMessage(
        { type: `${ed.app}:open`, name: file.name, bytes },
        window.location.origin,
        [bytes],
      );
      this.editor.set({ ...ed, file, dirty: false });
      if (ed.app === 'latexcraft' || ed.app === 'fieldcraft' || ed.app === 'blender') void this.sendCraftWebDAV({ ...ed, file });
    } catch (err) {
      this.error.set(errorMessage(err));
    }
  }

  // --- context menu ---------------------------------------------------------

  protected openContext(event: MouseEvent, folder?: DriveFolder, file?: DriveFile): void {
    event.preventDefault();
    this.contextMenu.set({ x: event.clientX, y: event.clientY, folder, file });
  }

  // openActionMenu anchors the same menu below an Actions button, so a row
  // has one tidy dropdown instead of a line of small buttons.
  protected openActionMenu(event: MouseEvent, folder?: DriveFolder, file?: DriveFile): void {
    event.preventDefault();
    const button = event.currentTarget as HTMLElement;
    const rect = button.getBoundingClientRect();
    const width = 220;
    const height = 320;
    const x = Math.max(8, Math.min(rect.left, window.innerWidth - width));
    const y = Math.max(8, Math.min(rect.bottom + 4, window.innerHeight - height));
    this.contextMenu.set({ x, y, folder, file });
  }

  protected closeContext(): void {
    this.contextMenu.set(null);
  }

  // --- sharing --------------------------------------------------------------

  protected async toggleShare(folder: DriveFolder): Promise<void> {
    if (this.shareOpen() && this.shareTarget()?.id === folder.id) {
      this.shareOpen.set(false);
      return;
    }
    this.shareTarget.set(folder);
    this.clearSharePeople();
    this.shareOpen.set(true);
    await this.loadShares(folder.id);
  }

  protected async shareFolder(folder: DriveFolder): Promise<void> {
    await this.toggleShare(folder);
  }

  protected closeShareModal(): void {
    this.shareOpen.set(false);
  }

  protected async shareFolderFor(folderID: number): Promise<void> {
    const current = this.view();
    if (current && current.folder.id === folderID) {
      await this.toggleShare(current.folder);
      return;
    }
    try {
      const res = await this.api.browse(folderID);
      this.shareTarget.set(res.folder);
      this.clearSharePeople();
      this.shareOpen.set(true);
      await this.loadShares(folderID);
    } catch (err) {
      this.error.set(errorMessage(err));
    }
  }

  private async loadShares(folderID: number): Promise<void> {
    this.error.set('');
    try {
      const res = await this.api.shares(folderID);
      this.shares.set(res.shares ?? []);
    } catch (err) {
      this.error.set(errorMessage(err));
    }
  }

  // sharePerson shares the folder with every picked person. Internal addresses
  // become grants; external ones get a link mailed to them (the server decides).
  protected async sharePerson(): Promise<void> {
    const target = this.shareTarget();
    const people = this.sharePeople();
    if (!target || people.length === 0) return;
    this.busy.set(true);
    const shared: string[] = [];
    const linked: string[] = [];
    let mailFailed = false;
    try {
      for (const person of people) {
        const res = await this.api.shareUser(target.id, person.address, this.shareLevel);
        if (res.kind === 'link') {
          linked.push(person.address);
          if (!res.mailed) mailFailed = true;
        } else {
          shared.push(person.address);
        }
      }
      const parts: string[] = [];
      if (shared.length) parts.push(`Shared with ${shared.join(', ')}.`);
      if (linked.length) parts.push(`Sent a link to ${linked.join(', ')} by mail.`);
      if (parts.length) this.setOk(parts.join(' '));
      if (mailFailed) this.error.set('A link was created but its invitation mail could not be sent.');
      this.clearSharePeople();
      await this.loadShares(target.id);
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  private clearSharePeople(): void {
    this.sharePeople.set([]);
    this.shareDraft = '';
    this.shareSuggestions.set([]);
  }

  private addSharePerson(address: string, name?: string): void {
    const trimmed = address.trim();
    if (!trimmed) return;
    if (this.sharePeople().some((p) => p.address.toLowerCase() === trimmed.toLowerCase())) return;
    this.sharePeople.update((list) => [...list, { address: trimmed, name: (name ?? '').trim() }]);
    this.shareDraft = '';
    this.shareSuggestions.set([]);
  }

  protected removeSharePerson(index: number): void {
    this.sharePeople.update((list) => list.filter((_, i) => i !== index));
  }

  // onShareDraft debounces a contacts search so typing does not spam the API.
  protected onShareDraft(): void {
    const query = this.shareDraft.trim();
    if (this.shareSearchTimer) clearTimeout(this.shareSearchTimer);
    if (query.length < 2) {
      this.shareSuggestions.set([]);
      return;
    }
    this.shareSearchTimer = setTimeout(() => {
      this.contacts
        .search(query, 8)
        .then((res) => this.shareSuggestions.set(res.suggestions ?? []))
        .catch(() => this.shareSuggestions.set([]));
    }, 250);
  }

  protected pickSuggestion(suggestion: Suggestion): void {
    this.addSharePerson(suggestion.address, suggestion.displayName);
  }

  protected onShareDraftKey(event: KeyboardEvent): void {
    if (event.key === 'Enter' || event.key === ',') {
      event.preventDefault();
      this.addSharePerson(this.shareDraft);
    } else if (event.key === 'Backspace' && !this.shareDraft && this.sharePeople().length) {
      this.removeSharePerson(this.sharePeople().length - 1);
    }
  }

  protected async shareGroup(): Promise<void> {
    const target = this.shareTarget();
    if (!target || !this.shareGroupID) return;
    this.busy.set(true);
    try {
      await this.api.shareGroup(target.id, this.shareGroupID, this.shareLevel);
      this.shareGroupID = 0;
      await this.loadShares(target.id);
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  protected async createLink(): Promise<void> {
    const target = this.shareTarget();
    if (!target) return;
    this.busy.set(true);
    try {
      await this.api.createLink(target.id);
      await this.loadShares(target.id);
      this.setOk('Public link created. Anyone holding it can browse and download.');
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  protected copyLink(url: string): void {
    void navigator.clipboard.writeText(new URL(url, window.location.origin).toString());
    this.setOk('Public link copied.');
  }

  protected async removeShare(share: DriveShare): Promise<void> {
    const target = this.shareTarget();
    if (!target) return;
    this.busy.set(true);
    try {
      await this.api.removeShare(target.id, share.id);
      await this.loadShares(target.id);
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  // --- favourites -----------------------------------------------------------

  protected favoritesEmpty(): boolean {
    const v = this.view();
    return !(v?.favorite_folders?.length) && !(v?.favorite_files?.length);
  }

  protected sharedEmpty(): boolean {
    return !(this.view()?.shared?.length);
  }

  protected async toggleFavoriteFolder(folder: DriveFolder): Promise<void> {
    this.busy.set(true);
    this.error.set('');
    try {
      await this.api.favoriteFolder(folder.id, !folder.favorite);
      await this.refresh();
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  protected async toggleFavoriteFile(file: DriveFile): Promise<void> {
    this.busy.set(true);
    this.error.set('');
    try {
      await this.api.favoriteFile(file.id, !file.favorite);
      await this.refresh();
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  // --- rename/delete --------------------------------------------------------

  protected async renameFolder(folder: DriveFolder): Promise<void> {
    const name = window.prompt('Rename folder', folder.name);
    if (!name?.trim()) return;
    this.busy.set(true);
    try {
      await this.api.renameFolder(folder.id, name.trim());
      await this.refresh();
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  protected async deleteFolder(folder: DriveFolder): Promise<void> {
    if (!window.confirm(`Delete “${folder.name}” and everything inside it?`)) return;
    this.busy.set(true);
    try {
      await this.api.deleteFolder(folder.id);
      this.setOk(`Folder “${folder.name}” deleted.`);
      await this.refresh();
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  protected async renameFile(file: DriveFile): Promise<void> {
    const name = window.prompt('Rename file', file.name);
    if (!name?.trim()) return;
    this.busy.set(true);
    try {
      await this.api.renameFile(file.id, name.trim());
      await this.refresh();
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }
  // duplicateFile makes a copy of the file in the same folder ("… (copy)").
  protected async duplicateFile(file: DriveFile): Promise<void> {
    this.busy.set(true);
    try {
      const copy = await this.api.duplicate(file.id);
      this.setOk(`Created “${copy.name}”.`);
      await this.refresh();
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  protected async deleteFile(file: DriveFile): Promise<void> {
    if (!window.confirm(`Delete “${file.name}”? It goes to the trash.`)) return;
    this.busy.set(true);
    try {
      await this.api.deleteFile(file.id);
      this.setOk(`“${file.name}” moved to the trash.`);
      await this.refresh();
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  // --- selection ------------------------------------------------------------

  protected isFileSelected(id: number): boolean {
    return this.selectedFiles().includes(id);
  }

  protected isFolderSelected(id: number): boolean {
    return this.selectedFolders().includes(id);
  }

  protected toggleFileSelection(file: DriveFile): void {
    const current = this.selectedFiles();
    this.selectedFiles.set(current.includes(file.id) ? current.filter((id) => id !== file.id) : [...current, file.id]);
  }

  protected toggleFolderSelection(folder: DriveFolder): void {
    const current = this.selectedFolders();
    this.selectedFolders.set(current.includes(folder.id) ? current.filter((id) => id !== folder.id) : [...current, folder.id]);
  }

  protected selectionCount(): number {
    return this.selectedFiles().length + this.selectedFolders().length;
  }

  protected clearSelection(): void {
    this.selectedFiles.set([]);
    this.selectedFolders.set([]);
    this.selectionAnchor = null;
  }

  private async loadDrivePreference(): Promise<void> {
    try {
      const profile = await this.profileApi.get();
      this.clickSelects.set(profile.drive_click_select === true);
    } catch {
      // The account default is preserved when the preference cannot be read.
    }
  }

  // selectionItems is the visible folder-then-file order. Shift-click ranges
  // use that order so a selection follows what the user sees.
  private selectionItems(): Array<{ kind: 'folder' | 'file'; id: number }> {
    return [
      ...this.displayFolders().map((folder) => ({ kind: 'folder' as const, id: folder.id })),
      ...this.displayFiles().map((file) => ({ kind: 'file' as const, id: file.id })),
    ];
  }

  private setSelectionAnchor(kind: 'folder' | 'file', id: number): void {
    this.selectionAnchor = { kind, id };
  }

  private selectOnly(kind: 'folder' | 'file', id: number): void {
    this.selectedFolders.set(kind === 'folder' ? [id] : []);
    this.selectedFiles.set(kind === 'file' ? [id] : []);
    this.setSelectionAnchor(kind, id);
  }

  // rangeSelectTo replaces the selection with everything from the anchor to the
  // clicked item. With no anchor yet, the clicked item becomes the anchor.
  private rangeSelectTo(kind: 'folder' | 'file', id: number): void {
    const items = this.selectionItems();
    const targetIndex = items.findIndex((item) => item.kind === kind && item.id === id);
    if (targetIndex < 0) return;
    let anchorIndex = this.selectionAnchor
      ? items.findIndex((item) => item.kind === this.selectionAnchor?.kind && item.id === this.selectionAnchor?.id)
      : -1;
    if (anchorIndex < 0) anchorIndex = targetIndex;
    const start = Math.min(anchorIndex, targetIndex);
    const end = Math.max(anchorIndex, targetIndex);
    const folders: number[] = [];
    const files: number[] = [];
    for (let i = start; i <= end; i++) {
      const item = items[i];
      if (item.kind === 'folder') folders.push(item.id);
      else files.push(item.id);
    }
    this.selectedFolders.set(folders);
    this.selectedFiles.set(files);
    this.setSelectionAnchor(kind, id);
  }

  // clickFolder and clickFile implement the account's click preference: a
  // plain click opens unless selection mode is on, Ctrl/Cmd toggles the item,
  // Shift extends from the anchor, and selection mode selects on click and
  // leaves opening to the double click.
  protected clickFolder(event: MouseEvent, folder: DriveFolder): void {
    if (Date.now() < this.ignoreClickUntil) return;
    if (event.shiftKey) {
      event.preventDefault();
      this.rangeSelectTo('folder', folder.id);
      return;
    }
    if (event.metaKey || event.ctrlKey) {
      event.preventDefault();
      this.toggleFolderSelection(folder);
      this.setSelectionAnchor('folder', folder.id);
      return;
    }
    if (this.clickSelects()) {
      this.selectOnly('folder', folder.id);
      return;
    }
    void this.open(folder.id);
  }

  protected clickFile(event: MouseEvent, file: DriveFile): void {
    if (Date.now() < this.ignoreClickUntil) return;
    if (event.shiftKey) {
      event.preventDefault();
      this.rangeSelectTo('file', file.id);
      return;
    }
    if (event.metaKey || event.ctrlKey) {
      event.preventDefault();
      this.toggleFileSelection(file);
      this.setSelectionAnchor('file', file.id);
      return;
    }
    if (this.clickSelects()) {
      this.selectOnly('file', file.id);
      return;
    }
    this.openFile(file);
  }

  // rowDoubleClick opens only when the double click landed on the row or card,
  // not on its checkbox or Actions button.
  protected folderDoubleClick(event: MouseEvent, folder: DriveFolder): void {
    const target = event.target as HTMLElement | null;
    if (target?.closest('input, button')) return;
    void this.open(folder.id);
  }

  protected fileDoubleClick(event: MouseEvent, file: DriveFile): void {
    const target = event.target as HTMLElement | null;
    if (target?.closest('input, button')) return;
    this.openFile(file);
  }

  // nameHover shows the full name after a one-second hover, but only when the
  // rendered name is actually truncated; a short name gets no tooltip.
  protected nameHover(event: MouseEvent, name: string): void {
    const el = event.currentTarget as HTMLElement | null;
    if (!el) return;
    const x = event.clientX;
    const y = event.clientY;
    if (this.nameTooltipTimer) clearTimeout(this.nameTooltipTimer);
    this.nameTooltipTimer = setTimeout(() => {
      const truncated =
        el.scrollWidth > el.clientWidth + 1 || el.scrollHeight > el.clientHeight + 1;
      if (!truncated) return;
      this.nameTooltip.set({
        x: Math.max(8, Math.min(x + 12, window.innerWidth - 340)),
        y: Math.max(8, Math.min(y + 12, window.innerHeight - 64)),
        text: name,
      });
    }, 1_000);
  }

  protected nameLeave(): void {
    if (this.nameTooltipTimer) {
      clearTimeout(this.nameTooltipTimer);
      this.nameTooltipTimer = null;
    }
    this.nameTooltip.set(null);
  }

  // clearSelectionFromSurface lets an empty click in the table or grid drop the
  // selection without turning a row click into a clear.
  protected clearSelectionFromSurface(event: MouseEvent): void {
    // A rectangle drag ends with a click whose target is the shared surface
    // (tbody or the grid) rather than the row under the pointer. That click
    // must not clear the selection the drag just made.
    if (Date.now() < this.ignoreClickUntil) return;
    const target = event.target as HTMLElement | null;
    if (target?.closest('[data-select-id], input, button, a')) return;
    this.clearSelection();
  }

  protected deleteSelected(): void {
    const folders = this.selectedFolders();
    const files = this.selectedFiles();
    if (folders.length + files.length === 0) return;
    if (!window.confirm(`Move ${folders.length + files.length} selected item${folders.length + files.length === 1 ? '' : 's'} to the trash?`)) return;
    this.busy.set(true);
    this.error.set('');
    void (async () => {
      try {
        // Files first, then folders: a selected file inside a selected folder
        // is already gone with the folder, and a trashed folder no longer
        // accepts a file delete.
        for (const id of files) await this.api.deleteFile(id);
        for (const id of folders) await this.api.deleteFolder(id);
        this.setOk(`Moved ${files.length + folders.length} item${files.length + folders.length === 1 ? '' : 's'} to the trash.`);
        this.clearSelection();
        await this.refresh();
      } catch (err) {
        this.error.set(errorMessage(err));
      } finally {
        this.busy.set(false);
      }
    })();
  }

  protected async downloadSelectedZip(): Promise<void> {
    const folders = this.selectedFolders();
    const files = this.selectedFiles();
    if (folders.length + files.length === 0) return;
    this.busy.set(true);
    this.error.set('');
    try {
      const blob = await this.api.zipSelection(folders, files);
      this.saveBlob(blob, 'selection.zip');
      this.setOk(`Downloaded ${folders.length + files.length} selected items as selection.zip.`);
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  // --- grid drag selection --------------------------------------------------

  private readonly onWindowScroll = (): void => {
    if (this.loading() || this.searchQuery() || this.trashMode()) return;
    const view = this.view();
    if (!view) return;
    if ((view.files ?? []).length >= this.filesTotal()) return;
    const bottom = window.scrollY + window.innerHeight;
    if (bottom >= document.documentElement.scrollHeight - 600) void this.loadMoreFiles();
  };

  // loadMoreFiles asks for the next page of the folder the view is showing.
  // The first page is 200 files; the archive follows the same lower(name)
  // order, so appending keeps the list stable.
  private async loadMoreFiles(): Promise<void> {
    const current = this.view();
    if (!current || this.moreLoading()) return;
    const offset = current.files?.length ?? 0;
    if (offset >= this.filesTotal()) return;
    this.moreLoading.set(true);
    try {
      const page = this.currentFolderID <= 0
        ? await this.api.home(offset, 200)
        : await this.api.browsePage(current.folder.id, offset, 200);
      const next = page.files ?? [];
      this.view.set({
        ...current,
        files: [...(current.files ?? []), ...next],
        files_total: page.files_total ?? this.filesTotal(),
      });
      this.filesTotal.set(page.files_total ?? this.filesTotal());
      this.loadOffset = (current.files?.length ?? 0) + next.length;
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.moreLoading.set(false);
    }
  }

  // selectionContainer is whichever view is on screen. Both the grid and the
  // list use the same data-select-id rows, so one rectangle implementation
  // works for either.
  private selectionContainer(): HTMLElement | null {
    return this.viewMode() === 'grid'
      ? this.fileGrid()?.nativeElement ?? null
      : this.fileList()?.nativeElement ?? null;
  }

  protected startDragSelect(event: PointerEvent): void {
    if (event.button !== 0) return;
    const target = event.target as HTMLElement | null;
    if (target?.closest('input, button, select, a')) return;
    // Text selection is not a drive selection: stop the browser from starting
    // a text range under the pointer while the rectangle is drawn.
    event.preventDefault();
    if (!event.metaKey && !event.ctrlKey && !event.shiftKey) this.clearSelection();
    this.dragStart = { x: event.clientX, y: event.clientY };
    this.dragMoved = false;
    this.dragRect.set(null);
    this.dragging.set(true);
  }

  protected dragSelect(event: PointerEvent): void {
    if (!this.dragStart) return;
    const dx = event.clientX - this.dragStart.x;
    const dy = event.clientY - this.dragStart.y;
    if (!this.dragMoved && Math.abs(dx) < 6 && Math.abs(dy) < 6) return;
    this.dragMoved = true;
    const x = Math.min(this.dragStart.x, event.clientX);
    const y = Math.min(this.dragStart.y, event.clientY);
    const w = Math.abs(dx);
    const h = Math.abs(dy);
    this.dragRect.set({ x, y, w, h });
    // The pointer has already started a text range in some browsers despite
    // the pointerdown prevention; clear it while dragging.
    window.getSelection()?.removeAllRanges();
    const container = this.selectionContainer();
    if (!container) return;
    const files: number[] = [];
    const folders: number[] = [];
    for (const card of Array.from(container.querySelectorAll('[data-select-id]'))) {
      const rect = card.getBoundingClientRect();
      // A card intersects the rectangle when any part of it does, so a drag
      // that starts inside a card selects that card too.
      if (rect.right >= x && rect.left <= x + w && rect.bottom >= y && rect.top <= y + h) {
        const id = Number(card.getAttribute('data-select-id'));
        if (card.getAttribute('data-select-kind') === 'folder') folders.push(id);
        else files.push(id);
      }
    }
    this.selectedFiles.set(files);
    this.selectedFolders.set(folders);
  }

  protected endDragSelect(event: PointerEvent): void {
    if (this.dragStart && this.dragMoved) {
      // The pointerup is followed by a click on the card under it; that click
      // must not open or toggle anything after a rectangle selection.
      this.ignoreClickUntil = Date.now() + 300;
    }
    this.dragStart = null;
    this.dragMoved = false;
    this.dragRect.set(null);
    this.dragging.set(false);
    window.getSelection()?.removeAllRanges();
  }

  // --- trash ---------------------------------------------------------------

  protected async showTrash(): Promise<void> {
    this.trashMode.set(true);
    this.searchQuery.set('');
    this.searchView.set(null);
    this.clearSelection();
    this.loading.set(true);
    this.error.set('');
    try {
      this.trash.set(await this.api.trash());
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.loading.set(false);
    }
  }

  protected leaveTrash(): void {
    this.trashMode.set(false);
    this.trash.set(null);
    void this.loadHome();
  }

  protected async restoreFolder(folder: DriveFolder): Promise<void> {
    this.busy.set(true);
    try {
      await this.api.restoreFolder(folder.id);
      await this.showTrash();
      this.setOk(`Folder “${folder.name}” restored.`);
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  protected async restoreFile(file: DriveFile): Promise<void> {
    this.busy.set(true);
    try {
      await this.api.restoreFile(file.id);
      await this.showTrash();
      this.setOk(`“${file.name}” restored.`);
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  protected async purgeFolder(folder: DriveFolder): Promise<void> {
    if (!window.confirm(`Permanently delete “${folder.name}” and everything inside it?`)) return;
    this.busy.set(true);
    try {
      await this.api.purgeFolder(folder.id);
      await this.showTrash();
      this.setOk(`Folder “${folder.name}” permanently deleted.`);
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  protected async purgeFile(file: DriveFile): Promise<void> {
    if (!window.confirm(`Permanently delete “${file.name}”?`)) return;
    this.busy.set(true);
    try {
      await this.api.purgeFile(file.id);
      await this.showTrash();
      this.setOk(`“${file.name}” permanently deleted.`);
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  protected async emptyTrash(): Promise<void> {
    const t = this.trash();
    if (!t) return;
    const count = (t.folders?.length ?? 0) + (t.files?.length ?? 0);
    if (count === 0 || !window.confirm(`Permanently delete all ${count} items in the trash?`)) return;
    this.busy.set(true);
    try {
      for (const file of t.files ?? []) await this.api.purgeFile(file.id);
      for (const folder of t.folders ?? []) await this.api.purgeFolder(folder.id);
      await this.showTrash();
      this.setOk('Trash emptied.');
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  // --- versions ------------------------------------------------------------

  protected async showVersions(file: DriveFile): Promise<void> {
    this.versionsFile.set(file);
    this.versions.set([]);
    this.versionsLoading.set(true);
    this.error.set('');
    try {
      const result = await this.api.fileVersions(file.id);
      this.versionsFile.set(result.file);
      this.versions.set(result.versions ?? []);
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.versionsLoading.set(false);
    }
  }

  protected closeVersions(): void {
    this.versionsFile.set(null);
    this.versions.set([]);
  }

  protected async downloadVersion(file: DriveFile, version: DriveVersion): Promise<void> {
    this.busy.set(true);
    try {
      const blob = await this.api.blob(version.download_url);
      this.saveBlob(blob, `version-${version.id}-${file.name}`);
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  protected async restoreVersion(file: DriveFile, version: DriveVersion): Promise<void> {
    this.busy.set(true);
    this.error.set('');
    try {
      await this.api.restoreVersion(file.id, version.id);
      this.setOk(`“${file.name}” restored to the version from ${this.modifiedLabel(version.created_at)}.`);
      await this.showVersions(file);
      await this.refresh();
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  // --- search helpers -------------------------------------------------------

  protected openContainingFolder(folderID?: number | null): void {
    this.closeContext();
    this.trashMode.set(false);
    if (folderID && folderID > 0) {
      void this.open(folderID);
      return;
    }
    void this.goHome();
  }

  protected modifiedLabel(value: string): string {
    const date = new Date(value);
    if (Number.isNaN(date.getTime())) return '—';
    return date.toLocaleString();
  }
}

function previewKind(file: DriveFile): FilePreview['kind'] {
  const lowerName = file.name.toLowerCase();
  if (file.mime === 'application/pdf' || lowerName.endsWith('.pdf')) return 'pdf';
  // Browser file pickers may label CAD drawings as image/vnd.dxf or
  // image/vnd.dwg; they are documents for CADCraft, not previewable pictures.
  if (lowerName.endsWith('.dxf') || lowerName.endsWith('.dwg') || lowerName.endsWith('.dwt')) return 'other';
  if (file.mime.startsWith('image/')) return 'image';
  // Videos preview in a <video> element; match by mime and by extension because
  // a server may store a generic mime for a container the browser still plays.
  const videoExtensions = ['.mp4', '.m4v', '.mov', '.webm', '.ogv', '.mkv', '.avi', '.mts', '.m2ts', '.mpg', '.mpeg'];
  if (file.mime.startsWith('video/') || videoExtensions.some((ext) => file.name.toLowerCase().endsWith(ext))) {
    return 'video';
  }
  const textExtensions = ['.txt', '.md', '.csv', '.tsv', '.json', '.xml', '.yaml', '.yml', '.log', '.svg'];
  if (file.mime.startsWith('text/') || textExtensions.some((ext) => file.name.toLowerCase().endsWith(ext))) {
    return 'text';
  }
  return 'other';
}

// FILE_TYPES and MIME_TYPES name the file kinds the drive handles. Add an
// entry here when a new document type maps to a craft app or a preview; the
// fallback below keeps unknown files as "File" rather than a raw MIME value.
const FILE_TYPES: Record<string, string> = {
  lingantt: 'Gantt chart',
  scad: 'OpenSCAD model',
  mthc: 'MathCraft notebook',
  ecsch: 'ElectCraft schematic',
  lyx: 'LyX document',
  fc: 'FieldCraft model',
  fieldcraft: 'FieldCraft model',
  camproj: 'CamCraft project',
  blend: 'Blender scene',
  dwt: 'CAD drawing template',
  doc: 'Word document',
  docx: 'Word document',
  docm: 'Word document',
  dot: 'Word template',
  dotx: 'Word template',
  xls: 'Excel spreadsheet',
  xlsx: 'Excel spreadsheet',
  xlsm: 'Excel spreadsheet',
  xlt: 'Excel template',
  xltx: 'Excel template',
  csv: 'CSV spreadsheet',
  tsv: 'CSV spreadsheet',
  ppt: 'Presentation',
  pptx: 'Presentation',
  pps: 'Presentation',
  ppsx: 'Presentation',
  pot: 'Presentation template',
  potx: 'Presentation template',
  odt: 'OpenDocument text',
  ods: 'OpenDocument spreadsheet',
  odp: 'OpenDocument presentation',
  pdf: 'PDF document',
  rtf: 'Rich text document',
  txt: 'Text document',
  md: 'Markdown document',
  markdown: 'Markdown document',
  log: 'Text document',
  json: 'JSON file',
  xml: 'XML file',
  yaml: 'YAML file',
  yml: 'YAML file',
  html: 'HTML page',
  htm: 'HTML page',
  css: 'Stylesheet',
  js: 'JavaScript file',
  ts: 'TypeScript file',
  png: 'PNG image',
  jpg: 'JPEG image',
  jpeg: 'JPEG image',
  gif: 'GIF image',
  bmp: 'Bitmap image',
  webp: 'Web image',
  svg: 'SVG image',
  ico: 'Icon',
  mp4: 'Video',
  mov: 'Video',
  avi: 'Video',
  mkv: 'Video',
  webm: 'Video',
  mp3: 'Audio',
  wav: 'Audio',
  flac: 'Audio',
  ogg: 'Audio',
  m4a: 'Audio',
  zip: 'ZIP archive',
  tar: 'TAR archive',
  gz: 'Gzip archive',
  bz2: 'Bzip2 archive',
  xz: 'XZ archive',
  '7z': '7-Zip archive',
  rar: 'RAR archive',
  dxf: 'CAD drawing',
  dwg: 'CAD drawing',
  stl: '3D model',
  step: '3D model',
  stp: '3D model',
  eml: 'Email message',
  ics: 'Calendar',
  vcf: 'Contact card',
  exe: 'Executable',
  bin: 'Binary file',
};

const MIME_TYPES: Record<string, string> = {
  'application/pdf': 'PDF document',
  'application/zip': 'ZIP archive',
  'application/gzip': 'Gzip archive',
  'application/x-7z-compressed': '7-Zip archive',
  'application/x-rar-compressed': 'RAR archive',
  'application/x-tar': 'TAR archive',
  'application/json': 'JSON file',
  'application/xml': 'XML file',
  'application/rtf': 'Rich text document',
  'application/msword': 'Word document',
  'application/vnd.openxmlformats-officedocument.wordprocessingml.document': 'Word document',
  'application/vnd.ms-excel': 'Excel spreadsheet',
  'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet': 'Excel spreadsheet',
  'application/vnd.ms-powerpoint': 'Presentation',
  'application/vnd.openxmlformats-officedocument.presentationml.presentation': 'Presentation',
  'application/vnd.oasis.opendocument.text': 'OpenDocument text',
  'application/vnd.oasis.opendocument.spreadsheet': 'OpenDocument spreadsheet',
  'application/vnd.oasis.opendocument.presentation': 'OpenDocument presentation',
  'application/vnd.dxf': 'CAD drawing',
  'application/vnd.ms-visio.drawing': 'Visio drawing',
  'model/stl': '3D model',
  'model/step': '3D model',
  'application/x-blender': 'Blender scene',
  'text/plain': 'Text document',
  'text/markdown': 'Markdown document',
  'text/csv': 'CSV spreadsheet',
  'text/html': 'HTML page',
  'text/css': 'Stylesheet',
  'text/calendar': 'Calendar',
  'text/vcard': 'Contact card',
};

function craftAppIcon(app: CraftApp): string {
  return CRAFT_DOCUMENTS[app]?.icon ?? '📄';
}

function ensureCraftExtension(name: string, defaultName: string): string {
  const dot = defaultName.lastIndexOf('.');
  const ext = dot >= 0 ? defaultName.slice(dot) : '';
  if (!ext) return name;
  if (name.toLowerCase().endsWith(ext.toLowerCase())) return name;
  return name + ext;
}

function mimeFor(name: string): string {
  const ext = name.slice(name.lastIndexOf('.') + 1).toLowerCase();
  switch (ext) {
    case 'lingantt': return 'application/vnd.linchange.gantt+json';
    case 'scad': return 'text/plain';
    case 'mthc': return 'application/json';
    case 'ecsch': return 'application/x-electcraft-ecsch+json';
    case 'lyx': return 'text/plain';
    case 'fc': case 'fieldcraft': return 'application/octet-stream';
    case 'camproj': return 'application/json';
    case 'blend': return 'application/x-blender';
    case 'vsdx': return 'application/vnd.ms-visio.drawing';
    case 'openpcb': return 'application/json';
    case 'docx': return 'application/vnd.openxmlformats-officedocument.wordprocessingml.document';
    case 'xlsx': return 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet';
    case 'dxf': return 'application/dxf';
    case 'stl': return 'model/stl';
    case 'step': return 'model/step';
    case 'pdf': return 'application/pdf';
    case 'txt': return 'text/plain';
    case 'md': case 'markdown': return 'text/markdown';
    case 'csv': return 'text/csv';
    case 'json': return 'application/json';
    default: return 'application/octet-stream';
  }
}
