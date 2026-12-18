import { NgClass } from '@angular/common';
import {
  ChangeDetectionStrategy,
  Component,
  ElementRef,
  computed,
  inject,
  signal,
  viewChild,
} from '@angular/core';
import { FormsModule } from '@angular/forms';
import { Router, RouterLink, ActivatedRoute } from '@angular/router';
import { ContactsApi } from '../core/contacts/contacts-api';
import { Suggestion } from '../core/contacts/contacts.models';
import { errorMessage } from '../core/http-error';
import { MeetingsApi } from '../core/meetings/meetings-api';
import { MeetingDraft, MeetingListItem } from '../core/meetings/meetings.models';
import { formatWhen, partStatLabel } from '../core/meetings/meetings.ui';
import { OrganizationApi, OrganizationGroup } from '../core/organization/organization-api';

// browserZone is the zone this browser displays times in; it becomes the
// meeting's display timezone unless the organiser changes it.
function browserZone(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC';
  } catch {
    return 'UTC';
  }
}

// Default form values start the meeting tomorrow at ten, in the browser's own
// zone - the shape of a booking somebody is about to type over anyway, and
// one that is always in the future rather than today at a time already past.
function defaults() {
  const d = new Date(Date.now() + 24 * 3600 * 1000);
  const date = `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`;
  return { date, start: '10:00', end: '11:00' };
}

@Component({
  selector: 'app-meetings',
  standalone: true,
  imports: [NgClass, FormsModule, RouterLink],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <main class="mx-auto max-w-4xl px-6 py-10">
      <header class="flex items-center justify-between">
        <div>
          <h1 class="text-3xl font-semibold tracking-tight text-slate-900" i18n="@@meetings.title">
            Meetings
          </h1>
          <p class="mt-1 text-sm text-slate-500" i18n="@@meetings.intro">
            A meeting is a calendar event with an invitation: every guest is mailed a link that
            works whether or not they have an account here.
          </p>
        </div>
        <button
          type="button"
          (click)="creating.update((v) => !v)"
          class="rounded-lg bg-brand-700 px-4 py-2 text-sm font-medium text-white hover:bg-brand-800 transition-colors"
        >
          @if (creating()) {
            <span i18n="@@meetings.close">Close</span>
          } @else {
            <span i18n="@@meetings.new">New meeting</span>
          }
        </button>
      </header>

      @if (hostLink()) {
        <!-- The created webinar's external host needs this link to join as the
             presenter. It is a capability, so it is shown here once and copied
             or mailed from here, never carried in a page URL. -->
        <section class="mt-6 rounded-2xl border border-emerald-200 bg-emerald-50 p-4">
          <div class="flex items-start justify-between gap-3">
            <p class="text-sm text-emerald-800" i18n="@@meetings.hostLinkBody">
              <span class="font-medium">Webinar created.</span>
              Send this dedicated link to the host so they can open the room as the presenter:
            </p>
            <button
              type="button"
              class="shrink-0 rounded px-2 py-1 text-xs text-emerald-700 hover:bg-emerald-100"
              (click)="dismissHostLink()"
              i18n="@@meetings.hostLinkDismiss"
            >
              Dismiss
            </button>
          </div>
          @if (hostLinkAddress()) {
            <p class="mt-1 text-xs text-emerald-700">Host: {{ hostLinkAddress() }}</p>
          }
          <div class="mt-2 flex items-center gap-2">
            <code
              class="min-w-0 flex-1 truncate rounded-lg border border-emerald-200 bg-white px-3 py-2 text-xs text-slate-700"
              >{{ hostLink() }}</code
            >
            <button
              type="button"
              class="shrink-0 rounded-lg bg-emerald-600 px-3 py-2 text-xs font-medium text-white hover:bg-emerald-700"
              (click)="copyHostLink()"
              i18n="@@meetings.hostLinkCopy"
            >
              Copy link
            </button>
          </div>
        </section>
      }

      @if (creating()) {
        <section class="mt-6 rounded-2xl bg-white p-6 shadow-sm ring-1 ring-slate-200">
          <h2 class="text-lg font-semibold text-slate-900" i18n="@@meetings.newTitle">
            New meeting
          </h2>

          <div class="mt-4 grid gap-4 sm:grid-cols-2">
            <label class="block sm:col-span-2">
              <span class="text-sm font-medium text-slate-700" i18n="@@meetings.titleLabel"
                >Title</span
              >
              <input
                type="text"
                [(ngModel)]="title"
                name="title"
                placeholder="Design review"
                i18n-placeholder="@@meetings.titlePlaceholder"
                class="mt-1 w-full rounded-lg border border-slate-300 px-3 py-2 text-sm focus:border-brand-500 focus:outline-none focus:ring-1 focus:ring-brand-500"
              />
            </label>

            <label class="block">
              <span class="text-sm font-medium text-slate-700" i18n="@@meetings.date">Date</span>
              <input
                type="date"
                [(ngModel)]="date"
                name="date"
                class="mt-1 w-full rounded-lg border border-slate-300 px-3 py-2 text-sm focus:border-brand-500 focus:outline-none focus:ring-1 focus:ring-brand-500"
              />
            </label>
            <div class="grid grid-cols-2 gap-3">
              <label class="block">
                <span class="text-sm font-medium text-slate-700" i18n="@@meetings.from">From</span>
                <input
                  type="time"
                  [(ngModel)]="startTime"
                  name="startTime"
                  class="mt-1 w-full rounded-lg border border-slate-300 px-3 py-2 text-sm focus:border-brand-500 focus:outline-none focus:ring-1 focus:ring-brand-500"
                />
              </label>
              <label class="block">
                <span class="text-sm font-medium text-slate-700" i18n="@@meetings.to">To</span>
                <input
                  type="time"
                  [(ngModel)]="endTime"
                  name="endTime"
                  class="mt-1 w-full rounded-lg border border-slate-300 px-3 py-2 text-sm focus:border-brand-500 focus:outline-none focus:ring-1 focus:ring-brand-500"
                />
              </label>
            </div>

            <label class="block sm:col-span-2">
              <span class="text-sm font-medium text-slate-700" i18n="@@meetings.guestsLabel">
                Guests
                <span class="font-normal text-slate-400"
                  >— one per line, "Bob &lt;bob&#64;example.com&gt;" or just the address</span
                >
              </span>
              <textarea
                [(ngModel)]="attendeesText"
                name="attendees"
                rows="3"
                placeholder="bob@example.com&#10;carol@outside.example"
                i18n-placeholder="@@meetings.guestsPlaceholder"
                class="mt-1 w-full rounded-lg border border-slate-300 px-3 py-2 text-sm font-mono focus:border-brand-500 focus:outline-none focus:ring-1 focus:ring-brand-500"
              ></textarea>
            </label>

            <!-- The same search the composer uses, with the book each
                 candidate came from, so an invitee from a personal address
                 book is visibly different from one in the company directory. -->
            <div class="relative sm:col-span-2">
              <span class="text-sm font-medium text-slate-700" i18n="@@meetings.contactsLabel">
                Add from contacts
                <span class="font-normal text-slate-400"
                  >— search your books and the organization directory</span
                >
              </span>
              <input
                class="mt-1 w-full rounded-lg border border-slate-300 px-3 py-2 text-sm focus:border-brand-500 focus:outline-none focus:ring-1 focus:ring-brand-500"
                name="contactQuery"
                autocomplete="off"
                [(ngModel)]="contactQuery"
                (ngModelChange)="searchContacts()"
                placeholder="Name, address, phone or organization"
                i18n-placeholder="@@meetings.contactsPlaceholder"
              />
              @if (suggestions().length > 0) {
                <ul
                  class="absolute z-10 mt-1 max-h-64 w-full overflow-auto rounded-lg border border-slate-200 bg-white shadow-lg"
                >
                  @for (s of suggestions(); track s.address) {
                    <li>
                      <button
                        type="button"
                        class="flex w-full items-center gap-2 px-3 py-2 text-left text-sm hover:bg-slate-50"
                        (click)="addSuggestion(s)"
                      >
                        <span class="min-w-0 flex-1">
                          <span class="block truncate font-medium text-slate-800">
                            {{ s.displayName || s.address }}
                          </span>
                          <span class="block truncate text-xs text-slate-500">{{ s.address }}</span>
                        </span>
                        <span
                          class="shrink-0 rounded bg-brand-50 px-1.5 py-0.5 text-[10px] font-medium text-brand-700"
                        >
                          {{ s.source }}
                        </span>
                      </button>
                    </li>
                  }
                </ul>
              }
            </div>

            <!-- Groups invite people who have not been written down: the
                 server expands each one into guests when the meeting is
                 created, so a colleague who joins on Tuesday is in Wednesday's
                 meeting without this list being rewritten. -->
            <div class="sm:col-span-2">
              <span class="text-sm font-medium text-slate-700" i18n="@@meetings.groupsLabel">
                Groups
                <span class="font-normal text-slate-400"
                  >— invited whole, at whatever they hold when the invitation goes out</span
                >
              </span>
              @if (orgGroups().length > 0) {
                <div class="mt-1 flex flex-wrap gap-2">
                  @for (g of orgGroups(); track g.id) {
                    <label
                      class="inline-flex cursor-pointer items-center gap-2 rounded-lg border px-3 py-1.5 text-sm transition-colors"
                      [ngClass]="
                        invitedGroups().includes(g.id)
                          ? 'border-brand-500 bg-brand-50 text-brand-800'
                          : 'border-slate-300 text-slate-700 hover:bg-slate-50'
                      "
                    >
                      <input
                        type="checkbox"
                        class="h-4 w-4 rounded border-slate-300 text-brand-600 focus:ring-brand-500"
                        [checked]="invitedGroups().includes(g.id)"
                        (change)="toggleGroup(g)"
                      />
                      {{ g.name }}
                      <span
                        class="text-xs"
                        [ngClass]="
                          invitedGroups().includes(g.id) ? 'text-brand-600' : 'text-slate-400'
                        "
                      >
                        {{ g.everyone ? wholeOrganization : memberCount(g.member_count) }}
                      </span>
                    </label>
                  }
                </div>
              } @else {
                <p class="mt-1 text-sm text-slate-400" i18n="@@meetings.noGroups">
                  Your organization has no groups — invite people by address above.
                </p>
              }
            </div>

            <!-- A webinar is chosen here, with the invitation, so every guest
                 knows before they join that only the organiser will speak. -->
            <label
              class="flex items-start gap-3 rounded-lg border border-slate-200 p-3 sm:col-span-2"
            >
              <input
                type="checkbox"
                [(ngModel)]="oneWay"
                name="oneWay"
                class="mt-0.5 h-4 w-4 rounded border-slate-300 text-brand-600 focus:ring-brand-500"
              />
              <span>
                <span class="text-sm font-medium text-slate-700" i18n="@@meetings.oneWay"
                  >One-way conference (webinar)</span
                >
                <span class="block text-xs text-slate-400" i18n="@@meetings.oneWayHint">
                  Only you speak. Guests stay muted and can raise a hand to ask for the floor.
                </span>
              </span>
            </label>

            @if (oneWay) {
              <!-- The webinar's host is named explicitly: any user of the
                   organization from the contact search, or an external
                   presenter typed as an address, who then gets a dedicated
                   link to open the room with. -->
              <div class="relative sm:col-span-2">
                <span class="text-sm font-medium text-slate-700" i18n="@@meetings.hostLabel">
                  Host
                  <span class="font-normal text-slate-400">
                    — the webinar's speaker; left empty, you host
                  </span>
                </span>
                <input
                  type="text"
                  name="host"
                  autocomplete="off"
                  [(ngModel)]="hostAddress"
                  (ngModelChange)="searchHostContacts()"
                  placeholder="host@your-org.example or an external address"
                  i18n-placeholder="@@meetings.hostPlaceholder"
                  class="mt-1 w-full rounded-lg border border-slate-300 px-3 py-2 text-sm focus:border-brand-500 focus:outline-none focus:ring-1 focus:ring-brand-500"
                />
                @if (hostSuggestions().length > 0) {
                  <ul
                    class="absolute z-10 mt-1 max-h-64 w-full overflow-auto rounded-lg border border-slate-200 bg-white shadow-lg"
                  >
                    @for (s of hostSuggestions(); track s.address) {
                      <li>
                        <button
                          type="button"
                          class="flex w-full items-center gap-2 px-3 py-2 text-left text-sm hover:bg-slate-50"
                          (click)="pickHost(s)"
                        >
                          <span class="min-w-0 flex-1">
                            <span class="block truncate font-medium text-slate-800">
                              {{ s.displayName || s.address }}
                            </span>
                            <span class="block truncate text-xs text-slate-500">{{ s.address }}</span>
                          </span>
                          <span
                            class="shrink-0 rounded bg-brand-50 px-1.5 py-0.5 text-[10px] font-medium text-brand-700"
                          >
                            {{ s.source }}
                          </span>
                        </button>
                      </li>
                    }
                  </ul>
                }
                <span class="mt-1 block text-xs text-slate-400" i18n="@@meetings.hostExternalHint">
                  An external host is mailed the invitation and gets a dedicated link to join as the
                  presenter.
                </span>
              </div>
            }

            <label class="block">
              <span class="text-sm font-medium text-slate-700" i18n="@@meetings.expiryLabel"
                >Room available for (hours)</span
              >
              <input
                type="number"
                min="1"
                max="24"
                [(ngModel)]="expiryHours"
                name="expiryHours"
                class="mt-1 w-full rounded-lg border border-slate-300 px-3 py-2 text-sm focus:border-brand-500 focus:outline-none focus:ring-1 focus:ring-brand-500"
              />
              <span class="mt-1 block text-xs text-slate-400" i18n="@@meetings.expiryHint">
                The link and room stop working this long after the meeting ends. Default 12, maximum
                24.
              </span>
            </label>

            <label class="block">
              <span class="text-sm font-medium text-slate-700" i18n="@@meetings.location">
                Location
                <span class="font-normal text-slate-400">(optional; the join link fills in)</span>
              </span>
              <input
                type="text"
                [(ngModel)]="location"
                name="location"
                placeholder="Room 3 or a link"
                i18n-placeholder="@@meetings.locationPlaceholder"
                class="mt-1 w-full rounded-lg border border-slate-300 px-3 py-2 text-sm focus:border-brand-500 focus:outline-none focus:ring-1 focus:ring-brand-500"
              />
            </label>
            <label class="block">
              <span class="text-sm font-medium text-slate-700" i18n="@@meetings.timezone"
                >Shown in</span
              >
              <input
                type="text"
                [(ngModel)]="timezone"
                name="timezone"
                class="mt-1 w-full rounded-lg border border-slate-300 px-3 py-2 text-sm focus:border-brand-500 focus:outline-none focus:ring-1 focus:ring-brand-500"
              />
            </label>

            <label class="block sm:col-span-2">
              <span class="text-sm font-medium text-slate-700" i18n="@@meetings.description">
                Description <span class="font-normal text-slate-400">(optional)</span>
              </span>
              <textarea
                [(ngModel)]="description"
                name="description"
                rows="2"
                class="mt-1 w-full rounded-lg border border-slate-300 px-3 py-2 text-sm focus:border-brand-500 focus:outline-none focus:ring-1 focus:ring-brand-500"
              ></textarea>
            </label>
          </div>

          @if (formError) {
            <p class="mt-3 text-sm text-rose-600">{{ formError }}</p>
          }

          <div class="mt-4 flex items-center gap-3">
            <button
              type="button"
              [disabled]="saving()"
              (click)="create()"
              class="rounded-lg bg-brand-700 px-4 py-2 text-sm font-medium text-white hover:bg-brand-800 disabled:opacity-50 transition-colors"
            >
              @if (saving()) {
                <span i18n="@@meetings.inviting">Inviting…</span>
              } @else {
                <span i18n="@@meetings.create">Create and invite</span>
              }
            </button>
            <span class="text-sm text-slate-500" i18n="@@meetings.inviteHint"
              >Invitations go out immediately, one per guest.</span
            >
          </div>
        </section>
      }

      @if (loadError) {
        <p class="mt-6 text-sm text-rose-600">{{ loadError }}</p>
      }

      <div class="mt-8 flex flex-wrap items-center justify-between gap-3">
        <h2
          class="text-sm font-semibold uppercase tracking-wide text-slate-500"
          i18n="@@meetings.listTitle"
        >
          Your meetings
        </h2>
        <label class="inline-flex cursor-pointer items-center gap-2 text-sm text-slate-600">
          <input
            type="checkbox"
            class="h-4 w-4 rounded border-slate-300 text-brand-600 focus:ring-brand-500"
            [checked]="includeExpired"
            (change)="toggleExpired()"
          />
          <span i18n="@@meetings.showExpired">Show expired</span>
        </label>
      </div>

      <section class="mt-3">
        @if (loading()) {
          <p class="text-sm text-slate-500" i18n="@@meetings.loading">Loading…</p>
        } @else if (items().length === 0) {
          <div class="rounded-2xl bg-white p-8 text-center shadow-sm ring-1 ring-slate-200">
            <p class="text-sm text-slate-500" i18n="@@meetings.empty">
              No meetings yet. Create one and the guests are mailed their links.
            </p>
          </div>
        } @else {
          <div
            #meetingsScroller
            class="h-[32rem] overflow-y-auto rounded-2xl"
            (scroll)="onMeetingsScroll($event)"
          >
            <!-- Infinite scroll: pages arrive as the end comes into view, and only
                 the rows around the viewport are in the DOM. -->
            <div [style.height.px]="meetingTopPad()"></div>
            @for (m of visibleMeetings(); track m.uid) {
              <div [style.height.px]="meetingRowHeight">
                <a
                  [routerLink]="['/meetings', m.uid]"
                  [style.height.px]="meetingRowHeight - 12"
                  class="block overflow-hidden rounded-2xl bg-white p-4 shadow-sm ring-1 ring-slate-200 transition-colors hover:ring-brand-400"
                >
                  <div class="flex items-start justify-between gap-4">
                    <div class="min-w-0">
                      <div class="flex items-center gap-2">
                        <span class="truncate font-medium text-slate-900">{{ m.title }}</span>
                        @if (m.cancelled) {
                          <span
                            class="rounded bg-rose-100 px-2 py-0.5 text-xs font-medium text-rose-700"
                            i18n="@@meetings.cancelled"
                            >Cancelled</span
                          >
                        }
                        @if (m.expired) {
                          <span
                            class="rounded bg-slate-200 px-2 py-0.5 text-xs font-medium text-slate-600"
                            i18n="@@meetings.expired"
                            >Expired</span
                          >
                        }
                        <span
                          class="rounded px-2 py-0.5 text-xs font-medium"
                          [ngClass]="
                            m.role === 'organizer'
                              ? 'bg-brand-100 text-brand-800'
                              : 'bg-slate-100 text-slate-600'
                          "
                        >
                          {{ m.role === 'organizer' ? organiserLabel : guestLabel }}
                        </span>
                      </div>
                      <p class="mt-1 truncate text-sm text-slate-600">{{ when(m) }}</p>
                      @if (m.location) {
                        <p class="mt-0.5 truncate text-sm text-slate-400">{{ m.location }}</p>
                      }
                    </div>
                    <div class="shrink-0 text-right text-sm text-slate-500">
                      <div i18n="@@meetings.acceptedCount">
                        {{ m.acceptedCount }} of {{ m.attendeeCount }} accepted
                      </div>
                      @if (m.myPartStat && m.myPartStat !== 'NEEDS-ACTION') {
                        <div class="mt-0.5 text-slate-400" i18n="@@meetings.yourAnswer">
                          You: {{ answer(m.myPartStat) }}
                        </div>
                      }
                    </div>
                  </div>
                </a>
              </div>
            }
            <div [style.height.px]="meetingBottomPad()"></div>
            @if (loadingMore()) {
              <p class="py-3 text-center text-xs text-slate-400" i18n="@@meetings.loading">
                Loading…
              </p>
            }
          </div>
        }
      </section>
    </main>
  `,
})
export class MeetingsComponent {
  private readonly api = inject(MeetingsApi);
  private readonly router = inject(Router);
  private readonly route = inject(ActivatedRoute);
  private readonly orgApi = inject(OrganizationApi);
  private readonly contactsApi = inject(ContactsApi);

  protected readonly organiserLabel = $localize`:@@meetings.organiser:Organiser`;
  protected readonly guestLabel = $localize`:@@meetings.guest:Guest`;
  protected readonly wholeOrganization = $localize`:@@meetings.wholeOrganization:whole organization`;

  protected memberCount(count: number): string {
    if (count === 1) {
      return $localize`:@@meetings.memberOne:1 person`;
    }
    return $localize`:@@meetings.memberMany:${count} people`;
  }

  readonly items = signal<MeetingListItem[]>([]);
  readonly loading = signal(true);
  readonly saving = signal(false);
  readonly creating = signal(false);

  // The list loads a page at a time as the end comes into view. Expired
  // meetings are hidden by default; they are the rows whose links no longer
  // work, and they should not push live meetings off the list.
  readonly total = signal(0);
  readonly loadingMore = signal(false);
  private readonly pageSize = 20;
  private readonly meetingsScroller = viewChild<ElementRef<HTMLDivElement>>('meetingsScroller');
  protected readonly meetingRowHeight = 128;
  private readonly meetingViewportHeight = 512; // h-[32rem]
  private readonly meetingOverscan = 3;
  private readonly meetingScrollTop = signal(0);
  protected readonly visibleMeetings = computed(() => {
    const all = this.items();
    const start = Math.max(
      0,
      Math.floor(this.meetingScrollTop() / this.meetingRowHeight) - this.meetingOverscan,
    );
    const count =
      Math.ceil(this.meetingViewportHeight / this.meetingRowHeight) + 2 * this.meetingOverscan;
    return all.slice(start, start + count);
  });
  protected readonly meetingTopPad = computed(
    () =>
      Math.max(
        0,
        Math.floor(this.meetingScrollTop() / this.meetingRowHeight) - this.meetingOverscan,
      ) * this.meetingRowHeight,
  );
  protected readonly meetingBottomPad = computed(
    () =>
      Math.max(
        0,
        this.total() - this.meetingTopPad() / this.meetingRowHeight - this.visibleMeetings().length,
      ) * this.meetingRowHeight,
  );
  includeExpired = false;
  // The room lifetime chosen in the form, measured from the meeting's end.
  // The server defaults to 12 and refuses more than 24.
  expiryHours = 12;

  // The organization's groups: the other way to name guests, fetched with the
  // page because the list is short and the form is the only place it is used.
  // Somebody whose domain belongs to no organization simply sees none.
  readonly orgGroups = signal<OrganizationGroup[]>([]);
  readonly invitedGroups = signal<number[]>([]);

  loadError = '';
  formError = '';

  // The create form. Model fields are plain properties: they are typed into,
  // not rendered as signals - the template's ngModel pair already keeps them
  // current, and a signal per keystroke would only add machinery.
  title = '';
  description = '';
  location = '';
  attendeesText = '';
  contactQuery = '';
  readonly suggestions = signal<Suggestion[]>([]);
  private searchTimer?: ReturnType<typeof setTimeout>;
  oneWay = false;
  // hostAddress names the webinar's presenter: an organisation user picked from
  // the same contact search, or any external address typed in. Empty means the
  // organiser hosts.
  hostAddress = '';
  readonly hostSuggestions = signal<Suggestion[]>([]);
  private hostSearchTimer?: ReturnType<typeof setTimeout>;
  // hostLink is the dedicated link a created webinar's external host joins
  // with. It is a capability, so it is shown once here and never put in a URL.
  readonly hostLink = signal('');
  readonly hostLinkAddress = signal('');
  timezone = browserZone();
  date = defaults().date;
  startTime = defaults().start;
  endTime = defaults().end;

  constructor() {
    this.load();
    void this.orgApi
      .groups()
      .then((res) => this.orgGroups.set(res.groups ?? []))
      // A failure here only costs the group picker: the address list above it
      // still invites everybody, so there is nothing to report.
      .catch(() => this.orgGroups.set([]));
    // The calendar's right-click menu lands here with ?new=1 and the clicked
    // slot, so the booking form opens filled in for that time.
    const qp = this.route.snapshot.queryParamMap;
    if (qp.get('new') === '1') {
      this.creating.set(true);
      const date = qp.get('date');
      const start = qp.get('start');
      const end = qp.get('end');
      if (date) this.date = date;
      if (start) this.startTime = start;
      if (end) this.endTime = end;
    }
  }

  async load(): Promise<void> {
    this.loading.set(true);
    this.loadingMore.set(false);
    this.loadError = '';
    this.items.set([]);
    this.total.set(0);
    this.meetingScrollTop.set(0);
    try {
      await this.loadMore();
    } finally {
      this.loading.set(false);
    }
  }

  protected async loadMore(): Promise<void> {
    if (this.loadingMore()) return;
    const offset = this.items().length;
    if (offset > 0 && offset >= this.total()) return;
    this.loadingMore.set(true);
    this.loadError = '';
    const includeExpired = this.includeExpired;
    let fetched = 0;
    try {
      const res = await this.api.list({
        includeExpired,
        limit: this.pageSize,
        offset,
      });
      // A toggle while this page was in flight belongs to the other list.
      if (includeExpired !== this.includeExpired) return;
      fetched = res.meetings.length;
      this.items.update((items) => (offset === 0 ? res.meetings : [...items, ...res.meetings]));
      this.total.set(res.total);
    } catch (err) {
      this.loadError = errorMessage(err);
    } finally {
      this.loadingMore.set(false);
    }
    // The scrollbar can be dragged past the pages already fetched. Keep taking
    // pages until the rows at that position exist, or the list is complete.
    const wanted =
      Math.ceil((this.meetingScrollTop() + this.meetingViewportHeight) / this.meetingRowHeight) +
      this.meetingOverscan;
    if (fetched > 0 && this.items().length < wanted && this.items().length < this.total()) {
      void this.loadMore();
    }
  }

  protected onMeetingsScroll(event: Event): void {
    const el = event.target as HTMLElement;
    this.meetingScrollTop.set(el.scrollTop);
    // Load the next page while the last loaded rows are still a few rows away,
    // so the list does not visibly stop at the bottom of a page.
    const nearEnd =
      el.scrollTop + el.clientHeight >=
      this.items().length * this.meetingRowHeight - this.meetingRowHeight * 3;
    if (nearEnd && this.items().length < this.total()) void this.loadMore();
  }

  protected toggleExpired(): void {
    this.includeExpired = !this.includeExpired;
    // A different list starts at its beginning, including its scroll position.
    queueMicrotask(() => {
      const scroller = this.meetingsScroller()?.nativeElement;
      if (scroller) scroller.scrollTop = 0;
    });
    void this.load();
  }

  when(m: MeetingListItem): string {
    return formatWhen(m.start, m.end, m.timezone);
  }

  answer(partStat: string): string {
    return partStatLabel(partStat);
  }

  async create(): Promise<void> {
    this.formError = '';
    const title = this.title.trim();
    if (!title) {
      this.formError = $localize`:@@meetings.errTitle:A meeting needs a title.`;
      return;
    }
    if (!this.date || !this.startTime || !this.endTime) {
      this.formError = $localize`:@@meetings.errWhen:A meeting needs a date and a time.`;
      return;
    }
    const attendees = this.parseAttendees();
    const groups = this.invitedGroups();
    if (attendees.length === 0 && groups.length === 0) {
      this.formError = $localize`:@@meetings.errGuests:Add at least one guest, or invite a group.`;
      return;
    }

    const start = new Date(`${this.date}T${this.startTime}:00`);
    const end = new Date(`${this.date}T${this.endTime}:00`);
    if (Number.isNaN(start.getTime()) || Number.isNaN(end.getTime())) {
      this.formError = $localize`:@@meetings.errDate:That date or time could not be read.`;
      return;
    }
    // An end before the start means the meeting runs past midnight: the next
    // day is what was meant, and rejecting it would only make the organiser
    // retype a meeting they had already described correctly.
    const endAdjusted =
      end.getTime() <= start.getTime() ? new Date(end.getTime() + 24 * 3600 * 1000) : end;

    const draft: MeetingDraft = {
      title,
      description: this.description.trim() || undefined,
      location: this.location.trim() || undefined,
      start: start.toISOString(),
      end: endAdjusted.toISOString(),
      timezone: this.timezone.trim() || undefined,
      attendees,
      // The groups go as ids and become people on the server, so what the
      // invitation carries is the group's membership when it was sent rather
      // than when the form was filled in.
      groups: groups.length > 0 ? groups : undefined,
      oneWay: this.oneWay || undefined,
      // The host is only meaningful for a webinar; an empty field leaves the
      // organiser as the presenter, which is what the server does too.
      host: this.oneWay && this.hostAddress.trim() ? this.hostAddress.trim() : undefined,
      expiryHours: this.expiryHours,
    };

    this.saving.set(true);
    try {
      const result = await this.api.create(draft);
      this.creating.set(false);
      if (result.inviteFailures?.length) {
        // The meeting exists and the other guests were mailed: this is a
        // result the organiser must see, not an error that hides the success.
        this.loadError = $localize`:@@meetings.inviteFailures:Meeting created, but invitations failed for: ${result.inviteFailures.join(', ')}`;
        await this.load();
        return;
      }
      if (result.hostLink) {
        // The webinar has an external host: the dedicated link is their
        // admission to the room, so it is shown here once for the organiser to
        // pass on, instead of navigating away from it.
        this.hostLink.set(result.hostLink);
        this.hostLinkAddress.set(result.host || '');
        this.resetCreateForm();
        await this.load();
        return;
      }
      await this.router.navigate(['/meetings', result.uid]);
    } catch (err) {
      this.formError = errorMessage(err);
    } finally {
      this.saving.set(false);
    }
  }

  // resetCreateForm clears the meeting form after a successful create, so the
  // next booking starts from the defaults rather than the last meeting.
  private resetCreateForm(): void {
    this.title = '';
    this.description = '';
    this.location = '';
    this.attendeesText = '';
    this.contactQuery = '';
    this.suggestions.set([]);
    this.oneWay = false;
    this.hostAddress = '';
    this.hostSuggestions.set([]);
    this.invitedGroups.set([]);
    const d = defaults();
    this.date = d.date;
    this.startTime = d.start;
    this.endTime = d.end;
  }

  // toggleGroup adds or drops a whole group from the invitation. It sets a new
  // array rather than mutating the old one because the checkbox reads the
  // signal on every change detection pass.
  toggleGroup(group: OrganizationGroup): void {
    const chosen = this.invitedGroups();
    this.invitedGroups.set(
      chosen.includes(group.id) ? chosen.filter((id) => id !== group.id) : [...chosen, group.id],
    );
  }

  protected searchContacts(): void {
    const query = this.contactQuery.trim();
    if (this.searchTimer) {
      clearTimeout(this.searchTimer);
    }
    if (!query) {
      this.suggestions.set([]);
      return;
    }
    this.searchTimer = setTimeout(() => {
      void this.contactsApi
        .search(query, 8)
        .then((res) => this.suggestions.set(res.suggestions ?? []))
        .catch(() => this.suggestions.set([]));
    }, 180);
  }

  protected addSuggestion(suggestion: Suggestion): void {
    const label = suggestion.displayName
      ? `${suggestion.displayName} <${suggestion.address}>`
      : suggestion.address;
    const lines = this.attendeesText
      .split('\n')
      .map((line) => line.trim())
      .filter(Boolean);
    if (!lines.some((line) => line.toLowerCase().includes(suggestion.address.toLowerCase()))) {
      this.attendeesText = [...lines, label].join('\n');
    }
    this.contactQuery = '';
    this.suggestions.set([]);
  }

  // searchHostContacts is the contact search behind the webinar's host field:
  // picking an organisation user fills the address, and any other address can
  // simply be typed, which is how an external presenter is named.
  protected searchHostContacts(): void {
    const query = this.hostAddress.trim();
    if (this.hostSearchTimer) {
      clearTimeout(this.hostSearchTimer);
    }
    if (!query || !query.includes('@')) {
      this.hostSuggestions.set([]);
      return;
    }
    this.hostSearchTimer = setTimeout(() => {
      void this.contactsApi
        .search(query, 8)
        .then((res) => this.hostSuggestions.set(res.suggestions ?? []))
        .catch(() => this.hostSuggestions.set([]));
    }, 180);
  }

  protected pickHost(suggestion: Suggestion): void {
    this.hostAddress = suggestion.address;
    this.hostSuggestions.set([]);
  }

  // copyHostLink puts the dedicated host link on the clipboard. The link is the
  // external host's admission to the room, so it travels by mail or message,
  // never by URL.
  protected async copyHostLink(): Promise<void> {
    try {
      await navigator.clipboard.writeText(this.hostLink());
    } catch {
      // a browser without clipboard access leaves the link on screen to copy
    }
  }

  protected dismissHostLink(): void {
    this.hostLink.set('');
    this.hostLinkAddress.set('');
  }

  // parseAttendees reads the textarea: one guest per line, with the
  // "Display name <address>" spelling mail clients use accepted as-is.
  private parseAttendees(): { address: string; name?: string }[] {
    const out: { address: string; name?: string }[] = [];
    const seen = new Set<string>();
    for (const line of this.attendeesText.split('\n')) {
      const trimmed = line.trim();
      if (!trimmed) continue;
      const angled = /^(.*?)\s*<([^>]+)>$/.exec(trimmed);
      const address = (angled ? angled[2] : trimmed).trim().toLowerCase();
      const name = angled ? angled[1].trim() : '';
      if (!address || seen.has(address)) continue;
      seen.add(address);
      out.push(name ? { address, name } : { address });
    }
    return out;
  }
}
