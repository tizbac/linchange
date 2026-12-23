import {
  ChangeDetectionStrategy,
  Component,
  ElementRef,
  OnDestroy,
  OnInit,
  effect,
  inject,
  signal,
  untracked,
  viewChild,
} from '@angular/core';
import { ActivatedRoute, Router, RouterLink } from '@angular/router';
import { gantt } from 'dhtmlx-gantt';
import { OrganizationApi, OrganizationGroup } from '../core/organization/organization-api';
import { DriveFile, FileConflictError, FilesApi, WritableFolder } from '../core/files/files-api';
import {
  GanttApi,
  GanttChart,
  GanttConflictError,
  GanttShare,
} from '../core/gantt/gantt-api';
import { errorMessage } from '../core/http-error';

@Component({
  selector: 'app-gantt-editor',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [RouterLink],
  template: `
    <main class="mx-auto max-w-6xl px-4 py-6 sm:px-6">
      <header class="flex flex-wrap items-center justify-between gap-3">
        <div class="min-w-0 flex-1">
          @if (fileMode()) {
            <a routerLink="/files" class="text-sm font-medium text-brand-700 hover:underline" i18n="@@gantt.backFiles">← Files</a>
          } @else {
            <a routerLink="/apps/gantt" class="text-sm font-medium text-brand-700 hover:underline" i18n="@@gantt.backCharts">← Gantt Charts</a>
          }
          @if (chart(); as c) {
            <div class="mt-1 flex flex-wrap items-center gap-2">
              <input
                type="text"
                [value]="name()"
                (input)="name.set($any($event.target).value); markDirty()"
                [disabled]="fileMode() || !c.canWrite"
                class="min-w-0 max-w-md flex-1 rounded-lg border border-slate-300 px-3 py-1.5 text-lg font-semibold text-slate-900 disabled:border-transparent disabled:bg-transparent"
              />
              @if (fileMode()) {
                <span class="rounded-full bg-violet-50 px-2 py-0.5 text-xs font-medium text-violet-700" i18n="@@gantt.linganttFile">.lingantt file</span>
              } @else {
                <span class="rounded-full bg-slate-100 px-2 py-0.5 text-xs font-medium text-slate-600">{{ roleLabel(c) }}</span>
              }
              @if (dirty()) { <span class="rounded-full bg-amber-100 px-2 py-0.5 text-xs font-medium text-amber-700" i18n="@@gantt.unsaved">Unsaved changes</span> }
              @if (!fileMode()) { <span class="text-xs text-slate-400">rev {{ c.revision }}</span> }
            </div>
          }
        </div>
        @if (chart(); as c) {
          <div class="flex flex-wrap items-center gap-2">
            @if (c.canWrite) {
              <button type="button" (click)="save()" [disabled]="busy() || !dirty()" data-testid="gantt-save" class="rounded-lg bg-brand-600 px-4 py-2 text-sm font-semibold text-white hover:bg-brand-700 disabled:opacity-40">
                {{ saveLabel() }}
              </button>
            }
            @if (!fileMode()) {
              <button type="button" (click)="openSaveToFiles()" [disabled]="busy()" data-testid="gantt-save-to-files" class="rounded-lg border border-slate-300 px-3 py-2 text-sm font-medium text-slate-700 hover:bg-slate-50" i18n="@@gantt.saveToFiles" i18n="@@gantt.confirmSaveToFiles">Save to Files</button>
            }
            @if (!fileMode() && c.accessLevel === 'owner') {
              <button type="button" (click)="deleteChart()" class="rounded-lg border border-rose-200 px-3 py-2 text-sm font-medium text-rose-600 hover:bg-rose-50" i18n="@@gantt.delete">Delete</button>
            }
          </div>
        }
      </header>

      @if (error()) { <p class="mt-3 rounded-lg bg-rose-50 px-3 py-2 text-sm text-rose-700" data-testid="gantt-error">{{ error() }}</p> }
      @if (note()) { <p class="mt-3 rounded-lg bg-emerald-50 px-3 py-2 text-sm text-emerald-700">{{ note() }}</p> }

      @if (loading()) {
        <p class="mt-6 text-sm text-slate-500" i18n="@@gantt.loading">Loading chart…</p>
      } @else {
        <section class="mt-4 overflow-hidden rounded-2xl border border-slate-200 bg-white shadow-sm">
          <div #ganttHost id="gantt_here" class="h-[560px] w-full"></div>
        </section>

        @if (chart(); as c) {
          @if (fileMode()) {
            <p class="mt-4 rounded-xl border border-slate-200 bg-white px-4 py-3 text-xs text-slate-500 shadow-sm">
              <span i18n="@@gantt.fileNote">This is a .lingantt document in Files. Sharing and access follow the folder it lives in.</span>
            </p>
          }
          @if (!fileMode() && c.accessLevel === 'owner') {
            <section class="mt-5 rounded-2xl border border-slate-200 bg-white p-5 shadow-sm">
              <h2 class="text-base font-semibold text-slate-900" i18n="@@gantt.sharing">Sharing</h2>
              <p class="mt-0.5 text-xs text-slate-500" i18n="@@gantt.sharingNote">Share inside the organization with read access or edit (write) access.</p>
              <div class="mt-3 flex flex-wrap items-end gap-2">
                <label class="block text-xs font-medium text-slate-500"><span i18n="@@gantt.shareWith">Share with</span>
                  <select [value]="shareKind()" (change)="shareKind.set($any($event.target).value)" class="mt-1 block rounded-lg border border-slate-300 bg-white px-2 py-1.5 text-sm">
                    <option value="user" i18n="@@gantt.localUser">Local user</option>
                    <option value="group" i18n="@@gantt.organizationGroup">Organization group</option>
                  </select>
                </label>
                @if (shareKind() === 'user') {
                  <label class="block min-w-52 flex-1 text-xs font-medium text-slate-500"><span i18n="@@gantt.emailAddress">Email address</span>
                    <input type="email" [value]="shareAddress()" (input)="shareAddress.set($any($event.target).value)" placeholder="person@example.com" class="mt-1 block w-full rounded-lg border border-slate-300 px-2 py-1.5 text-sm" />
                  </label>
                } @else {
                  <label class="block min-w-52 flex-1 text-xs font-medium text-slate-500"><span i18n="@@gantt.group">Group</span>
                    <select [value]="shareGroupId()" (change)="shareGroupId.set(+$any($event.target).value)" class="mt-1 block w-full rounded-lg border border-slate-300 bg-white px-2 py-1.5 text-sm">
                      <option [value]="0" i18n="@@gantt.chooseGroup">Choose a group…</option>
                      @for (g of groups(); track g.id) { <option [value]="g.id">{{ g.name }}</option> }
                    </select>
                  </label>
                }
                <label class="block text-xs font-medium text-slate-500"><span i18n="@@gantt.permission">Permission</span>
                  <select [value]="shareLevel()" (change)="shareLevel.set($any($event.target).value)" class="mt-1 block rounded-lg border border-slate-300 bg-white px-2 py-1.5 text-sm">
                    <option value="read" i18n="@@gantt.read">Read</option>
                    <option value="write" i18n="@@gantt.write">Write</option>
                  </select>
                </label>
                <button type="button" (click)="addShare()" [disabled]="shareBusy()" class="rounded-lg bg-brand-600 px-3 py-2 text-sm font-semibold text-white hover:bg-brand-700 disabled:opacity-50" i18n="@@gantt.share">Share</button>
              </div>
              <ul class="mt-3 divide-y divide-slate-100 rounded-xl border border-slate-200">
                @for (s of shares(); track s.id) {
                  <li class="flex items-center justify-between gap-3 px-3 py-2 text-sm">
                    <span class="min-w-0 truncate text-slate-700">{{ shareSubject(s) }} <span class="ml-2 rounded bg-slate-100 px-1.5 py-0.5 text-[10px] font-medium uppercase text-slate-500">{{ s.level }}</span></span>
                    <button type="button" (click)="removeShare(s)" class="shrink-0 text-xs font-medium text-rose-600 hover:underline" i18n="@@gantt.remove">Remove</button>
                  </li>
                }
                @if (shares().length === 0) { <li class="px-3 py-2 text-xs text-slate-400" i18n="@@gantt.notShared">Not shared yet.</li> }
              </ul>
            </section>
          }
        }
      }

      @if (conflict(); as current) {
        <div class="fixed inset-0 z-[60] flex items-center justify-center bg-slate-900/40 p-4" role="dialog" aria-modal="true" data-testid="gantt-conflict">
          <div class="w-full max-w-md rounded-2xl bg-white p-5 shadow-xl ring-1 ring-slate-200">
            <h2 class="text-base font-semibold text-slate-900" i18n="@@gantt.conflictTitle">This chart changed while you were editing</h2>
            <p class="mt-2 text-sm text-slate-600">
              <span i18n="@@gantt.conflictText">A newer version (revision {{ current.revision }}) is stored. Your changes are not lost — choose what to do.</span>
            </p>
            <label class="mt-4 block text-xs font-medium text-slate-600"><span i18n="@@gantt.saveVersionAs">Save your version as</span>
              <input type="text" [value]="conflictName()" (input)="conflictName.set($any($event.target).value)" class="mt-1 w-full rounded-md border border-slate-300 px-2 py-1.5 text-sm" />
            </label>
            <div class="mt-4 flex flex-wrap justify-end gap-2">
              <button type="button" (click)="discardConflict()" class="rounded-lg border border-slate-300 px-3 py-1.5 text-sm text-slate-700 hover:bg-slate-50" i18n="@@gantt.loadLatest">Load latest</button>
              <button type="button" (click)="overwriteConflict()" class="rounded-lg border border-rose-300 px-3 py-1.5 text-sm text-rose-700 hover:bg-rose-50" i18n="@@gantt.overwrite">Overwrite</button>
              <button type="button" (click)="saveConflictCopy()" class="rounded-lg bg-brand-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-brand-700" i18n="@@gantt.saveAsCopy">Save as copy</button>
            </div>
          </div>
        </div>
      }
      @if (fileConflict(); as current) {
        <div class="fixed inset-0 z-[60] flex items-center justify-center bg-slate-900/40 p-4" role="dialog" aria-modal="true" data-testid="gantt-file-conflict">
          <div class="w-full max-w-md rounded-2xl bg-white p-5 shadow-xl ring-1 ring-slate-200">
            <h2 class="text-base font-semibold text-slate-900" i18n="@@gantt.fileConflictTitle">This file changed while you were editing</h2>
            <p class="mt-2 text-sm text-slate-600">
              <span i18n="@@gantt.fileConflictText">A newer version of “{{ current.name }}” is stored in Files. Your changes are not lost — choose what to do.</span>
            </p>
            <label class="mt-4 block text-xs font-medium text-slate-600"><span i18n="@@gantt.saveVersionAs">Save your version as</span>
              <input type="text" [value]="conflictName()" (input)="conflictName.set($any($event.target).value)" class="mt-1 w-full rounded-md border border-slate-300 px-2 py-1.5 text-sm" />
            </label>
            <div class="mt-4 flex flex-wrap justify-end gap-2">
              <button type="button" (click)="discardFileConflict()" class="rounded-lg border border-slate-300 px-3 py-1.5 text-sm text-slate-700 hover:bg-slate-50" i18n="@@gantt.loadLatest">Load latest</button>
              <button type="button" (click)="overwriteFileConflict()" class="rounded-lg border border-rose-300 px-3 py-1.5 text-sm text-rose-700 hover:bg-rose-50" i18n="@@gantt.overwrite">Overwrite</button>
              <button type="button" (click)="saveFileConflictCopy()" class="rounded-lg bg-brand-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-brand-700" i18n="@@gantt.saveAsCopy">Save as copy</button>
            </div>
          </div>
        </div>
      }
      @if (saveToFilesOpen()) {
        <div class="fixed inset-0 z-[60] flex items-center justify-center bg-slate-900/40 p-4" role="dialog" aria-modal="true" data-testid="gantt-save-files-dialog">
          <div class="w-full max-w-md rounded-2xl bg-white p-5 shadow-xl ring-1 ring-slate-200">
            <h2 class="text-base font-semibold text-slate-900" i18n="@@gantt.saveToFilesTitle">Save chart to Files</h2>
            <p class="mt-1 text-xs text-slate-500" i18n="@@gantt.saveToFilesNote">The chart is stored as a .lingantt file and can be opened from Files or Gantt Charts.</p>
            <label class="mt-4 block text-xs font-medium text-slate-600"><span i18n="@@gantt.fileName">File name</span>
              <input type="text" [value]="saveName()" (input)="saveName.set($any($event.target).value)" class="mt-1 w-full rounded-lg border border-slate-300 px-3 py-2 text-sm" />
            </label>
            <label class="mt-3 block text-xs font-medium text-slate-600"><span i18n="@@gantt.folder">Folder</span>
              <select [value]="saveFolderId()" (change)="saveFolderId.set(+$any($event.target).value)" class="mt-1 w-full rounded-lg border border-slate-300 bg-white px-3 py-2 text-sm">
                @for (folder of saveFolders(); track folder.id) {
                  <option [value]="folder.id">{{ folder.path }}</option>
                }
              </select>
            </label>
            <div class="mt-4 flex justify-end gap-2">
              @if (saveFoldersLoading()) {
                <p class="mr-auto self-center text-xs text-slate-500" i18n="@@gantt.loadingFolders">Loading folders…</p>
              }
              <button type="button" (click)="saveToFilesOpen.set(false)" class="rounded-lg border border-slate-300 px-3 py-1.5 text-sm text-slate-700 hover:bg-slate-50" i18n="@@gantt.cancel">Cancel</button>
              <button type="button" (click)="confirmSaveToFiles()" [disabled]="busy() || saveFoldersLoading()" class="rounded-lg bg-brand-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-brand-700 disabled:opacity-50">Save to Files</button>
            </div>
          </div>
        </div>
      }
    </main>
  `,
})
export class GanttEditorComponent implements OnInit, OnDestroy {
  private readonly route = inject(ActivatedRoute);
  private readonly router = inject(Router);
  private readonly api = inject(GanttApi);
  private readonly org = inject(OrganizationApi);
  private readonly files = inject(FilesApi);
  private readonly ganttHost = viewChild<ElementRef<HTMLDivElement>>('ganttHost');

  protected readonly fileMode = signal(false);
  protected readonly loading = signal(true);
  protected readonly busy = signal(false);
  protected readonly shareBusy = signal(false);
  protected readonly error = signal('');
  protected readonly note = signal('');
  protected readonly chart = signal<GanttChart | null>(null);
  protected readonly name = signal('');
  protected readonly dirty = signal(false);
  protected readonly shares = signal<GanttShare[]>([]);
  protected readonly groups = signal<OrganizationGroup[]>([]);
  protected readonly shareKind = signal<'user' | 'group'>('user');
  protected readonly shareAddress = signal('');
  protected readonly shareGroupId = signal(0);
  protected readonly shareLevel = signal<'read' | 'write'>('read');
  protected readonly conflict = signal<GanttChart | null>(null);
  protected readonly fileConflict = signal<DriveFile | null>(null);
  protected readonly conflictName = signal('');
  protected readonly saveToFilesOpen = signal(false);
  protected readonly saveName = signal('');
  protected readonly saveFolderId = signal(0);
  protected readonly saveFolders = signal<WritableFolder[]>([]);
  protected readonly saveFoldersLoading = signal(false);

  private id = 0;
  private fileId = 0;
  private file: DriveFile | null = null;
  private ready = false;
  private eventIDs: string[] = [];
  private pendingData: Record<string, unknown> | null = null;

  constructor() {
    effect(() => {
      const host = this.ganttHost();
      const loading = this.loading();
      this.chart();
      if (loading || !host || !this.pendingData) return;
      const data = this.pendingData;
      untracked(() => {
        this.pendingData = null;
        this.renderGantt(data);
      });
    });
  }

  async ngOnInit(): Promise<void> {
    const rawFile = this.route.snapshot.paramMap.get('fileId');
    if (rawFile) {
      this.fileId = Number(rawFile);
      this.fileMode.set(true);
    } else {
      this.id = Number(this.route.snapshot.paramMap.get('id') ?? 0);
    }
    await this.load();
  }

  ngOnDestroy(): void {
    this.detachGantt();
  }

  private async load(): Promise<void> {
    this.loading.set(true);
    this.error.set('');
    try {
      if (this.fileMode()) {
        const file = await this.files.getFile(this.fileId);
        const data = await this.readLingantt(file.id);
        this.file = file;
        this.applyChart(this.chartFromFile(file, data));
        return;
      }
      const c = await this.api.get(this.id);
      this.applyChart(c);
      if (c.accessLevel === 'owner') {
        try {
          this.groups.set((await this.org.groups()).groups ?? []);
        } catch {
          this.groups.set([]);
        }
      }
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.loading.set(false);
    }
  }

  private chartFromFile(file: DriveFile, data: Record<string, unknown>): GanttChart {
    const canWrite = file.can_write !== false;
    return {
      id: 0,
      owner: '',
      name: file.name,
      data,
      revision: 0,
      createdAt: file.created_at,
      updatedAt: file.updated_at,
      accessLevel: canWrite ? 'owner' : 'read',
      canWrite,
    };
  }

  private async readLingantt(fileID: number): Promise<Record<string, unknown>> {
    const blob = await this.files.download(fileID);
    const text = await blob.text();
    let parsed: unknown;
    try {
      parsed = JSON.parse(text);
    } catch {
      throw new Error($localize`:@@gantt.invalidJson:This .lingantt file is not valid JSON.`);
    }
    const root = parsed as Record<string, unknown> | null;
    if (!root || typeof root !== 'object' || Array.isArray(root)) {
      throw new Error($localize`:@@gantt.notAChart:This .lingantt file does not contain a chart.`);
    }
    let data: unknown = root;
    if (root['data'] && typeof root['data'] === 'object' && !Array.isArray(root['data'])) {
      data = root['data'];
    }
    const obj = data as Record<string, unknown>;
    if (!obj || typeof obj !== 'object' || (!Array.isArray(obj['data']) && !Array.isArray(obj['tasks']))) {
      throw new Error($localize`:@@gantt.notAChart:This .lingantt file does not contain a chart.`);
    }
    return obj;
  }

  private serializeLingantt(): Blob {
    return linganttBlob(gantt.serialize() as Record<string, unknown>);
  }

  private applyChart(c: GanttChart): void {
    this.chart.set(c);
    this.name.set(c.name);
    this.shares.set(c.shares ?? []);
    this.dirty.set(false);
    this.pendingData = (c.data ?? { data: [], links: [] }) as Record<string, unknown>;
  }

  private detachGantt(): void {
    for (const id of this.eventIDs) {
      try { gantt.detachEvent(id); } catch { /* ignore */ }
    }
    this.eventIDs = [];
    if (this.ready) {
      try { gantt.clearAll(); } catch { /* ignore */ }
      this.ready = false;
    }
  }

  private renderGantt(data: Record<string, unknown>): void {
    this.detachGantt();
    const c = this.chart();
    if (!c) return;
    gantt.config.date_format = '%Y-%m-%d %H:%i';
    gantt.config.readonly = !c.canWrite;
    gantt.config.show_links = true;
    gantt.config.grid_width = 420;
    gantt.config.row_height = 32;
    gantt.config.bar_height = 22;
    gantt.config.columns = [
      { name: 'text', label: $localize`:@@gantt.columnTask:Task`, tree: true, width: '*' },
      { name: 'start_date', label: $localize`:@@gantt.columnStart:Start`, align: 'center' },
      { name: 'duration', label: $localize`:@@gantt.columnDays:Days`, align: 'center' },
      { name: 'add', label: '', width: 44 },
    ];
    gantt.init('gantt_here');
    gantt.parse(data as any);
    this.ready = true;
    if (c.canWrite) {
      const mark = () => this.markDirty();
      for (const name of [
        'onAfterTaskAdd', 'onAfterTaskUpdate', 'onAfterTaskDelete',
        'onAfterLinkAdd', 'onAfterLinkUpdate', 'onAfterLinkDelete',
      ]) {
        this.eventIDs.push(gantt.attachEvent(name as any, () => { mark(); }));
      }
    }
  }

  protected roleLabel(c: GanttChart): string {
    if (c.accessLevel === 'owner') return $localize`:@@gantt.roleOwner:Owner`;
    return c.canWrite ? $localize`:@@gantt.roleCanEdit:Can edit` : $localize`:@@gantt.roleViewOnly:View only`;
  }

  protected saveLabel(): string {
    if (this.busy()) return $localize`:@@gantt.saving:Saving…`;
    return this.fileMode() ? $localize`:@@gantt.saveFile:Save file` : $localize`:@@gantt.save:Save`;
  }

  protected shareSubject(s: GanttShare): string {
    if (s.subjectKind === 'group') return s.groupName || $localize`:@@gantt.groupFallback:Group`;
    return s.address || '';
  }

  protected markDirty(): void {
    if (this.chart()?.canWrite) this.dirty.set(true);
  }

  protected async save(): Promise<void> {
    if (this.fileMode()) {
      await this.saveFile();
      return;
    }
    const c = this.chart();
    if (!c || this.busy()) return;
    this.busy.set(true);
    this.error.set('');
    this.note.set('');
    const data = gantt.serialize() as Record<string, unknown>;
    try {
      const saved = await this.api.update(this.id, this.name(), data, c.revision);
      this.applyChart(saved);
      this.note.set($localize`:@@gantt.chartSaved:Chart saved.`);
    } catch (err) {
      if (err instanceof GanttConflictError) {
        this.conflict.set(err.current);
        this.conflictName.set(`${this.name()} (copy)`);
      } else {
        this.error.set(errorMessage(err));
      }
    } finally {
      this.busy.set(false);
    }
  }

  private updateSavedFile(saved: DriveFile): void {
    this.file = saved;
    const current = this.chart();
    if (current) {
      this.chart.set({
        ...current,
        name: saved.name,
        updatedAt: saved.updated_at,
        canWrite: saved.can_write !== false,
      });
    }
    this.dirty.set(false);
  }

  private async saveFile(): Promise<void> {
    if (this.busy()) return;
    this.busy.set(true);
    this.error.set('');
    this.note.set('');
    try {
      const saved = await this.files.replace(this.fileId, this.serializeLingantt(), this.file?.sha256 || undefined);
      this.updateSavedFile(saved);
      this.note.set($localize`:@@gantt.chartSavedToFiles:Chart saved to Files.`);
    } catch (err) {
      if (err instanceof FileConflictError) {
        this.fileConflict.set(err.current);
        this.conflictName.set(suggestFileCopyName(err.current.name));
      } else {
        this.error.set(errorMessage(err));
      }
    } finally {
      this.busy.set(false);
    }
  }

  protected async discardFileConflict(): Promise<void> {
    if (!this.fileConflict()) return;
    this.fileConflict.set(null);
    await this.load();
    this.note.set($localize`:@@gantt.loadedLatest:Loaded the latest version.`);
  }

  protected async overwriteFileConflict(): Promise<void> {
    const current = this.fileConflict();
    if (!current || this.busy()) return;
    this.busy.set(true);
    this.error.set('');
    try {
      const saved = await this.files.replace(this.fileId, this.serializeLingantt());
      this.updateSavedFile(saved);
      this.fileConflict.set(null);
      this.note.set($localize`:@@gantt.fileOverwritten:File overwritten.`);
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  protected async saveFileConflictCopy(): Promise<void> {
    const current = this.fileConflict();
    const copyName = linganttName(this.conflictName());
    if (!current || this.busy()) return;
    if (!current.folder_id) return;
    this.busy.set(true);
    this.error.set('');
    try {
      const data = gantt.serialize() as Record<string, unknown>;
      const blob = linganttBlob(data);
      const upload = new File([blob], copyName, { type: LINGANTT_MIME });
      const created = await this.files.upload(current.folder_id, upload);
      this.fileConflict.set(null);
      this.fileId = created.id;
      this.file = created;
      await this.router.navigate(['/apps/gantt/file', created.id], { replaceUrl: true });
      this.applyChart(this.chartFromFile(created, data));
      this.note.set($localize`:@@gantt.savedNewFile:Saved as a new file.`);
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  protected async openSaveToFiles(): Promise<void> {
    this.error.set('');
    this.note.set('');
    this.saveName.set(linganttName(this.name()));
    this.saveFolderId.set(0);
    this.saveFolders.set([]);
    this.saveFoldersLoading.set(true);
    this.saveToFilesOpen.set(true);
    try {
      const res = await this.files.writableFolders();
      this.saveFolders.set(res.folders ?? []);
      this.saveFolderId.set(this.saveFolders()[0]?.id ?? 0);
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.saveFoldersLoading.set(false);
    }
  }

  protected async confirmSaveToFiles(): Promise<void> {
    if (this.busy()) return;
    const folderID = this.saveFolderId();
    if (!folderID) {
      this.error.set($localize`:@@gantt.chooseFolderError:Choose a folder in Files.`);
      return;
    }
    const name = linganttName(this.saveName() || this.name());
    this.busy.set(true);
    this.error.set('');
    try {
      const blob = this.serializeLingantt();
      const file = new File([blob], name, { type: LINGANTT_MIME });
      const saved = await this.files.upload(folderID, file);
      this.saveToFilesOpen.set(false);
      this.note.set($localize`:@@gantt.savedToFiles:Saved “${saved.name}” to Files.`);
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  protected discardConflict(): void {
    const current = this.conflict();
    if (!current) return;
    this.conflict.set(null);
    this.applyChart(current);
    this.note.set($localize`:@@gantt.loadedLatest:Loaded the latest version.`);
  }

  protected async overwriteConflict(): Promise<void> {
    if (this.busy()) return;
    this.busy.set(true);
    this.error.set('');
    const data = gantt.serialize() as Record<string, unknown>;
    try {
      const saved = await this.api.update(this.id, this.name(), data);
      this.conflict.set(null);
      this.applyChart(saved);
      this.note.set($localize`:@@gantt.chartOverwritten:Chart overwritten.`);
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  protected async saveConflictCopy(): Promise<void> {
    if (this.busy()) return;
    const copyName = this.conflictName().trim();
    if (!copyName) return;
    this.busy.set(true);
    this.error.set('');
    const data = gantt.serialize() as Record<string, unknown>;
    try {
      const created = await this.api.create(copyName, data);
      this.conflict.set(null);
      this.id = created.id;
      await this.router.navigate(['/apps/gantt', created.id], { replaceUrl: true });
      this.applyChart(created);
      this.note.set($localize`:@@gantt.savedNewChart:Saved as a new chart.`);
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  protected async deleteChart(): Promise<void> {
    if (!confirm($localize`:@@gantt.deleteConfirm:Delete this chart for everyone it is shared with?`)) return;
    try {
      await this.api.delete(this.id);
      await this.router.navigateByUrl('/apps/gantt');
    } catch (err) {
      this.error.set(errorMessage(err));
    }
  }

  protected async addShare(): Promise<void> {
    if (this.shareBusy()) return;
    this.shareBusy.set(true);
    this.error.set('');
    try {
      const body: { subjectKind: 'user' | 'group'; address?: string; groupId?: number; level: 'read' | 'write' } = {
        subjectKind: this.shareKind(),
        level: this.shareLevel(),
      };
      if (this.shareKind() === 'user') {
        if (!this.shareAddress().trim()) throw new Error($localize`:@@gantt.enterEmail:Enter an email address.`);
        body.address = this.shareAddress().trim();
      } else {
        if (!this.shareGroupId()) throw new Error($localize`:@@gantt.chooseGroupError:Choose a group.`);
        body.groupId = this.shareGroupId();
      }
      const updated = await this.api.addShare(this.id, body);
      this.updateShares(updated);
      this.shareAddress.set('');
      this.shareGroupId.set(0);
      this.note.set($localize`:@@gantt.chartShared:Chart shared.`);
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.shareBusy.set(false);
    }
  }

  protected async removeShare(s: GanttShare): Promise<void> {
    try {
      const updated = await this.api.removeShare(this.id, s.id);
      this.updateShares(updated);
    } catch (err) {
      this.error.set(errorMessage(err));
    }
  }

  private updateShares(updated: GanttChart): void {
    const current = this.chart();
    if (current) {
      this.chart.set({ ...current, shares: updated.shares ?? [], revision: updated.revision });
    }
    this.shares.set(updated.shares ?? []);
  }
}

const LINGANTT_MIME = 'application/vnd.linchange.gantt+json';

function linganttName(name: string): string {
  const trimmed = name.trim() || $localize`:@@gantt.defaultName:chart`;
  return /\.lingantt$/i.test(trimmed) ? trimmed : `${trimmed}.lingantt`;
}

function suggestFileCopyName(name: string): string {
  const base = name.replace(/\.lingantt$/i, '');
  return `${base} (copy).lingantt`;
}

function linganttBlob(data: Record<string, unknown>): Blob {
  const doc = {
    format: 'lingantt',
    version: 1,
    savedAt: new Date().toISOString(),
    data,
  };
  return new Blob([JSON.stringify(doc, null, 2)], { type: LINGANTT_MIME });
}
