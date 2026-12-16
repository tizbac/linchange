import { AfterViewInit, ChangeDetectionStrategy, Component, ElementRef, OnDestroy, OnInit, inject, signal, viewChild } from '@angular/core';
import { ActivatedRoute, Router } from '@angular/router';
import { Subscription } from 'rxjs';
import { DomSanitizer, SafeResourceUrl } from '@angular/platform-browser';
import { FormsModule } from '@angular/forms';
import { AuthService } from '../core/auth/auth.service';
import { errorMessage } from '../core/http-error';
import { DriveFile, DriveFolder, DriveShare, DriveView, FilesApi } from '../core/files/files-api';
import { OrganizationApi, OrganizationGroup } from '../core/organization/organization-api';

interface FilePreview {
  file: DriveFile;
  kind: 'text' | 'image' | 'pdf' | 'other';
  text?: string;
  url?: string;
  // PDFs run in an iframe, a resource URL context Angular insists on trusting.
  trustedUrl?: SafeResourceUrl;
}

type CraftApp =
  | 'wordcraft'
  | 'gridcraft'
  | 'cadcraft'
  | 'deckcraft'
  | 'pdfcraft'
  | 'photocraft'
  | 'vectorcraft'
  | 'filmcraft'
  | 'lightcraft'
  | 'effectcraft'
  | 'designcraft'
  | 'figcraft'
  | 'texturecraft'
  | 'materialcraft'
  | 'soundcraft'
  | 'craft-anything'
  | 'solidcraft';

interface CraftEditor {
  file: DriveFile;
  app: CraftApp;
  src: string;
  // Sanitized once: binding a fresh SafeResourceUrl on every change-detection
  // cycle reloads the editor iframe and restarts the craft app.
  srcTrusted: SafeResourceUrl;
  dirty: boolean;
  ready: boolean;
  // A new document: create the drive file first, but let the craft app start
  // blank instead of asking it to parse an empty placeholder.
  fresh: boolean;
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
  imports: [FormsModule],
  template: `
    <main class="mx-auto max-w-6xl px-4 py-8 sm:px-6">
      <header class="mb-5 flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 class="text-2xl font-semibold tracking-tight text-slate-900">Files</h1>
          <p class="mt-1 text-sm text-slate-500">
            Your drive. Files share the mailbox quota with mail and can be shared with
            people, groups or a public link.
          </p>
        </div>
        <span class="rounded-full bg-slate-100 px-3 py-1 text-xs text-slate-600">
          Right-click for actions · drag files or folders here to upload
        </span>
      </header>

      @if (error()) { <p class="mb-4 rounded-lg bg-rose-50 px-3 py-2 text-sm text-rose-700">{{ error() }}</p> }
      @if (ok()) { <p class="mb-4 rounded-lg bg-emerald-50 px-3 py-2 text-sm text-emerald-700">{{ ok() }}</p> }
      @if (warnCraft()) {
        <p class="mb-4 rounded-lg bg-amber-50 px-3 py-2 text-sm text-amber-800">
          {{ warnCraft() }}
        </p>
      }

      <div class="flex flex-col gap-4 lg:flex-row lg:items-start">
        <aside class="w-full shrink-0 rounded-2xl bg-white shadow-sm ring-1 ring-slate-200 lg:w-64">
          <div class="px-3 py-3">
            <h2 class="text-xs font-semibold uppercase tracking-wide text-slate-500">Favorites</h2>
            <ul class="mt-1 space-y-0.5">
              <li class="rounded px-1 py-1 hover:bg-slate-50">
                <button type="button" (click)="goHome()" class="flex w-full min-w-0 cursor-pointer items-center gap-1 text-left text-sm text-slate-700">
                  <span aria-hidden="true">🏠</span><span class="truncate">Home</span>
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
              @if (favoritesEmpty()) { <li class="px-1 py-1 text-xs text-slate-400">Star a folder or file to keep it here.</li> }
            </ul>
          </div>
          <div class="border-t border-slate-100 px-3 py-3">
            <h2 class="text-xs font-semibold uppercase tracking-wide text-slate-500">Shared with me</h2>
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
              @if (sharedEmpty()) { <li class="px-1 py-1 text-xs text-slate-400">Nothing shared with you yet.</li> }
            </ul>
          </div>
        </aside>
        <div class="min-w-0 flex-1">
          @if (loading()) {
        <p class="text-sm text-slate-500">Loading files…</p>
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
              <p class="text-sm font-medium text-brand-800">Drop files or folders to upload</p>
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
                <button type="button" (click)="clearSearch()" class="rounded px-2 py-1 text-brand-700 hover:bg-slate-100">Clear</button>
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
                placeholder="Search drive"
                class="w-56 rounded-lg border border-slate-300 px-3 py-1.5 text-sm"
              />
              <div class="inline-flex overflow-hidden rounded-lg border border-slate-300">
                <button type="button" (click)="viewMode.set('list')" class="px-2 py-1.5 text-sm" [class.bg-brand-50]="viewMode() === 'list'">List</button>
                <button type="button" (click)="viewMode.set('grid')" class="px-2 py-1.5 text-sm" [class.bg-brand-50]="viewMode() === 'grid'">Grid</button>
              </div>
              <div class="relative">
                <button type="button" (click)="newMenu.update((open) => !open)" [disabled]="busy() || v.level !== 'write'"
                  class="rounded-lg border border-slate-300 px-3 py-1.5 text-sm text-slate-700 hover:bg-slate-50 disabled:opacity-50">New ▾</button>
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
                Upload
                <input type="file" class="hidden" (change)="upload($event)" [disabled]="busy() || v.level !== 'write'" />
              </label>
              <button type="button" (click)="toggleShare(v.folder)" class="rounded-lg border border-slate-300 px-3 py-1.5 text-sm text-slate-700 hover:bg-slate-50">
                {{ shareOpen() ? 'Hide shares' : 'Share' }}
              </button>
            </div>
          </div>

          @if (shareOpen() && shareTarget()) {
            <div class="border-b border-slate-100 bg-slate-50/60 px-4 py-4">
              <h2 class="text-sm font-semibold text-slate-800">Share “{{ shareTarget()!.name }}”</h2>
              <p class="mt-1 text-xs text-slate-500">A share covers this folder and everything under it. Public links are read-only.</p>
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
                      @if (share.url) { <button type="button" (click)="copyLink(share.url)" class="text-xs text-brand-700 hover:underline">Copy link</button> }
                      <button type="button" (click)="removeShare(share)" class="text-xs text-rose-600 hover:underline">Remove</button>
                    </span>
                  </li>
                } @empty { <li class="py-2 text-sm text-slate-500">Not shared yet.</li> }
              </ul>
              <div class="mt-3 flex flex-wrap items-end gap-2">
                <label class="block">
                  <span class="mb-1 block text-xs font-medium text-slate-600">Person</span>
                  <input [(ngModel)]="shareAddress" name="shareAddress" placeholder="colleague@example.com"
                    class="w-72 rounded-lg border border-slate-300 px-3 py-1.5 text-sm" />
                </label>
                <label class="block">
                  <span class="mb-1 block text-xs font-medium text-slate-600">Access</span>
                  <select [(ngModel)]="shareLevel" name="shareLevel" class="rounded-lg border border-slate-300 px-2 py-1.5 text-sm">
                    <option value="read">Read</option><option value="write">Read and write</option>
                  </select>
                </label>
                <button type="button" (click)="sharePerson()" [disabled]="busy() || !shareAddress.trim()"
                  class="rounded-lg bg-slate-800 px-3 py-1.5 text-sm text-white disabled:opacity-50">Share with person</button>
                @if (groups().length) {
                  <label class="block">
                    <span class="mb-1 block text-xs font-medium text-slate-600">Group</span>
                    <select [(ngModel)]="shareGroupID" name="shareGroupID" class="rounded-lg border border-slate-300 px-2 py-1.5 text-sm">
                      <option [ngValue]="0">Choose a group</option>
                      @for (g of groups(); track g.id) { <option [ngValue]="g.id">{{ g.everyone ? 'Everyone' : g.name }}</option> }
                    </select>
                  </label>
                  <button type="button" (click)="shareGroup()" [disabled]="busy() || !shareGroupID"
                    class="rounded-lg bg-slate-800 px-3 py-1.5 text-sm text-white disabled:opacity-50">Share with group</button>
                }
                <button type="button" (click)="createLink()" [disabled]="busy()"
                  class="rounded-lg border border-slate-300 px-3 py-1.5 text-sm text-slate-700 hover:bg-white disabled:opacity-50">Create public link</button>
              </div>
            </div>
          }

          @if (displayFolders().length === 0 && displayFiles().length === 0 && !parentFolder(v)) {
            <p class="px-4 py-8 text-center text-sm text-slate-400">
              {{ searchQuery() ? 'No match in this drive.' : 'This folder is empty. Upload a file or create a folder.' }}
            </p>
          } @else if (viewMode() === 'list') {
            <table class="w-full">
              <thead class="border-b border-slate-100 bg-slate-50">
                <tr>
                  <th class="px-4 py-2 text-left text-xs font-semibold uppercase text-slate-500">Name</th>
                  <th class="px-4 py-2 text-left text-xs font-semibold uppercase text-slate-500">Type</th>
                  <th class="px-4 py-2 text-left text-xs font-semibold uppercase text-slate-500">Size</th>
                  <th class="px-4 py-2 text-right text-xs font-semibold uppercase text-slate-500">Actions</th>
                </tr>
              </thead>
              <tbody class="divide-y divide-slate-100">
                @if (parentFolder(v); as up) {
                  <tr class="cursor-pointer hover:bg-slate-50" (click)="open(up.id)">
                    <td class="px-4 py-2">
                      <span class="flex items-center gap-2 text-left text-sm font-medium text-slate-800">
                        <span aria-hidden="true">⬆️</span> ..
                      </span>
                    </td>
                    <td class="px-4 py-2 text-sm text-slate-500">Upper level</td>
                    <td class="px-4 py-2 text-sm text-slate-400">—</td>
                    <td class="px-4 py-2 text-sm text-slate-400">{{ up.name }}</td>
                  </tr>
                }
                @for (folder of displayFolders(); track folder.id) {
                  <tr class="cursor-pointer hover:bg-slate-50" (click)="open(folder.id)" (contextmenu)="openContext($event, folder, undefined)">
                    <td class="px-4 py-2">
                      <span class="flex items-center gap-2 text-left text-sm font-medium text-slate-800">
                        <span aria-hidden="true">📁</span> {{ folder.name }}
                      </span>
                    </td>
                    <td class="px-4 py-2 text-sm text-slate-500">Folder</td>
                    <td class="px-4 py-2 text-sm text-slate-400">—</td>
                    <td class="px-4 py-2 text-right text-sm">
                      <button type="button" (click)="$event.stopPropagation(); openActionMenu($event, folder, undefined)"
                        class="cursor-pointer rounded-lg border border-slate-300 px-2 py-1 text-sm text-slate-600 hover:bg-slate-50">Actions ▾</button>
                    </td>
                  </tr>
                }
                @for (file of displayFiles(); track file.id) {
                  <tr class="cursor-pointer hover:bg-slate-50" (click)="openFile(file)" (contextmenu)="openContext($event, undefined, file)">
                    <td class="px-4 py-2">
                      <span class="flex items-center gap-2 text-left text-sm text-slate-800">
                        <span aria-hidden="true">{{ fileIcon(file) }}</span> {{ file.name }}
                      </span>
                    </td>
                    <td class="px-4 py-2 text-sm text-slate-500">{{ fileTypeLabel(file) }}</td>
                    <td class="px-4 py-2 text-sm text-slate-500">{{ human(file.size) }}</td>
                    <td class="px-4 py-2 text-right text-sm">
                      <button type="button" (click)="$event.stopPropagation(); openActionMenu($event, undefined, file)"
                        class="cursor-pointer rounded-lg border border-slate-300 px-2 py-1 text-sm text-slate-600 hover:bg-slate-50">Actions ▾</button>
                    </td>
                  </tr>
                }
              </tbody>
            </table>
          } @else {
            <div class="grid grid-cols-3 gap-2 p-3 sm:grid-cols-4 lg:grid-cols-6">
              @if (parentFolder(v); as up) {
                <button type="button" (click)="open(up.id)"
                  class="flex min-h-24 w-full cursor-pointer flex-col items-start gap-1 rounded-xl border border-slate-200 bg-white p-2 text-left hover:border-brand-300 hover:bg-brand-50/40">
                  <span class="text-xl" aria-hidden="true">⬆️</span>
                  <span class="line-clamp-2 break-words text-sm font-medium leading-tight text-slate-800">..</span>
                  <span class="text-xs text-slate-500">Upper level</span>
                </button>
              }
              @for (folder of displayFolders(); track folder.id) {
                <button type="button" (click)="open(folder.id)" (contextmenu)="openContext($event, folder, undefined)"
                  class="flex min-h-24 w-full cursor-pointer flex-col items-start gap-1 rounded-xl border border-slate-200 bg-white p-2 text-left hover:border-brand-300 hover:bg-brand-50/40">
                  <span class="text-xl" aria-hidden="true">📁</span>
                  <span class="line-clamp-2 break-words text-sm font-medium leading-tight text-slate-800">{{ folder.name }}</span>
                  <span class="text-xs text-slate-500">Folder</span>
                </button>
              }
              @for (file of displayFiles(); track file.id) {
                <button type="button" (click)="openFile(file)" (contextmenu)="openContext($event, undefined, file)"
                  class="flex min-h-24 w-full cursor-pointer flex-col items-start gap-1 rounded-xl border border-slate-200 bg-white p-2 text-left hover:border-brand-300 hover:bg-brand-50/40">
                  <span class="text-xl" aria-hidden="true">{{ fileIcon(file) }}</span>
                  <span class="line-clamp-2 break-words text-sm font-medium leading-tight text-slate-800">{{ file.name }}</span>
                  <span class="text-xs text-slate-500">{{ human(file.size) }}</span>
                </button>
              }
            </div>
          }

          <div class="border-t border-slate-100 px-4 py-3">
            @if (v.quota; as q) {
              <div class="flex items-center justify-between gap-3 text-xs text-slate-500">
                <span>Storage shared with mail</span>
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
              WebDAV: connect with your account address and an application password at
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
            @if (menu.folder) {
              <button type="button" (click)="open(menu.folder.id); closeContext()" class="block w-full px-3 py-1.5 text-left text-sm hover:bg-slate-50">Open</button>
              <button type="button" (click)="zipFolder(menu.folder); closeContext()" class="block w-full px-3 py-1.5 text-left text-sm hover:bg-slate-50">Download as ZIP</button>
              <button type="button" (click)="toggleFavoriteFolder(menu.folder); closeContext()" class="block w-full px-3 py-1.5 text-left text-sm hover:bg-slate-50">
                {{ menu.folder.favorite ? 'Remove from favorites' : 'Add to favorites' }}
              </button>
              <button type="button" (click)="shareFolder(menu.folder); closeContext()" class="block w-full px-3 py-1.5 text-left text-sm hover:bg-slate-50">Share</button>
              <button type="button" (click)="renameFolder(menu.folder); closeContext()" class="block w-full px-3 py-1.5 text-left text-sm hover:bg-slate-50">Rename</button>
              <button type="button" (click)="deleteFolder(menu.folder); closeContext()" class="block w-full px-3 py-1.5 text-left text-sm text-rose-700 hover:bg-rose-50">Delete</button>
            }
            @if (menu.file) {
              <button type="button" (click)="preview(menu.file); closeContext()" class="block w-full px-3 py-1.5 text-left text-sm hover:bg-slate-50">Preview</button>
              <button type="button" (click)="download(menu.file); closeContext()" class="block w-full px-3 py-1.5 text-left text-sm hover:bg-slate-50">Download</button>
              <button type="button" (click)="toggleFavoriteFile(menu.file); closeContext()" class="block w-full px-3 py-1.5 text-left text-sm hover:bg-slate-50">
                {{ menu.file.favorite ? 'Remove from favorites' : 'Add to favorites' }}
              </button>
              @if (menu.file.craft_app) {
                <button type="button" (click)="openCraft(menu.file); closeContext()" class="block w-full px-3 py-1.5 text-left text-sm hover:bg-slate-50">Open in {{ craftLabel(menu.file) }}</button>
                <button type="button" (click)="openCraftNewWindow(menu.file); closeContext()" class="block w-full px-3 py-1.5 text-left text-sm hover:bg-slate-50">Open in {{ craftLabel(menu.file) }} in new window</button>
              }
              <button type="button" (click)="shareFolderFor(menu.file.folder_id); closeContext()" class="block w-full px-3 py-1.5 text-left text-sm hover:bg-slate-50">Share</button>
              <button type="button" (click)="renameFile(menu.file); closeContext()" class="block w-full px-3 py-1.5 text-left text-sm hover:bg-slate-50">Rename</button>
              <button type="button" (click)="deleteFile(menu.file); closeContext()" class="block w-full px-3 py-1.5 text-left text-sm text-rose-700 hover:bg-rose-50">Delete</button>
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
                <button type="button" (click)="previewFile.set(null)" class="rounded px-2 py-1 text-sm text-slate-500 hover:bg-slate-100">Close</button>
              </div>
            </div>
            @if (preview.kind === 'text') { <pre class="whitespace-pre-wrap rounded-lg bg-slate-50 p-3 text-sm text-slate-800">{{ preview.text }}</pre> }
            @else if (preview.kind === 'image') { <img [src]="preview.url" alt="{{ preview.file.name }}" class="mx-auto max-h-[70vh] object-contain" /> }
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

      @if (editor(); as ed) {
        <div class="fixed inset-0 z-50 flex flex-col bg-white">
          <header class="flex items-center justify-between gap-3 border-b border-slate-200 px-4 py-2">
            <div class="min-w-0">
              <p class="truncate text-sm font-semibold text-slate-900">{{ ed.file.name }}</p>
              <p class="text-xs text-slate-500">{{ craftName(ed.app) }} · {{ ed.dirty ? 'unsaved changes' : 'saved' }}</p>
            </div>
            <div class="flex items-center gap-2">
              <button type="button" (click)="openEditorNewWindow()" class="rounded-lg border border-slate-300 px-3 py-1.5 text-sm text-slate-700 hover:bg-slate-50">Open in new window</button>
              <button type="button" (click)="closeEditor()" class="rounded-lg bg-slate-800 px-3 py-1.5 text-sm text-white hover:bg-slate-900">Close</button>
            </div>
          </header>
          <!-- The craft apps are same-origin, trusted pages and talk to the host
               through the bridge, so they are not sandboxed. A sandbox with both
               allow-scripts and allow-same-origin is pointless anyway and only
               produces a browser warning. -->
          <iframe
            #craftFrame
            [src]="ed.srcTrusted"
            title="{{ craftName(ed.app) }}"
            class="h-full w-full flex-1 border-0"
            allow="fullscreen; clipboard-read; clipboard-write"
          ></iframe>
        </div>
      }
    </main>
  `,
})
export class FilesComponent implements OnInit, AfterViewInit, OnDestroy {
  private readonly api = inject(FilesApi);
  private readonly orgApi = inject(OrganizationApi);
  private readonly auth = inject(AuthService);
  private readonly craftFrame = viewChild<ElementRef<HTMLIFrameElement>>('craftFrame');
  private readonly sanitizer = inject(DomSanitizer);
  private readonly router = inject(Router);
  private readonly route = inject(ActivatedRoute);

  protected readonly view = signal<DriveView | null>(null);
  protected readonly searchView = signal<DriveView | null>(null);
  protected readonly searchQuery = signal('');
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
  protected readonly contextMenu = signal<ContextMenu | null>(null);
  protected readonly viewMode = signal<'list' | 'grid'>('list');
  protected readonly dropActive = signal(false);
  protected readonly dropBusy = signal(false);
  protected readonly dropProgress = signal(0);
  protected readonly dropTotal = signal(0);
  protected readonly newMenu = signal(false);
  protected readonly craftMenu: Array<{ app: CraftApp; label: string; icon: string }> = Object.entries(CRAFT_DOCUMENTS).map(
    ([app, spec]) => ({ app: app as CraftApp, label: spec.label, icon: craftAppIcon(app as CraftApp) }),
  );

  protected searchText = '';
  private searchTimer: ReturnType<typeof setTimeout> | null = null;
  private autosaveTimer: ReturnType<typeof setInterval> | null = null;
  private routeSub?: Subscription;
  // -1 forces the first query-param emission to load the route folder.
  private currentFolderID = -1;

  protected shareAddress = '';
  protected shareLevel: 'read' | 'write' = 'read';
  protected shareGroupID = 0;

  async ngOnInit(): Promise<void> {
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
    window.addEventListener('message', this.onEditorMessage);
  }

  ngAfterViewInit(): void {
    // The iframe is replaced when an editor opens; the listener is on window,
    // so there is nothing to attach here.
  }

  ngOnDestroy(): void {
    window.removeEventListener('message', this.onEditorMessage);
    this.routeSub?.unsubscribe();
    this.stopAutosave();
    if (this.searchTimer) clearTimeout(this.searchTimer);
  }

  private async applyFolder(folderID: number): Promise<void> {
    if (folderID > 0) {
      await this.run(() => this.api.browse(folderID));
      return;
    }
    await this.loadHome();
  }

  protected async loadHome(): Promise<void> {
    await this.run(() => this.api.home());
  }

  private async run(load: () => Promise<DriveView>): Promise<void> {
    this.loading.set(true);
    this.error.set('');
    try {
      this.view.set(await load());
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.loading.set(false);
    }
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
    await this.run(() => this.api.browse(current.folder.id));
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
      const res = await this.api.search(q);
      this.searchQuery.set(q);
      this.searchView.set(res);
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.loading.set(false);
    }
  }

  protected clearSearch(): void {
    this.searchText = '';
    this.searchQuery.set('');
    this.searchView.set(null);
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
      const backend = await this.gpuBackend();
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
        this.ok.set(`“${created.name}” created. Open it to edit.`);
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
      this.ok.set(`Folder “${name.trim()}” created.`);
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
    this.ok.set('');
    try {
      await this.api.upload(current.folder.id, file);
      this.ok.set(`“${file.name}” uploaded.`);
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
    const items = Array.from(transfer.items).filter((item) => item.kind === 'file');
    if (items.length > 0) {
      for (const item of items) {
        const withEntry = item as DataTransferItem & {
          webkitGetAsEntry?: () => FileSystemEntry | null;
        };
        const entry = withEntry.webkitGetAsEntry?.();
        if (entry) {
          const node = await this.readDropEntry(entry);
          if (node) roots.push(node);
        } else {
          const file = item.getAsFile();
          if (file) roots.push({ name: file.name, file });
        }
      }
    } else {
      for (const file of Array.from(transfer.files)) {
        roots.push({ name: file.name, file });
      }
    }
    if (roots.length === 0) return;

    const total = this.countDropFiles(roots);
    this.error.set('');
    this.ok.set('');
    this.busy.set(true);
    this.dropBusy.set(true);
    this.dropProgress.set(0);
    this.dropTotal.set(total);
    try {
      for (const node of roots) {
        await this.uploadDropNode(node, current.folder.id);
      }
      this.ok.set(`Uploaded ${total} file${total === 1 ? '' : 's'} and their folders to “${current.folder.name}”.`);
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
    }
    return 'Craft';
  }

  // openFile opens a craft document in its editor when the optional package
  // is installed, and falls back to the inline preview for everything else.
  protected openFile(file: DriveFile): void {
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
    this.ok.set('');
    try {
      const blob = await this.api.folderZip(folder.id);
      this.saveBlob(blob, `${folder.name}.zip`);
      this.ok.set(`“${folder.name}.zip” downloaded.`);
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  protected async preview(file: DriveFile): Promise<void> {
    this.error.set('');
    try {
      const blob = await this.api.download(file.id);
      const kind = previewKind(file);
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
    // URLSearchParams encodes the value once; encoding it here as well would
    // store the escaped form as the author name in the craft app.
    params.set('author', this.auth.user() ?? '');
    if (backend === 'webgl2' && file.craft_app !== 'solidcraft') params.set('webgl', '1');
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
    const backend = await this.gpuBackend();
    if (backend === 'none') {
      this.error.set(
        `${this.craftName(file.craft_app)} needs WebGL2 or WebGPU, but this browser refused both. Enable hardware acceleration (or try a browser with WebGL2) to edit the file, or download it and use the desktop app.`,
      );
      return;
    }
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
    const backend = document.createElement('canvas').getContext('webgl2') ? 'webgl2' : 'webgpu';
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
    if (ed.dirty) {
      // Closing with unsaved changes saves them into the drive first.
      const requested = await this.requestCraftSave(ed);
      if (requested) {
        await new Promise((resolve) => setTimeout(resolve, 1200));
      } else if (!window.confirm('The editor reports unsaved changes. Close anyway?')) {
        return;
      }
    }
    this.stopAutosave();
    this.editor.set(null);
  }

  private startAutosave(): void {
    this.stopAutosave();
    // The craft app's own control channel saves the active document; the host
    // bridge then writes the bytes back into the drive.
    this.autosaveTimer = setInterval(() => {
      const ed = this.editor();
      if (ed && ed.dirty && ed.app !== 'solidcraft') void this.requestCraftSave(ed);
    }, 30_000);
  }

  private stopAutosave(): void {
    if (this.autosaveTimer) {
      clearInterval(this.autosaveTimer);
      this.autosaveTimer = null;
    }
  }

  // requestCraftSave asks the app to save through its control channel. The
  // save message then reaches saveFromEditor, which stores it in the drive.
  private async requestCraftSave(ed: CraftEditor): Promise<boolean> {
    const frame = this.craftFrame()?.nativeElement;
    if (!frame?.contentWindow || ed.app === 'solidcraft') return false;
    const api = (frame.contentWindow as unknown as Record<string, { execute?: (command: string, params: object) => Promise<unknown> } | undefined>)[ed.app];
    if (!api?.execute) return false;
    try {
      await api.execute('file.save', {});
      return true;
    } catch {
      return false;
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
        break;
      case 'save':
        void this.saveFromEditor(ed, event.data);
        break;
      case 'dirty': {
        const current = this.editor();
        if (current) this.editor.set({ ...current, dirty: Boolean(event.data?.dirty) });
        break;
      }
      case 'failed':
        this.error.set(String(event.data?.error ?? `${this.craftName(ed.app)} could not start.`));
        break;
    }
  };

  private async sendFileToEditor(ed: CraftEditor): Promise<void> {
    const frame = this.craftFrame()?.nativeElement;
    if (!frame || !frame.contentWindow) return;
    if (ed.fresh) {
      // The app shows its start screen and creates its own blank document.
      const current = this.editor();
      if (current) this.editor.set({ ...current, ready: true });
      return;
    }
    try {
      const blob = await this.api.download(ed.file.id);
      const bytes = await blob.arrayBuffer();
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
        saved = await this.api.replace(ed.file.id, blob);
      } else if (sameName) {
        saved = await this.api.replace(sameName.id, blob);
      } else {
        const file = new File([blob], name, { type: blob.type });
        saved = await this.api.upload(ed.file.folder_id, file);
      }
      const updated = this.editor();
      if (updated) this.editor.set({ ...updated, file: { ...saved, name: storedName }, dirty: false });
      this.ok.set(`“${saved.name}” saved to the drive.`);
      await this.refresh();
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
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
    this.shareOpen.set(true);
    await this.loadShares(folder.id);
  }

  protected async shareFolder(folder: DriveFolder): Promise<void> {
    await this.toggleShare(folder);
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

  protected async sharePerson(): Promise<void> {
    const target = this.shareTarget();
    const address = this.shareAddress.trim();
    if (!target) return;
    this.busy.set(true);
    try {
      await this.api.shareUser(target.id, address, this.shareLevel);
      this.shareAddress = '';
      await this.loadShares(target.id);
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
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
      this.ok.set('Public link created. Anyone holding it can browse and download.');
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  protected copyLink(url: string): void {
    void navigator.clipboard.writeText(new URL(url, window.location.origin).toString());
    this.ok.set('Public link copied.');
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
      this.ok.set(`Folder “${folder.name}” deleted.`);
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

  protected async deleteFile(file: DriveFile): Promise<void> {
    if (!window.confirm(`Delete “${file.name}”?`)) return;
    this.busy.set(true);
    try {
      await this.api.deleteFile(file.id);
      this.ok.set(`“${file.name}” deleted; the mailbox quota was released.`);
      await this.refresh();
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }
}

function previewKind(file: DriveFile): FilePreview['kind'] {
  if (file.mime === 'application/pdf' || file.name.toLowerCase().endsWith('.pdf')) return 'pdf';
  if (file.mime.startsWith('image/')) return 'image';
  const textExtensions = ['.txt', '.md', '.csv', '.tsv', '.json', '.xml', '.yaml', '.yml', '.log', '.svg'];
  if (file.mime.startsWith('text/') || textExtensions.some((ext) => file.name.toLowerCase().endsWith(ext))) {
    return 'text';
  }
  return 'other';
}

const CRAFT_DOCUMENTS: Record<CraftApp, { label: string; defaultName: string; mime: string; template?: string }> = {
  wordcraft: {
    label: 'WordCraft document',
    defaultName: 'Document.docx',
    mime: 'application/vnd.openxmlformats-officedocument.wordprocessingml.document',
    template: 'craft-templates/wordcraft.docx',
  },
  gridcraft: {
    label: 'GridCraft spreadsheet',
    defaultName: 'Spreadsheet.xlsx',
    mime: 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet',
    template: 'craft-templates/gridcraft.xlsx',
  },
  cadcraft: {
    label: 'CADCraft drawing',
    defaultName: 'Drawing.dxf',
    mime: 'application/dxf',
    template: 'craft-templates/cadcraft.dxf',
  },
  deckcraft: {
    label: 'DeckCraft presentation',
    defaultName: 'Presentation.pptx',
    mime: 'application/vnd.openxmlformats-officedocument.presentationml.presentation',
  },
  pdfcraft: {
    label: 'PdfCraft document',
    defaultName: 'Document.pdf',
    mime: 'application/pdf',
    template: 'craft-templates/pdfcraft.pdf',
  },
  photocraft: {
    label: 'PhotoCraft image',
    defaultName: 'Image.psd',
    mime: 'image/vnd.adobe.photoshop',
  },
  vectorcraft: {
    label: 'VectorCraft artwork',
    defaultName: 'Artwork.vectorcraft',
    mime: 'application/json',
  },
  filmcraft: {
    label: 'FilmCraft project',
    defaultName: 'Project.fcproj',
    mime: 'application/json',
  },
  lightcraft: {
    label: 'LightCraft library',
    defaultName: 'Library.lightcraft',
    mime: 'application/json',
  },
  effectcraft: {
    label: 'EffectCraft composition',
    defaultName: 'Composition.ecproj',
    mime: 'application/json',
  },
  designcraft: {
    label: 'DesignCraft document',
    defaultName: 'Document.designcraft',
    mime: 'application/json',
  },
  figcraft: {
    label: 'FigCraft design',
    defaultName: 'Design.figcraft',
    mime: 'application/json',
  },
  texturecraft: {
    label: 'TextureCraft texture',
    defaultName: 'Texture.texturecraft',
    mime: 'application/octet-stream',
  },
  materialcraft: {
    label: 'MaterialCraft material',
    defaultName: 'Material.sbs',
    mime: 'application/json',
  },
  soundcraft: {
    label: 'SoundCraft session',
    defaultName: 'Session.soundcraft',
    mime: 'application/octet-stream',
  },
  'craft-anything': {
    label: 'Craft Anything project',
    defaultName: 'Project.craftanything',
    mime: 'application/json',
  },
  solidcraft: {
    label: 'SolidCraft model',
    defaultName: 'Model.scad',
    mime: 'application/octet-stream',
  },
};

// FILE_TYPES and MIME_TYPES name the file kinds the drive handles. Add an
// entry here when a new document type maps to a craft app or a preview; the
// fallback below keeps unknown files as "File" rather than a raw MIME value.
const FILE_TYPES: Record<string, string> = {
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
  scad: '3D model',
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
  'model/stl': '3D model',
  'model/step': '3D model',
  'text/plain': 'Text document',
  'text/markdown': 'Markdown document',
  'text/csv': 'CSV spreadsheet',
  'text/html': 'HTML page',
  'text/css': 'Stylesheet',
  'text/calendar': 'Calendar',
  'text/vcard': 'Contact card',
};

const CRAFT_ICONS: Record<CraftApp, string> = {
  wordcraft: '📝',
  gridcraft: '📊',
  cadcraft: '📐',
  deckcraft: '📽️',
  pdfcraft: '📕',
  photocraft: '🖼️',
  vectorcraft: '🎨',
  filmcraft: '🎞️',
  lightcraft: '📷',
  effectcraft: '✨',
  designcraft: '📰',
  figcraft: '🧩',
  texturecraft: '🖌️',
  materialcraft: '🧱',
  soundcraft: '🎵',
  'craft-anything': '🛠️',
  solidcraft: '🧊',
};

function craftAppIcon(app: CraftApp): string {
  return CRAFT_ICONS[app] ?? '📄';
}

function mimeFor(name: string): string {
  const ext = name.slice(name.lastIndexOf('.') + 1).toLowerCase();
  switch (ext) {
    case 'docx': return 'application/vnd.openxmlformats-officedocument.wordprocessingml.document';
    case 'xlsx': return 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet';
    case 'dxf': return 'application/dxf';
    case 'stl': return 'model/stl';
    case 'step': return 'model/step';
    case 'pdf': return 'application/pdf';
    case 'txt': case 'md': return 'text/plain';
    case 'csv': return 'text/csv';
    case 'json': return 'application/json';
    default: return 'application/octet-stream';
  }
}
