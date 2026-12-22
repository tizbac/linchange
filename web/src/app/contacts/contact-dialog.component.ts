import {
  Component,
  EventEmitter,
  HostListener,
  Input,
  OnInit,
  Output,
  computed,
  inject,
  signal,
} from '@angular/core';
import { FormsModule } from '@angular/forms';
import { ContactsApi } from '../core/contacts/contacts-api';
import {
  AddressBook,
  Contact,
  ContactInput,
} from '../core/contacts/contacts.models';
import { errorMessage } from '../core/http-error';

// ContactDialog is the composer's answer to an address that is not (yet) a
// card: "add to contacts" opens it in add mode with the address prefilled and
// every field a card can hold, "show contact" opens a known card in view mode.
// The contacts page keeps its own inline editor; this dialog exists so the
// composer never has to leave the message being written.
@Component({
  selector: 'app-contact-dialog',
  standalone: true,
  imports: [FormsModule],
  template: `
    <div
      class="fixed inset-0 z-50 flex items-start justify-center overflow-y-auto bg-slate-900/40 px-4 py-10"
      data-testid="contact-dialog-backdrop"
      (click)="close()"
    >
      <div
        class="w-full max-w-2xl rounded-2xl bg-white p-6 shadow-xl"
        role="dialog"
        aria-modal="true"
        (click)="$event.stopPropagation()"
      >
        <div class="flex items-start justify-between gap-3">
          <div>
            <h2 class="text-lg font-semibold text-slate-900">
              @if (mode === 'add') {
                <span i18n="@@contactsDialog.addTitle">Add to contacts</span>
              } @else {
                <span>{{ contact?.displayName || contact?.emails?.[0]?.value }}</span>
              }
            </h2>
            @if (mode === 'view' && bookName()) {
              <p class="mt-0.5 text-xs text-slate-500">{{ bookName() }}</p>
            }
          </div>
          <button
            type="button"
            class="rounded px-2 py-1 text-slate-500 hover:bg-slate-100"
            [attr.aria-label]="closeLabel"
            (click)="close()"
          >
            ×
          </button>
        </div>

        @if (error()) {
          <p class="mt-3 text-sm text-rose-600" data-testid="contact-dialog-error">{{ error() }}</p>
        }

        @if (mode === 'add') {
          @if (booksLoading()) {
            <p class="mt-4 text-sm text-slate-500" i18n="@@contactsDialog.loading">Loading…</p>
          } @else if (writeBooks().length === 0) {
            <p class="mt-4 text-sm text-slate-500" i18n="@@contactsDialog.noBook">
              You do not have an address book you can write to.
            </p>
          } @else {
            <form class="mt-4 grid gap-4 sm:grid-cols-2" (ngSubmit)="save()">
              <label class="block sm:col-span-2">
                <span class="text-sm font-medium text-slate-700" i18n="@@contactsDialog.book">
                  Address book
                </span>
                <select class="{{ inputClass }} bg-white" name="book" [(ngModel)]="bookId">
                  @for (book of writeBooks(); track book.id) {
                    <option [ngValue]="book.id">{{ book.name }}</option>
                  }
                </select>
              </label>

              <label class="block sm:col-span-2">
                <span class="text-sm font-medium text-slate-700" i18n="@@contactsDialog.displayName">
                  Display name
                </span>
                <input class="{{ inputClass }}" name="displayName" [(ngModel)]="draft.displayName" />
              </label>
              <label class="block">
                <span class="text-sm font-medium text-slate-700" i18n="@@contactsDialog.firstName">
                  First name
                </span>
                <input class="{{ inputClass }}" name="firstName" [(ngModel)]="draft.firstName" />
              </label>
              <label class="block">
                <span class="text-sm font-medium text-slate-700" i18n="@@contactsDialog.lastName">
                  Last name
                </span>
                <input class="{{ inputClass }}" name="lastName" [(ngModel)]="draft.lastName" />
              </label>

              <fieldset class="sm:col-span-2">
                <legend class="text-sm font-medium text-slate-700" i18n="@@contactsDialog.emails">
                  Email addresses
                </legend>
                @for (email of draft.emails ?? []; track $index) {
                  <div class="mt-2 flex gap-2">
                    <select class="{{ inputClass }} w-28 bg-white" [name]="'emailType' + $index" [(ngModel)]="email.type">
                      <option value="work" i18n="@@contactsDialog.work">Work</option>
                      <option value="cell" i18n="@@contactsDialog.mobile">Mobile</option>
                      <option value="home" i18n="@@contactsDialog.home">Home</option>
                      <option value="other" i18n="@@contactsDialog.other">Other</option>
                    </select>
                    <input
                      class="{{ inputClass }}"
                      [name]="'emailValue' + $index"
                      type="email"
                      [(ngModel)]="email.value"
                    />
                    <button
                      type="button"
                      (click)="removeEmail($index)"
                      class="text-xs text-rose-600"
                      i18n="@@contactsDialog.removeEmail"
                    >
                      Remove
                    </button>
                  </div>
                }
                <button
                  type="button"
                  (click)="addEmail()"
                  class="mt-2 text-xs font-medium text-brand-700"
                  i18n="@@contactsDialog.addEmail"
                >
                  + Add email
                </button>
              </fieldset>

              <fieldset class="sm:col-span-2">
                <legend class="text-sm font-medium text-slate-700" i18n="@@contactsDialog.phones">
                  Phone numbers
                </legend>
                @for (phone of draft.phones ?? []; track $index) {
                  <div class="mt-2 flex gap-2">
                    <select class="{{ inputClass }} w-28 bg-white" [name]="'phoneType' + $index" [(ngModel)]="phone.type">
                      <option value="work" i18n="@@contactsDialog.work2">Work</option>
                      <option value="cell" i18n="@@contactsDialog.mobile2">Mobile</option>
                      <option value="home" i18n="@@contactsDialog.home2">Home</option>
                      <option value="fax" i18n="@@contactsDialog.fax">Fax</option>
                      <option value="other" i18n="@@contactsDialog.other2">Other</option>
                    </select>
                    <input
                      class="{{ inputClass }}"
                      [name]="'phoneValue' + $index"
                      type="tel"
                      [(ngModel)]="phone.value"
                    />
                    <button
                      type="button"
                      (click)="removePhone($index)"
                      class="text-xs text-rose-600"
                      i18n="@@contactsDialog.removePhone"
                    >
                      Remove
                    </button>
                  </div>
                }
                <button
                  type="button"
                  (click)="addPhone()"
                  class="mt-2 text-xs font-medium text-brand-700"
                  i18n="@@contactsDialog.addPhone"
                >
                  + Add phone
                </button>
              </fieldset>

              <label class="block">
                <span class="text-sm font-medium text-slate-700" i18n="@@contactsDialog.organization">
                  Organization
                </span>
                <input class="{{ inputClass }}" name="organization" [(ngModel)]="draft.organization" />
              </label>
              <label class="block">
                <span class="text-sm font-medium text-slate-700" i18n="@@contactsDialog.department">
                  Department
                </span>
                <input class="{{ inputClass }}" name="department" [(ngModel)]="draft.department" />
              </label>
              <label class="block">
                <span class="text-sm font-medium text-slate-700" i18n="@@contactsDialog.title">
                  Job title
                </span>
                <input class="{{ inputClass }}" name="title" [(ngModel)]="draft.title" />
              </label>
              <label class="block">
                <span class="text-sm font-medium text-slate-700" i18n="@@contactsDialog.website">
                  Website
                </span>
                <input class="{{ inputClass }}" name="website" [(ngModel)]="draft.website" />
              </label>

              <fieldset class="sm:col-span-2">
                <legend class="text-sm font-medium text-slate-700" i18n="@@contactsDialog.address">
                  Address
                </legend>
                <div class="mt-2 grid gap-2 sm:grid-cols-2">
                  <input class="{{ inputClass }}" name="street" placeholder="Street" i18n-placeholder="@@contactsDialog.street" [(ngModel)]="draft.addresses![0].street" />
                  <input class="{{ inputClass }}" name="city" placeholder="City" i18n-placeholder="@@contactsDialog.city" [(ngModel)]="draft.addresses![0].city" />
                  <input class="{{ inputClass }}" name="region" placeholder="State / region" i18n-placeholder="@@contactsDialog.region" [(ngModel)]="draft.addresses![0].region" />
                  <input class="{{ inputClass }}" name="postalCode" placeholder="Postal code" i18n-placeholder="@@contactsDialog.postalCode" [(ngModel)]="draft.addresses![0].postalCode" />
                  <input class="{{ inputClass }}" name="country" placeholder="Country" i18n-placeholder="@@contactsDialog.country" [(ngModel)]="draft.addresses![0].country" />
                </div>
              </fieldset>

              <label class="block">
                <span class="text-sm font-medium text-slate-700" i18n="@@contactsDialog.birthday">
                  Birthday
                </span>
                <input class="{{ inputClass }}" name="birthday" type="date" [(ngModel)]="draft.birthday" />
              </label>
              <label class="block sm:col-span-2">
                <span class="text-sm font-medium text-slate-700" i18n="@@contactsDialog.notes">Notes</span>
                <textarea class="{{ inputClass }}" name="notes" rows="3" [(ngModel)]="draft.notes"></textarea>
              </label>

              <div class="flex gap-2 sm:col-span-2">
                <button
                  type="submit"
                  [disabled]="busy() || !canSaveNow()"
                  class="rounded-lg bg-brand-700 px-4 py-2 text-sm font-medium text-white hover:bg-brand-800 disabled:opacity-50"
                  i18n="@@contactsDialog.save"
                >
                  Save
                </button>
                <button
                  type="button"
                  (click)="close()"
                  class="rounded-lg border border-slate-300 px-4 py-2 text-sm font-medium text-slate-700 hover:bg-slate-50"
                  i18n="@@contactsDialog.cancel"
                >
                  Cancel
                </button>
              </div>
            </form>
          }
        } @else if (contact; as card) {
          <dl class="mt-4 grid gap-x-6 gap-y-3 sm:grid-cols-2">
            @if (card.displayName) {
              <div>
                <dt class="text-xs font-medium uppercase tracking-wide text-slate-400" i18n="@@contactsDialog.viewName">Name</dt>
                <dd class="text-sm text-slate-800">{{ card.displayName }}</dd>
              </div>
            }
            @if (card.firstName || card.lastName) {
              <div>
                <dt class="text-xs font-medium uppercase tracking-wide text-slate-400" i18n="@@contactsDialog.viewPerson">Full name</dt>
                <dd class="text-sm text-slate-800">{{ personName(card) }}</dd>
              </div>
            }
            @if (card.emails?.length) {
              <div>
                <dt class="text-xs font-medium uppercase tracking-wide text-slate-400" i18n="@@contactsDialog.viewEmails">Email</dt>
                <dd class="text-sm text-slate-800">
                  @for (email of card.emails; track $index) {
                    <span class="block">{{ email.value }}<span class="text-xs text-slate-400"> · {{ email.type }}</span></span>
                  }
                </dd>
              </div>
            }
            @if (card.phones?.length) {
              <div>
                <dt class="text-xs font-medium uppercase tracking-wide text-slate-400" i18n="@@contactsDialog.viewPhones">Phone</dt>
                <dd class="text-sm text-slate-800">
                  @for (phone of card.phones; track $index) {
                    <span class="block">{{ phone.value }}<span class="text-xs text-slate-400"> · {{ phone.type }}</span></span>
                  }
                </dd>
              </div>
            }
            @if (card.organization) {
              <div>
                <dt class="text-xs font-medium uppercase tracking-wide text-slate-400" i18n="@@contactsDialog.viewOrganization">Organization</dt>
                <dd class="text-sm text-slate-800">{{ card.organization }}</dd>
              </div>
            }
            @if (card.department) {
              <div>
                <dt class="text-xs font-medium uppercase tracking-wide text-slate-400" i18n="@@contactsDialog.viewDepartment">Department</dt>
                <dd class="text-sm text-slate-800">{{ card.department }}</dd>
              </div>
            }
            @if (card.title) {
              <div>
                <dt class="text-xs font-medium uppercase tracking-wide text-slate-400" i18n="@@contactsDialog.viewTitle">Job title</dt>
                <dd class="text-sm text-slate-800">{{ card.title }}</dd>
              </div>
            }
            @if (card.addresses?.length) {
              <div class="sm:col-span-2">
                <dt class="text-xs font-medium uppercase tracking-wide text-slate-400" i18n="@@contactsDialog.viewAddress">Address</dt>
                @for (address of card.addresses; track $index) {
                  <dd class="text-sm text-slate-800">{{ addressLine(address) }}</dd>
                }
              </div>
            }
            @if (card.website) {
              <div>
                <dt class="text-xs font-medium uppercase tracking-wide text-slate-400" i18n="@@contactsDialog.viewWebsite">Website</dt>
                <dd class="text-sm">
                  <a class="text-brand-700 hover:underline" [href]="card.website" target="_blank" rel="noopener">{{ card.website }}</a>
                </dd>
              </div>
            }
            @if (card.birthday) {
              <div>
                <dt class="text-xs font-medium uppercase tracking-wide text-slate-400" i18n="@@contactsDialog.viewBirthday">Birthday</dt>
                <dd class="text-sm text-slate-800">{{ card.birthday }}</dd>
              </div>
            }
            @if (card.notes) {
              <div class="sm:col-span-2">
                <dt class="text-xs font-medium uppercase tracking-wide text-slate-400" i18n="@@contactsDialog.viewNotes">Notes</dt>
                <dd class="whitespace-pre-wrap text-sm text-slate-800">{{ card.notes }}</dd>
              </div>
            }
          </dl>
          <div class="mt-5 flex justify-end">
            <button
              type="button"
              (click)="close()"
              class="rounded-lg border border-slate-300 px-4 py-2 text-sm font-medium text-slate-700 hover:bg-slate-50"
              i18n="@@contactsDialog.close"
            >
              Close
            </button>
          </div>
        }
      </div>
    </div>
  `,
})
export class ContactDialogComponent implements OnInit {
  private readonly api = inject(ContactsApi);

  /** 'add' opens the form for a new card, 'view' renders an existing one. */
  @Input({ required: true }) mode!: 'add' | 'view';
  /** Add mode: the address the user right-clicked, prefilled into the form. */
  @Input() address = '';
  /** Add mode: the display name the address carried, when it had one. */
  @Input() name = '';
  /** View mode: the card to render. */
  @Input() contact?: Contact;
  /** Emitted after a card was created, so the caller can refresh its lists. */
  @Output() readonly saved = new EventEmitter<void>();
  @Output() readonly closed = new EventEmitter<void>();

  protected readonly inputClass =
    'mt-1 w-full rounded-lg border border-slate-300 px-3 py-2 text-sm focus:border-brand-500 focus:outline-none focus:ring-1 focus:ring-brand-500';
  protected readonly closeLabel = $localize`:@@contactsDialog.closeLabel:Close`;

  protected readonly error = signal('');
  protected readonly busy = signal(false);
  protected readonly booksLoading = signal(false);
  protected readonly books = signal<AddressBook[]>([]);
  protected readonly bookId = signal<number | null>(null);
  protected draft: ContactInput = this.emptyDraft();

  /** Only books the user may write to are offered: the dialog creates cards. */
  protected readonly writeBooks = computed(() =>
    this.books().filter((book) => book.level === 'write'),
  );

  protected readonly bookName = computed(() => {
    const contact = this.contact;
    if (!contact) return '';
    return this.books().find((book) => book.id === contact.bookId)?.name ?? '';
  });

  /** The server falls back to first/last name and then to the first email,
   *  so a card with any of those is worth saving. This is a method rather
   *  than a computed because the draft is a plain form object: the binding
   *  has to re-read it on every change detection cycle. */
  protected canSaveNow(): boolean {
    const draft = this.draft;
    return Boolean(
      this.bookId() !== null &&
        (draft.displayName?.trim() ||
          draft.firstName?.trim() ||
          draft.lastName?.trim() ||
          (draft.emails ?? []).some((email) => email.value.trim())),
    );
  }

  ngOnInit(): void {
    void this.load();
  }

  @HostListener('document:keydown.escape')
  protected onEscape(): void {
    this.close();
  }

  private async load(): Promise<void> {
    this.draft = this.startDraft();
    if (this.mode === 'add') {
      this.booksLoading.set(true);
    }
    try {
      const res = await this.api.listBooks();
      this.books.set(res.books ?? []);
      if (this.mode === 'add') {
        const writable = this.writeBooks();
        // The personal book is the natural home for a address picked out of a
        // message; it is also the first book the server lists.
        this.bookId.set(writable[0]?.id ?? null);
      }
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.booksLoading.set(false);
    }
  }

  private startDraft(): ContactInput {
    const draft = this.emptyDraft();
    if (this.mode !== 'add') return draft;
    if (this.name.trim()) draft.displayName = this.name.trim();
    if (this.address.trim()) {
      draft.emails = [{ type: 'work', value: this.address.trim() }];
    }
    return draft;
  }

  private emptyDraft(): ContactInput {
    return {
      displayName: '',
      firstName: '',
      lastName: '',
      emails: [{ type: 'work', value: '' }],
      phones: [{ type: 'work', value: '' }],
      organization: '',
      department: '',
      title: '',
      addresses: [{ type: 'work', street: '', city: '', region: '', postalCode: '', country: '' }],
      website: '',
      notes: '',
      birthday: '',
    };
  }

  protected addEmail(): void {
    this.draft.emails = [...(this.draft.emails ?? []), { type: 'work', value: '' }];
  }

  protected personName(card: Contact): string {
    return [card.firstName, card.lastName].filter((part) => part && part.trim()).join(' ');
  }

  protected addressLine(address: NonNullable<Contact['addresses']>[number]): string {
    return [
      address.street,
      address.city,
      address.region,
      address.postalCode,
      address.country,
    ]
      .filter((part) => part && part.trim())
      .join(', ');
  }

  protected removeEmail(index: number): void {
    this.draft.emails = (this.draft.emails ?? []).filter((_, i) => i !== index);
  }

  protected addPhone(): void {
    this.draft.phones = [...(this.draft.phones ?? []), { type: 'work', value: '' }];
  }

  protected removePhone(index: number): void {
    this.draft.phones = (this.draft.phones ?? []).filter((_, i) => i !== index);
  }

  protected async save(): Promise<void> {
    const bookId = this.bookId();
    if (this.busy() || bookId === null || !this.canSaveNow()) return;
    this.busy.set(true);
    this.error.set('');
    try {
      await this.api.createContact(bookId, this.draft);
      this.saved.emit();
      this.closed.emit();
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  protected close(): void {
    this.closed.emit();
  }
}