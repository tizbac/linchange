import { Component, OnInit, input, output, signal } from '@angular/core';
import { FormsModule } from '@angular/forms';

// The conflict dialog: shown when a conditional save is refused because the
// stored file moved on since the editor read it. The user's work is never
// lost and never forced through — the dialog offers the three honest ways
// out: save the version under another name (the default), overwrite the
// stored one, or discard the local changes. The host component decides what
// each choice does; the dialog only collects the decision.
@Component({
  selector: 'app-file-conflict-dialog',
  standalone: true,
  imports: [FormsModule],
  template: `
    <div
      class="fixed inset-0 z-[60] flex items-center justify-center bg-slate-900/40 p-4"
      role="dialog"
      aria-modal="true"
      aria-labelledby="file-conflict-title"
    >
      <div class="w-full max-w-md rounded-2xl bg-white p-5 shadow-xl ring-1 ring-slate-200">
        <h2
          id="file-conflict-title"
          class="text-base font-semibold text-slate-900"
          i18n="@@files.conflict.title"
        >
          This file changed while you were editing
        </h2>
        <p class="mt-2 text-sm text-slate-600" i18n="@@files.conflict.body">
          A newer version of this file is stored on the server. Your changes are
          not lost — choose what to do with them.
        </p>
        @if (changedAt()) {
          <p class="mt-1 text-xs text-slate-500">
            <span i18n="@@files.conflict.storedAt">Stored version saved</span>
            · {{ changedAt() }}
          </p>
        }
        <label
          class="mt-4 block text-xs font-medium text-slate-600"
          for="file-conflict-name"
          i18n="@@files.conflict.nameLabel"
        >
          Save your version as
        </label>
        <input
          id="file-conflict-name"
          name="file-conflict-name"
          type="text"
          class="mt-1 w-full rounded-md border border-slate-300 px-2 py-1.5 text-sm"
          [ngModel]="name()"
          (ngModelChange)="name.set($event)"
          (keydown.enter)="emitSaveAs()"
        />
        <div class="mt-4 flex flex-wrap justify-end gap-2">
          <button
            type="button"
            class="rounded-lg border border-slate-300 px-3 py-1.5 text-sm text-slate-700 hover:bg-slate-50"
            (click)="discard.emit()"
            i18n="@@files.conflict.discard"
          >
            Discard my changes
          </button>
          <button
            type="button"
            class="rounded-lg border border-rose-300 px-3 py-1.5 text-sm text-rose-700 hover:bg-rose-50"
            (click)="overwrite.emit()"
            i18n="@@files.conflict.overwrite"
          >
            Overwrite
          </button>
          <button
            type="button"
            class="rounded-lg bg-brand-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-brand-700"
            (click)="emitSaveAs()"
            i18n="@@files.conflict.saveAs"
          >
            Save under another name
          </button>
        </div>
      </div>
    </div>
  `,
})
export class FileConflictDialogComponent implements OnInit {
  // The name pre-filled into the input: a suggestion the host made unique
  // against the folder's current contents.
  suggestedName = input.required<string>();
  // A human-readable stamp of when the stored version was saved, when known.
  changedAt = input<string>('');

  saveAs = output<string>();
  overwrite = output<void>();
  discard = output<void>();

  protected readonly name = signal('');

  ngOnInit(): void {
    this.name.set(this.suggestedName());
  }

  protected emitSaveAs(): void {
    const chosen = this.name().trim();
    this.saveAs.emit(chosen || this.suggestedName());
  }
}