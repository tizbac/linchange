import { ChangeDetectionStrategy, Component, OnInit, computed, inject, signal } from '@angular/core';
import { ActivatedRoute, Router, RouterLink } from '@angular/router';
import {
  FIELD_TYPES,
  FieldType,
  FolderChoice,
  FormCondition,
  FormDefinition,
  FormField,
  FormFieldInput,
  FormLink,
  FormShare,
  FormsApi,
} from '../core/forms/forms-api';
import { OrganizationApi, OrganizationGroup } from '../core/organization/organization-api';
import { RichTextEditorComponent } from '../core/mail/rich-text';
import { errorMessage } from '../core/http-error';

@Component({
  selector: 'app-form-builder',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [RouterLink, RichTextEditorComponent],
  template: `
    <main class="mx-auto max-w-4xl px-4 py-8 sm:px-6">
      <header class="flex flex-wrap items-center justify-between gap-3">
        <div>
          <a routerLink="/apps/forms" class="text-sm font-medium text-brand-700 hover:underline" i18n="@@formBuilder.back">← Forms</a>
          <h1 class="mt-1 text-2xl font-semibold tracking-tight text-slate-900">
            {{ pageTitle() }}
          </h1>
        </div>
        <div class="flex flex-wrap items-center gap-2">
          @if (!isNew() && form(); as f) {
            <a
              [routerLink]="['/apps/forms', f.id, 'fill']"
              class="rounded-lg border border-slate-300 px-3 py-2 text-sm font-medium text-slate-700 hover:bg-slate-50"
             i18n="@@formBuilder.openForm">Open form</a>
          }
          @if (canEdit()) {
            <button
              type="button"
              (click)="save()"
              [disabled]="busy()"
              class="rounded-lg bg-brand-600 px-4 py-2 text-sm font-semibold text-white hover:bg-brand-700 disabled:opacity-50"
            >
              {{ saveLabel() }}
            </button>
          }
        </div>
      </header>

      @if (error()) {
        <p class="mt-4 rounded-lg bg-rose-50 px-3 py-2 text-sm text-rose-700">{{ error() }}</p>
      }
      @if (saved()) {
        <p class="mt-4 rounded-lg bg-emerald-50 px-3 py-2 text-sm text-emerald-700" i18n="@@formBuilder.saved">Form saved.</p>
      }

      @if (loading()) {
        <p class="mt-4 text-sm text-slate-500" i18n="@@formBuilder.loading">Loading form…</p>
      } @else {
        <section class="mt-5 rounded-2xl border border-slate-200 bg-white p-5 shadow-sm">
          <label class="block text-sm font-medium text-slate-700">
            <span i18n="@@formBuilder.titleLabel">Title</span>
            <input
              type="text"
              [value]="title()"
              (input)="title.set($any($event.target).value)"
              [disabled]="!canEdit()"
              placeholder="Untitled form" i18n-placeholder="@@formBuilder.titlePlaceholder"
              class="mt-1 block w-full rounded-lg border border-slate-300 px-3 py-2 text-sm focus:border-brand-500 focus:outline-none focus:ring-2 focus:ring-brand-200 disabled:bg-slate-50"
            />
          </label>
          <div class="mt-4">
            <p class="text-sm font-medium text-slate-700" i18n="@@formBuilder.descriptionLabel">Description</p>
            <p class="mt-0.5 text-xs text-slate-500" i18n="@@formBuilder.descriptionHint">Rich text shown at the top of the form.</p>
            <div class="mt-2 overflow-hidden rounded-xl border border-slate-200">
              @if (canEdit()) {
                <app-rich-text-editor
                  [html]="description()"
                  placeholder="Explain what this form is for…"
                  i18n-placeholder="@@formBuilder.descriptionPlaceholder"
                  (htmlChange)="description.set($event)"
                />
              } @else {
                <div class="prose prose-sm max-w-none p-4" [innerHTML]="description()"></div>
              }
            </div>
          </div>
        </section>

        <section class="mt-5 rounded-2xl border border-slate-200 bg-white p-5 shadow-sm">
          <div class="flex flex-wrap items-center justify-between gap-2">
            <div>
              <h2 class="text-base font-semibold text-slate-900" i18n="@@formBuilder.fields">Fields</h2>
              <p class="mt-0.5 text-xs text-slate-500">
                <span i18n="@@formBuilder.fieldsHint">Added fields become new columns; deleted fields keep their old column and existing answers.</span>
              </p>
            </div>
            @if (canEdit()) {
              <div class="flex gap-2">
                <button
                  type="button"
                  (click)="addField()"
                  class="rounded-lg border border-brand-300 px-3 py-1.5 text-xs font-semibold text-brand-700 hover:bg-brand-50"
                 i18n="@@formBuilder.addField">+ Add field</button>
                <button
                  type="button"
                  (click)="addSection()"
                  class="rounded-lg border border-slate-300 px-3 py-1.5 text-xs font-semibold text-slate-700 hover:bg-slate-50"
                 i18n="@@formBuilder.addSection">+ Add section</button>
              </div>
            }
          </div>

          <div class="mt-4 space-y-4">
            @for (f of fields(); track f.id ? f.id : $index; let i = $index) {
              <div class="rounded-xl border border-slate-200 bg-slate-50/60 p-4">
                <div class="flex flex-wrap items-start gap-3">
                  <div class="min-w-0 flex-1">
                    <label class="block text-xs font-medium text-slate-500">
                      <span i18n="@@formBuilder.fieldName">Field name</span>
                      <input
                        type="text"
                        [value]="f.name"
                        (input)="updateField(i, { name: $any($event.target).value })"
                        [disabled]="!canEdit()"
                        placeholder="Question or column name" i18n-placeholder="@@formBuilder.fieldNamePlaceholder"
                        class="mt-1 block w-full rounded-lg border border-slate-300 bg-white px-3 py-2 text-sm focus:border-brand-500 focus:outline-none focus:ring-2 focus:ring-brand-200 disabled:bg-slate-100"
                      />
                    </label>
                  </div>
                  <div class="w-48">
                    <label class="block text-xs font-medium text-slate-500">
                      <span i18n="@@formBuilder.typeLabel">Type</span>
                      <select
                        [value]="f.type"
                        (change)="updateField(i, { type: $any($event.target).value })"
                        [disabled]="!canEdit()"
                        class="mt-1 block w-full rounded-lg border border-slate-300 bg-white px-2 py-2 text-sm focus:border-brand-500 focus:outline-none focus:ring-2 focus:ring-brand-200 disabled:bg-slate-100"
                      >
                        @for (t of fieldTypes; track t.value) {
                          <option [value]="t.value">{{ t.label }}</option>
                        }
                      </select>
                    </label>
                  </div>
                  <div class="flex items-center gap-2 pt-6">
                    @if (f.type !== 'section') {
                      <label class="flex items-center gap-1.5 text-xs font-medium text-slate-700">
                        <input
                          type="checkbox"
                          [checked]="f.required"
                          (change)="updateField(i, { required: $any($event.target).checked })"
                          [disabled]="!canEdit()"
                          class="h-4 w-4 rounded border-slate-300 text-brand-600"
                        />
                        <span i18n="@@formBuilder.required">Required</span>
                      </label>
                    }
                    @if (canEdit()) {
                      <button type="button" (click)="moveField(i, -1)" [disabled]="i === 0" class="rounded border border-slate-300 bg-white px-2 py-1 text-xs text-slate-600 disabled:opacity-30" title="Move up" i18n-title="@@formBuilder.moveUp">↑</button>
                      <button type="button" (click)="moveField(i, 1)" [disabled]="i === fields().length - 1" class="rounded border border-slate-300 bg-white px-2 py-1 text-xs text-slate-600 disabled:opacity-30" title="Move down" i18n-title="@@formBuilder.moveDown">↓</button>
                      <button type="button" (click)="removeField(i)" class="rounded border border-rose-200 bg-white px-2 py-1 text-xs font-medium text-rose-600 hover:bg-rose-50" i18n="@@formBuilder.deleteField">Delete</button>
                    }
                  </div>
                </div>

                <div class="mt-3 grid gap-3 sm:grid-cols-2">
                  @if (f.type !== 'section') {
                    <label class="block text-xs font-medium text-slate-500">
                      <span i18n="@@formBuilder.placeholderLabel">Placeholder</span>
                      <input
                        type="text"
                        [value]="f.placeholder"
                        (input)="updateField(i, { placeholder: $any($event.target).value })"
                        [disabled]="!canEdit()"
                        class="mt-1 block w-full rounded-lg border border-slate-300 bg-white px-3 py-1.5 text-sm focus:border-brand-500 focus:outline-none focus:ring-2 focus:ring-brand-200 disabled:bg-slate-100"
                      />
                    </label>
                  }
                  <label class="block text-xs font-medium text-slate-500" [class.sm:col-span-2]="f.type === 'section'">
                    {{ fieldHelpLabel(f) }}
                    <input
                      type="text"
                      [value]="f.helpText"
                      (input)="updateField(i, { helpText: $any($event.target).value })"
                      [disabled]="!canEdit()"
                      class="mt-1 block w-full rounded-lg border border-slate-300 bg-white px-3 py-1.5 text-sm focus:border-brand-500 focus:outline-none focus:ring-2 focus:ring-brand-200 disabled:bg-slate-100"
                    />
                  </label>
                </div>

                @if (f.type !== 'section' && canEdit() && conditionTargets(f).length > 0) {
                  <div class="mt-3 rounded-lg border border-slate-200 bg-white p-3">
                    <p class="text-xs font-medium text-slate-500" i18n="@@formBuilder.conditionalDisplay">Conditional display</p>
                    <div class="mt-2 flex flex-wrap items-end gap-2">
                      <label class="block text-xs font-medium text-slate-500"><span i18n="@@formBuilder.showIf">Show this field only if</span>
                        <select
                          [value]="f.condition?.fieldId ?? 0"
                          (change)="setConditionTarget(i, +$any($event.target).value)"
                          class="mt-1 block rounded-lg border border-slate-300 bg-white px-2 py-1.5 text-sm"
                        >
                          <option [value]="0" i18n="@@formBuilder.alwaysShow">Always show</option>
                          @for (target of conditionTargets(f); track target.id) {
                            <option [value]="target.id">{{ target.name || untitledField() }}</option>
                          }
                        </select>
                      </label>
                      @if (f.condition) {
                        @if (conditionTarget(f); as target) {
                          <label class="block text-xs font-medium text-slate-500"><span i18n="@@formBuilder.condition">Condition</span>
                            <select
                              [value]="f.condition.operator"
                              (change)="setConditionOperator(i, $any($event.target).value)"
                              class="mt-1 block rounded-lg border border-slate-300 bg-white px-2 py-1.5 text-sm"
                            >
                              @if (target.type === 'checkbox') {
                                <option value="checked" i18n="@@formBuilder.condChecked">is checked</option>
                                <option value="unchecked" i18n="@@formBuilder.condUnchecked">is not checked</option>
                              } @else if (target.type === 'checkboxes') {
                                <option value="includes" i18n="@@formBuilder.condIncludes">includes</option>
                                <option value="not_includes" i18n="@@formBuilder.condNotIncludes">does not include</option>
                              } @else {
                                <option value="equals" i18n="@@formBuilder.condEquals">equals</option>
                                <option value="not_equals" i18n="@@formBuilder.condNotEquals">does not equal</option>
                              }
                            </select>
                          </label>
                          @if (target.type !== 'checkbox') {
                            <label class="block text-xs font-medium text-slate-500"><span i18n="@@formBuilder.optionLabel">Option</span>
                              <select
                                [value]="f.condition.value ?? ''"
                                (change)="setConditionValue(i, $any($event.target).value)"
                                class="mt-1 block rounded-lg border border-slate-300 bg-white px-2 py-1.5 text-sm"
                              >
                                @for (opt of target.options; track opt) {
                                  <option [value]="opt">{{ opt }}</option>
                                }
                              </select>
                            </label>
                          }
                        }
                      }
                    </div>
                  </div>
                }

                @if (isChoice(f.type)) {
                  <label class="mt-3 block text-xs font-medium text-slate-500">
                    <span i18n="@@formBuilder.optionsLabel">Options (one per line)</span>
                    <textarea
                      rows="3"
                      [value]="optionsText(f)"
                      (input)="setOptions(i, $any($event.target).value)"
                      [disabled]="!canEdit()"
                      class="mt-1 block w-full rounded-lg border border-slate-300 bg-white px-3 py-2 text-sm focus:border-brand-500 focus:outline-none focus:ring-2 focus:ring-brand-200 disabled:bg-slate-100"
                    ></textarea>
                  </label>
                }
                @if (hasRange(f.type)) {
                  <div class="mt-3 flex flex-wrap items-end gap-3">
                    <label class="block text-xs font-medium text-slate-500">
                      <span i18n="@@formBuilder.min">Min</span>
                      <input
                        type="number"
                        [value]="setting(f, 'min') ?? (f.type === 'rating' ? 1 : 1)"
                        (input)="setSetting(i, 'min', $any($event.target).value)"
                        [disabled]="!canEdit()"
                        class="mt-1 block w-24 rounded-lg border border-slate-300 bg-white px-3 py-1.5 text-sm disabled:bg-slate-100"
                      />
                    </label>
                    <label class="block text-xs font-medium text-slate-500">
                      <span i18n="@@formBuilder.max">Max</span>
                      <input
                        type="number"
                        [value]="setting(f, 'max') ?? (f.type === 'rating' ? 5 : 10)"
                        (input)="setSetting(i, 'max', $any($event.target).value)"
                        [disabled]="!canEdit()"
                        class="mt-1 block w-24 rounded-lg border border-slate-300 bg-white px-3 py-1.5 text-sm disabled:bg-slate-100"
                      />
                    </label>
                  </div>
                }
              </div>
            }
          </div>
        </section>

        <section class="mt-5 rounded-2xl border border-slate-200 bg-white p-5 shadow-sm">
          <h2 class="text-base font-semibold text-slate-900" i18n="@@formBuilder.linksTitle">Links and responses</h2>
          <p class="mt-0.5 text-xs text-slate-500" i18n="@@formBuilder.linksHint">
            Each link collects answers into its own file. Anyone can answer a public link; an internal link only accepts signed-in users.
          </p>

          @if (isNew()) {
            <p class="mt-3 text-sm text-slate-500" i18n="@@formBuilder.linksAfterSave">Save the form first, then add its links.</p>
          } @else if (canManage()) {
            <div class="mt-4 space-y-2">
              @for (l of links(); track l.id) {
                <div class="rounded-xl border border-slate-200 px-3 py-2">
                  <div class="flex flex-wrap items-center gap-2 text-sm">
                    <span class="font-medium text-slate-800">{{ l.label || l.targetName }}</span>
                    <span class="rounded bg-slate-100 px-1.5 py-0.5 text-[10px] font-medium uppercase text-slate-500">{{ audienceLabel(l.audience) }}</span>
                    <a [href]="'/api/v1/files/files/' + l.targetFileId + '/download'" class="font-medium text-brand-700 hover:underline">{{ l.targetName }}</a>
                    <span class="text-xs text-slate-400">{{ (l.format ?? '').toUpperCase() }}</span>
                    <span class="text-xs text-slate-500">{{ responseCount(l.submissionCount ?? 0) }}</span>
                    <button type="button" (click)="removeLink(l)" class="ml-auto shrink-0 text-xs font-medium text-rose-600 hover:underline" i18n="@@formBuilder.removeLink">Remove</button>
                  </div>
                  <div class="mt-1 flex flex-wrap items-center gap-2">
                    <code class="min-w-0 flex-1 truncate text-xs text-slate-700" data-testid="form-link-url">{{ l.url }}</code>
                    <button type="button" (click)="copy(l.url)" class="rounded border border-slate-300 bg-white px-2 py-1 text-xs font-medium text-slate-700 hover:bg-slate-50">
                      {{ copied() === l.url ? copiedLabel() : copyLabel() }}
                    </button>
                  </div>
                </div>
              }
              @if (links().length === 0) {
                <p class="text-xs text-slate-400" i18n="@@formBuilder.noLinks">No links yet. Add one to start collecting responses.</p>
              }
            </div>
            <div class="mt-3 grid gap-2 sm:grid-cols-2 lg:grid-cols-3">
              <label class="block text-xs font-medium text-slate-500">
                <span i18n="@@formBuilder.linkLabel">Link name (optional)</span>
                <input type="text" [value]="linkLabel()" (input)="linkLabel.set($any($event.target).value)" class="mt-1 block w-full rounded-lg border border-slate-300 px-2 py-1.5 text-sm" />
              </label>
              <label class="block text-xs font-medium text-slate-500">
                <span i18n="@@formBuilder.linkAudience">Who can answer</span>
                <select [value]="linkAudience()" (change)="linkAudience.set($any($event.target).value)" class="mt-1 block w-full rounded-lg border border-slate-300 bg-white px-2 py-1.5 text-sm">
                  <option value="anyone" i18n="@@formBuilder.audienceAnyone">Anyone (public link)</option>
                  <option value="internal" i18n="@@formBuilder.audienceInternal">Only internal users</option>
                </select>
              </label>
              <label class="block text-xs font-medium text-slate-500">
                <span i18n="@@formBuilder.linkFolder">Target folder in Files</span>
                <select [value]="linkFolderId()" (change)="linkFolderId.set(+$any($event.target).value)" class="mt-1 block w-full rounded-lg border border-slate-300 bg-white px-2 py-1.5 text-sm">
                  @for (folder of folders(); track folder.id) {
                    <option [value]="folder.id">{{ folder.path }}</option>
                  }
                </select>
              </label>
              <label class="block text-xs font-medium text-slate-500">
                <span i18n="@@formBuilder.linkFileName">Target file name</span>
                <input type="text" [value]="linkName()" (input)="linkName.set($any($event.target).value)" placeholder="responses.xlsx" class="mt-1 block w-full rounded-lg border border-slate-300 px-2 py-1.5 text-sm" />
              </label>
              <label class="block text-xs font-medium text-slate-500">
                <span i18n="@@formBuilder.linkFormat">Format</span>
                <select [value]="linkFormat()" (change)="linkFormat.set($any($event.target).value)" class="mt-1 block w-full rounded-lg border border-slate-300 bg-white px-2 py-1.5 text-sm">
                  <option value="xlsx" i18n="@@formBuilder.formatXlsx">Excel workbook (.xlsx)</option>
                  <option value="csv" i18n="@@formBuilder.formatCsv">CSV (.csv)</option>
                </select>
              </label>
              <button type="button" (click)="addLink()" [disabled]="linkBusy()" class="self-end rounded-lg bg-brand-600 px-3 py-2 text-sm font-semibold text-white hover:bg-brand-700 disabled:opacity-50" i18n="@@formBuilder.addLink">Add link</button>
            </div>
          }

          @if (canManage()) {
            <div class="mt-4 space-y-3">
              <label class="flex items-center gap-2 text-sm text-slate-700">
                <input
                  type="checkbox"
                  [checked]="limitOnePerUser()"
                  (change)="limitOnePerUser.set($any($event.target).checked)"
                  class="h-4 w-4 rounded border-slate-300 text-brand-600"
                />
                <span i18n="@@formBuilder.limitOne">Limit to one submission per signed-in user (on by default)</span>
              </label>
              <label class="flex flex-wrap items-center gap-2 text-sm text-slate-700">
                <span i18n="@@formBuilder.ipLimit">Submissions per IP for unauthenticated users</span>
                <input
                  type="number"
                  min="0"
                  [value]="ipLimit()"
                  (input)="ipLimit.set(+$any($event.target).value)"
                  class="w-24 rounded-lg border border-slate-300 px-2 py-1 text-sm"
                />
                <span class="text-xs text-slate-400" i18n="@@formBuilder.unlimited">0 = unlimited</span>
              </label>
            </div>
          }

          @if (!isNew() && canManage()) {
            <div class="mt-5 border-t border-slate-100 pt-4">
              <h3 class="text-sm font-semibold text-slate-800" i18n="@@formBuilder.shareTitle">Share with people and groups</h3>
              <p class="mt-0.5 text-xs text-slate-500">
                <span i18n="@@formBuilder.shareHintLinks">View: read the form · Edit: also change the form · Manage: also manage shares, links and read responses.</span>
              </p>
              <div class="mt-3 flex flex-wrap items-end gap-2">
                <label class="block text-xs font-medium text-slate-500">
                  <span i18n="@@formBuilder.shareWith">Share with</span>
                  <select
                    [value]="shareKind()"
                    (change)="shareKind.set($any($event.target).value)"
                    class="mt-1 block rounded-lg border border-slate-300 bg-white px-2 py-1.5 text-sm"
                  >
                    <option value="user" i18n="@@formBuilder.localUser">Local user</option>
                    <option value="group" i18n="@@formBuilder.organizationGroup">Organization group</option>
                  </select>
                </label>
                @if (shareKind() === 'user') {
                  <label class="block min-w-52 flex-1 text-xs font-medium text-slate-500">
                    <span i18n="@@formBuilder.emailAddress">Email address</span>
                    <input
                      type="email"
                      [value]="shareAddress()"
                      (input)="shareAddress.set($any($event.target).value)"
                      placeholder="person@example.com"
                      class="mt-1 block w-full rounded-lg border border-slate-300 px-2 py-1.5 text-sm"
                    />
                  </label>
                } @else {
                  <label class="block min-w-52 flex-1 text-xs font-medium text-slate-500">
                    <span i18n="@@formBuilder.group">Group</span>
                    <select
                      [value]="shareGroupId()"
                      (change)="shareGroupId.set(+$any($event.target).value)"
                      class="mt-1 block w-full rounded-lg border border-slate-300 bg-white px-2 py-1.5 text-sm"
                    >
                      <option [value]="0" i18n="@@formBuilder.chooseGroup">Choose a group…</option>
                      @for (g of groups(); track g.id) {
                        <option [value]="g.id">{{ g.name }}</option>
                      }
                    </select>
                  </label>
                }
                <label class="block text-xs font-medium text-slate-500">
                  <span i18n="@@formBuilder.permission">Permission</span>
                  <select
                    [value]="shareLevel()"
                    (change)="shareLevel.set($any($event.target).value)"
                    class="mt-1 block rounded-lg border border-slate-300 bg-white px-2 py-1.5 text-sm"
                  >
                    <option value="edit" i18n="@@formBuilder.permissionEdit">Edit</option>
                    <option value="manage" i18n="@@formBuilder.permissionManage">Manage</option>
                  </select>
                </label>
                <button
                  type="button"
                  (click)="addShare()"
                  [disabled]="shareBusy()"
                  class="rounded-lg bg-brand-600 px-3 py-2 text-sm font-semibold text-white hover:bg-brand-700 disabled:opacity-50"
                i18n="@@formBuilder.shareButton"
                >Share</button>
              </div>
              <ul class="mt-3 divide-y divide-slate-100 rounded-xl border border-slate-200">
                @for (s of shares(); track s.id) {
                  <li class="flex items-center justify-between gap-3 px-3 py-2 text-sm">
                    <span class="min-w-0 truncate text-slate-700">
                      {{ shareSubject(s) }}
                      <span class="ml-2 rounded bg-slate-100 px-1.5 py-0.5 text-[10px] font-medium uppercase text-slate-500">{{ permissionLabel(s.level) }}</span>
                    </span>
                    <button type="button" (click)="removeShare(s)" class="shrink-0 text-xs font-medium text-rose-600 hover:underline" i18n="@@formBuilder.removeShare">Remove</button>
                  </li>
                }
                @if (shares().length === 0) {
                  <li class="px-3 py-2 text-xs text-slate-400" i18n="@@formBuilder.notShared">Not shared with anyone yet.</li>
                }
              </ul>
            </div>
          }
        </section>
      }
    </main>
  `,
})
export class FormBuilderComponent implements OnInit {
  private readonly route = inject(ActivatedRoute);
  private readonly router = inject(Router);
  private readonly api = inject(FormsApi);
  private readonly org = inject(OrganizationApi);
  protected readonly fieldTypes = FIELD_TYPES;

  protected readonly loading = signal(true);
  protected readonly busy = signal(false);
  protected readonly saved = signal(false);
  protected readonly error = signal('');
  protected readonly isNew = signal(true);
  protected readonly form = signal<FormDefinition | null>(null);
  protected readonly title = signal('');
  protected readonly description = signal('');
  protected readonly fields = signal<FormField[]>([]);
  protected readonly folders = signal<FolderChoice[]>([]);
  protected readonly groups = signal<OrganizationGroup[]>([]);
  protected readonly limitOnePerUser = signal(true);
  protected readonly ipLimit = signal(1);
  protected readonly shares = signal<FormShare[]>([]);
  protected readonly shareKind = signal<'user' | 'group'>('user');
  protected readonly shareAddress = signal('');
  protected readonly shareGroupId = signal(0);
  protected readonly shareLevel = signal('edit');
  protected readonly shareBusy = signal(false);
  protected readonly copied = signal('');
  protected readonly links = computed(() => this.form()?.links ?? []);
  protected readonly linkLabel = signal('');
  protected readonly linkAudience = signal<'anyone' | 'internal'>('anyone');
  protected readonly linkFolderId = signal(0);
  protected readonly linkName = signal('');
  protected readonly linkFormat = signal<'csv' | 'xlsx'>('xlsx');
  protected readonly linkBusy = signal(false);

  private id = 0;

  protected canEdit(): boolean {
    return this.isNew() || !!this.form()?.canEdit;
  }

  protected canManage(): boolean {
    return this.isNew() || !!this.form()?.canManage;
  }

  async ngOnInit(): Promise<void> {
    const raw = this.route.snapshot.paramMap.get('id');
    this.id = raw ? Number(raw) : 0;
    this.isNew.set(!this.id);
    try {
      if (this.isNew()) {
        this.fields.set([this.blankField()]);
      }
      const f = this.isNew() ? null : await this.api.get(this.id);
      if (f) this.applyForm(f);
      const manage = this.isNew() || !!f?.canManage;
      if (manage) {
        const res = await this.api.folders();
        this.folders.set(res.folders ?? []);
        if (this.folders().length > 0) this.linkFolderId.set(this.folders()[0].id);
        if (f) {
          try {
            const groups = await this.org.groups();
            this.groups.set(groups.groups ?? []);
          } catch {
            this.groups.set([]);
          }
        }
      }
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.loading.set(false);
    }
  }

  private nextTempID = -1;

  private blankField(type: FieldType = 'short_text'): FormField {
    const settings: Record<string, unknown> = {};
    if (type === 'rating') { settings['min'] = 1; settings['max'] = 5; }
    if (type === 'scale') { settings['min'] = 1; settings['max'] = 10; }
    return {
      id: this.nextTempID--, name: '', type, required: false, placeholder: '', helpText: '',
      options: [], settings, position: 0,
    };
  }

  private applyForm(f: FormDefinition): void {
    this.form.set(f);
    this.title.set(f.title ?? '');
    this.description.set(f.description ?? '');
    this.fields.set((f.fields ?? []).map((fld) => ({
      ...fld,
      options: fld.options ?? [],
      settings: fld.settings ?? {},
    })));
    this.limitOnePerUser.set(f.limitOnePerUser !== false);
    this.ipLimit.set(f.ipLimit ?? 1);
    this.shares.set(f.shares ?? []);
  }

  protected pageTitle(): string {
    return this.isNew()
      ? $localize`:@@formBuilder.newForm:New form`
      : $localize`:@@formBuilder.editForm:Edit form`;
  }

  protected saveLabel(): string {
    return this.busy()
      ? $localize`:@@formBuilder.saving:Saving…`
      : $localize`:@@formBuilder.saveForm:Save form`;
  }

  protected fieldHelpLabel(f: FormField): string {
    return f.type === 'section'
      ? $localize`:@@formBuilder.sectionDescription:Section description`
      : $localize`:@@formBuilder.helpText:Help text`;
  }

  protected untitledField(): string { return $localize`:@@formBuilder.untitledField:Untitled field`; }

  protected responseCount(n: number): string {
    return n === 1
      ? $localize`:@@forms.oneResponse:1 response`
      : $localize`:@@forms.nResponses:${n} responses`;
  }

  protected copyLabel(): string { return $localize`:@@formsList.copy:Copy`; }
  protected copiedLabel(): string { return $localize`:@@formsList.copied:Copied`; }

  protected shareSubject(s: FormShare): string {
    if (s.subjectKind === 'group') {
      return s.groupName || $localize`:@@formBuilder.groupFallback:Group`;
    }
    return s.address || '';
  }

  protected permissionLabel(level: string): string {
    switch (level) {
      case 'manage': return $localize`:@@formBuilder.permissionManageLabel:Manage`;
      case 'edit': return $localize`:@@formBuilder.permissionEditLabel:Edit`;
      default: return $localize`:@@formBuilder.permissionFillLabel:Fill`;
    }
  }

  protected isChoice(type: string): boolean {
    return type === 'radio' || type === 'checkboxes' || type === 'select';
  }

  protected hasRange(type: string): boolean {
    return type === 'number' || type === 'rating' || type === 'scale';
  }

  protected optionsText(f: FormField): string {
    return (f.options ?? []).join('\n');
  }

  protected setting(f: FormField, key: string): number | null {
    const v = f.settings?.[key];
    return typeof v === 'number' ? v : v == null ? null : Number(v);
  }

  protected addField(): void {
    const f = this.blankField();
    this.fields.update((list) => [...list, f]);
  }

  protected addSection(): void {
    const section = this.blankField('section');
    section.name = $localize`:@@formBuilder.defaultSection:Section`;
    this.fields.update((list) => [...list, section]);
  }

  protected conditionTargets(f: FormField): FormField[] {
    if (f.type === 'section') return [];
    return this.fields().filter((other) =>
      other.id !== f.id &&
      (other.type === 'checkbox' || other.type === 'radio' || other.type === 'checkboxes' || other.type === 'select'),
    );
  }

  protected conditionTarget(f: FormField): FormField | undefined {
    return this.fields().find((other) => other.id === f.condition?.fieldId);
  }

  protected setConditionTarget(index: number, targetID: number): void {
    const field = this.fields()[index];
    if (!field) return;
    if (!targetID) {
      this.updateField(index, { condition: undefined });
      return;
    }
    const target = this.fields().find((f) => f.id === targetID);
    if (!target) return;
    let operator: FormCondition['operator'] = 'equals';
    let value = target.options?.[0] ?? '';
    if (target.type === 'checkbox') { operator = 'checked'; value = ''; }
    if (target.type === 'checkboxes') { operator = 'includes'; }
    this.updateField(index, { condition: { fieldId: targetID, operator, value } });
  }

  protected setConditionOperator(index: number, operator: FormCondition['operator']): void {
    const field = this.fields()[index];
    if (!field?.condition) return;
    this.updateField(index, { condition: { ...field.condition, operator } });
  }

  protected setConditionValue(index: number, value: string): void {
    const field = this.fields()[index];
    if (!field?.condition) return;
    this.updateField(index, { condition: { ...field.condition, value } });
  }

  protected removeField(index: number): void {
    this.fields.update((list) => this.pruneConditions(list.filter((_, i) => i !== index)));
  }

  private pruneConditions(list: FormField[]): FormField[] {
    const byID = new Map(list.map((f) => [f.id, f]));
    return list.map((f) => {
      if (!f.condition) return f;
      const target = byID.get(f.condition.fieldId);
      if (
        !target ||
        target.id === f.id ||
        (target.type !== 'checkbox' && target.type !== 'radio' &&
          target.type !== 'checkboxes' && target.type !== 'select')
      ) {
        return { ...f, condition: undefined };
      }
      if (target.type === 'checkbox') {
        if (f.condition.operator === 'checked' || f.condition.operator === 'unchecked') return f;
        return { ...f, condition: { fieldId: target.id, operator: 'checked', value: '' } };
      }
      const allowed: FormCondition['operator'][] = target.type === 'checkboxes'
        ? ['includes', 'not_includes']
        : ['equals', 'not_equals'];
      let operator = f.condition.operator;
      if (!allowed.includes(operator)) operator = allowed[0];
      let value = f.condition.value ?? '';
      const options = target.options ?? [];
      if (options.length === 0) return { ...f, condition: undefined };
      if (!options.includes(value)) value = options[0];
      if (operator === f.condition.operator && value === f.condition.value) return f;
      return { ...f, condition: { fieldId: target.id, operator, value } };
    });
  }

  protected moveField(index: number, delta: number): void {
    const list = [...this.fields()];
    const target = index + delta;
    if (target < 0 || target >= list.length) return;
    [list[index], list[target]] = [list[target], list[index]];
    this.fields.set(list);
  }

  protected updateField(index: number, patch: Partial<FormField>): void {
    this.fields.update((list) => this.pruneConditions(list.map((f, i) => {
      if (i !== index) return f;
      let next = { ...f, ...patch };
      if (patch.type) {
        next = this.blankField(patch.type as FieldType);
        next.id = f.id;
        next.name = f.name;
        next.required = f.required;
        next.placeholder = f.placeholder;
        next.helpText = f.helpText;
        next.options = this.isChoice(patch.type) ? f.options : [];
      }
      return next;
    })));
    this.saved.set(false);
  }

  protected setOptions(index: number, text: string): void {
    const options = text.split(/\r?\n/).map((s) => s.trim()).filter(Boolean);
    this.updateField(index, { options });
  }

  protected setSetting(index: number, key: string, raw: string): void {
    const n = Number(raw);
    this.fields.update((list) => list.map((f, i) => {
      if (i !== index) return f;
      const settings = { ...(f.settings ?? {}) };
      if (raw === '' || Number.isNaN(n)) delete settings[key];
      else settings[key] = n;
      return { ...f, settings };
    }));
    this.saved.set(false);
  }

  protected async save(): Promise<void> {
    if (this.busy()) return;
    this.busy.set(true);
    this.error.set('');
    this.saved.set(false);
    try {
      const fieldInputs: FormFieldInput[] = this.fields().map((f) => ({
        id: f.id,
        name: f.name,
        type: f.type,
        required: f.required,
        placeholder: f.placeholder,
        helpText: f.helpText,
        options: f.options ?? [],
        settings: f.settings ?? {},
        ...(f.condition ? { condition: f.condition } : {}),
      }));
      if (this.isNew()) {
        const created = await this.api.create({
          title: this.title(),
          description: this.description(),
          limitOnePerUser: this.limitOnePerUser(),
          ipLimit: this.ipLimit(),
          fields: fieldInputs,
        });
        this.id = created.id;
        this.isNew.set(false);
        this.applyForm(created);
        await this.router.navigate(['/apps/forms', created.id], { replaceUrl: true });
        this.saved.set(true);
      } else {
        const body: Record<string, unknown> = {
          title: this.title(),
          description: this.description(),
          fields: fieldInputs,
        };
        if (this.canManage()) {
          body['limitOnePerUser'] = this.limitOnePerUser();
          body['ipLimit'] = this.ipLimit();
        }
        const updated = await this.api.update(this.id, body as any);
        this.applyForm(updated);
        this.saved.set(true);
      }
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  protected async addShare(): Promise<void> {
    if (this.shareBusy()) return;
    this.shareBusy.set(true);
    this.error.set('');
    try {
      const body: { subjectKind: 'user' | 'group'; address?: string; groupId?: number; level: string } = {
        subjectKind: this.shareKind(),
        level: this.shareLevel(),
      };
      if (this.shareKind() === 'user') {
        if (!this.shareAddress().trim()) throw new Error($localize`:@@formBuilder.enterEmail:Enter an email address.`);
        body.address = this.shareAddress().trim();
      } else {
        if (!this.shareGroupId()) throw new Error($localize`:@@formBuilder.chooseGroupError:Choose a group.`);
        body.groupId = this.shareGroupId();
      }
      const updated = await this.api.addShare(this.id, body);
      this.form.set(updated);
      this.shares.set(updated.shares ?? []);
      this.shareAddress.set('');
      this.shareGroupId.set(0);
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.shareBusy.set(false);
    }
  }

  protected async removeShare(s: FormShare): Promise<void> {
    try {
      const updated = await this.api.removeShare(this.id, s.id);
      this.form.set(updated);
      this.shares.set(updated.shares ?? []);
    } catch (err) {
      this.error.set(errorMessage(err));
    }
  }

  protected audienceLabel(audience: string): string {
    return audience === 'internal'
      ? $localize`:@@formBuilder.audienceInternalBadge:Internal`
      : $localize`:@@formBuilder.audienceAnyoneBadge:Public`;
  }

  protected async addLink(): Promise<void> {
    if (this.linkBusy()) return;
    this.linkBusy.set(true);
    this.error.set('');
    try {
      if (!this.linkFolderId()) {
        throw new Error($localize`:@@formBuilder.chooseLinkFolder:Choose a folder in Files for the link's target file.`);
      }
      const updated = await this.api.createLink(this.id, {
        label: this.linkLabel(),
        audience: this.linkAudience(),
        targetFolderId: this.linkFolderId(),
        targetName: this.linkName(),
        format: this.linkFormat(),
      });
      this.form.set(updated);
      this.linkLabel.set('');
      this.linkName.set('');
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.linkBusy.set(false);
    }
  }

  protected async removeLink(l: FormLink): Promise<void> {
    try {
      const updated = await this.api.deleteLink(this.id, l.id);
      this.form.set(updated);
    } catch (err) {
      this.error.set(errorMessage(err));
    }
  }

  protected async copy(text: string): Promise<void> {
    if (!text) return;
    try {
      await navigator.clipboard.writeText(text);
      this.copied.set(text);
      setTimeout(() => this.copied.set(''), 1500);
    } catch {
      // ignore
    }
  }
}
