import {
  ChangeDetectionStrategy,
  Component,
  computed,
  effect,
  HostListener,
  inject,
  LOCALE_ID,
  signal,
  viewChild,
  ViewEncapsulation,
  AfterViewInit,
  OnDestroy,
  ElementRef,
} from '@angular/core';
import { FullCalendarModule, FullCalendarComponent } from '@fullcalendar/angular';
import {
  CalendarOptions,
  EventClickArg,
  EventDropArg,
  DateSelectArg,
  EventApi,
  Calendar,
  DatesSetArg,
  LocaleInput,
} from '@fullcalendar/core';
import deLocale from '@fullcalendar/core/locales/de';
import itLocale from '@fullcalendar/core/locales/it';
import plLocale from '@fullcalendar/core/locales/pl';
import { EventResizeDoneArg } from '@fullcalendar/interaction';
import dayGridPlugin from '@fullcalendar/daygrid';
import timeGridPlugin from '@fullcalendar/timegrid';
import listPlugin from '@fullcalendar/list';
import interactionPlugin from '@fullcalendar/interaction';
import rrulePlugin from '@fullcalendar/rrule';
import { CalendarApi } from '../core/calendar/calendar-api';
import {
  Calendar as CalendarModel,
  CalendarShare,
  ShareCalendarRequest,
  ShareOffer,
  Event as EventModel,
  ListEventsResponse,
  CreateEventRequest,
  UpdateEventRequest,
  FreeBusyRequest,
  FreeBusyResponse,
  Availability,
  ICalEvent,
} from '../core/calendar/calendar.models';
import { Contact, OrganizationApi, OrganizationGroup } from '../core/organization/organization-api';
import { errorMessage } from '../core/http-error';
import {
  formatDateTime,
  formatDate,
  startOfDay,
  endOfDay,
  toRFC3339,
  parseRFC3339,
  toLocalInputValue,
} from '../core/calendar/ui';
import { NgIf, NgFor, NgClass } from '@angular/common';
import { FormsModule } from '@angular/forms';
import { Router } from '@angular/router';
import { CalIcon } from '../core/calendar/ui';

// compiled-in Angular locale alone does not translate them. English is the
// package's built-in locale and needs no import.
const FULLCALENDAR_LOCALES: Record<string, LocaleInput | undefined> = {
  de: deLocale,
  it: itLocale,
  pl: plLocale,
};

@Component({
  selector: 'app-calendar',
  standalone: true,
  imports: [FullCalendarModule, NgIf, NgFor, NgClass, FormsModule, CalIcon],
  changeDetection: ChangeDetectionStrategy.OnPush,
  encapsulation: ViewEncapsulation.None,
  template: `
    <div class="h-[calc(100vh-80px)] flex flex-col min-h-[500px] px-4 pb-4 sm:px-6">
      <!-- Toolbar -->
      <div
        class="flex flex-wrap items-center justify-between gap-2 p-3 sm:p-4 border-b bg-white dark:bg-gray-900 text-gray-900 dark:text-gray-100"
      >
        <div class="flex min-w-0 flex-wrap items-center gap-2 sm:gap-4">
          <button
            type="button"
            class="p-2 rounded-lg hover:bg-gray-100 dark:hover:bg-gray-800 transition-colors"
            (click)="prev()"
            aria-label="Previous"
          >
            <app-cal-icon name="chevron_left" [size]="20" />
          </button>
          <button
            type="button"
            class="p-2 rounded-lg hover:bg-gray-100 dark:hover:bg-gray-800 transition-colors"
            (click)="next()"
            aria-label="Next"
          >
            <app-cal-icon name="chevron_right" [size]="20" />
          </button>
          <button
            type="button"
            class="p-2 rounded-lg hover:bg-gray-100 dark:hover:bg-gray-800 transition-colors"
            (click)="today()"
            aria-label="Today"
          >
            <app-cal-icon name="today" [size]="20" />
          </button>
          <h1 class="min-w-0 truncate text-lg font-semibold">{{ title() }}</h1>
        </div>
        <div class="flex flex-wrap items-center gap-2">
          <select
            [ngModel]="view()"
            (ngModelChange)="changeView($event)"
            class="px-3 py-1.5 text-sm border rounded-lg bg-white dark:bg-gray-800 focus:ring-2 focus:ring-blue-500"
            aria-label="Calendar view"
          >
            <option i18n="@@calendar.month" value="dayGridMonth">Month</option>
            <option i18n="@@calendar.week" value="timeGridWeek">Week</option>
            <option i18n="@@calendar.day" value="timeGridDay">Day</option>
            <option i18n="@@calendar.list" value="listWeek">List</option>
          </select>

          <!-- Calendar visibility picker -->
          <div class="relative" #calPicker>
            <button
              type="button"
              class="px-3 py-1.5 text-sm border rounded-lg bg-white dark:bg-gray-800 focus:ring-2 focus:ring-blue-500 flex items-center gap-1.5"
              (click)="toggleCalendarPicker()"
              aria-label="Calendars"
              aria-expanded="calendarPickerOpen()"
            >
              <app-cal-icon name="calendar" [size]="16" />
              <span class="hidden sm:inline"
                >{{ visibleCalendars().length }} / {{ calendars().length }}</span
              >
              <app-cal-icon name="chevron_down" [size]="14" />
            </button>
            @if (calendarPickerOpen()) {
              <div
                class="absolute right-0 top-full mt-1 z-50 w-64 bg-white dark:bg-gray-900 rounded-lg shadow-lg ring-1 ring-gray-200 dark:ring-gray-700 py-1"
              >
                @for (cal of calendars(); track cal.id) {
                  <label
                    class="flex items-center gap-2 px-3 py-2 hover:bg-gray-50 dark:hover:bg-gray-800 cursor-pointer"
                  >
                    <input
                      type="checkbox"
                      [checked]="isCalendarVisible(cal.id)"
                      (change)="toggleCalendarVisibility(cal.id, $event)"
                      class="h-4 w-4 rounded border-gray-300 text-blue-600 focus:ring-blue-500"
                    />
                    <span
                      class="flex-1 truncate text-sm text-gray-900 dark:text-gray-100"
                      [style.color]="cal.color"
                      [title]="cal.display_name || cal.name"
                    >
                      {{ cal.display_name || cal.name }}
                    </span>
                  </label>
                }
              </div>
            }
          </div>

          <button
            type="button"
            class="px-4 py-1.5 text-sm font-medium text-white bg-blue-600 rounded-lg hover:bg-blue-700 transition-colors"
            (click)="openCreateEvent()"
          >
            <app-cal-icon i18n="@@calendar.new-event" name="plus" [size]="16" class="mr-1 inline" />
            <span i18n="@@calendar.new-event-button">New Event</span>
          </button>
          <button
            type="button"
            class="px-4 py-1.5 text-sm font-medium text-gray-700 dark:text-gray-300 bg-gray-100 dark:bg-gray-800 rounded-lg hover:bg-gray-200 dark:hover:bg-gray-700 transition-colors"
            (click)="openCreateCalendar()"
          >
            <app-cal-icon i18n="@@calendar.new-calendar" name="plus" [size]="16" class="mr-1 inline" />
            <span i18n="@@calendar.new-calendar-button">New calendar</span>
          </button>
          <button
            type="button"
            class="px-4 py-1.5 text-sm font-medium text-gray-700 dark:text-gray-300 bg-gray-100 dark:bg-gray-800 rounded-lg hover:bg-gray-200 dark:hover:bg-gray-700 transition-colors"
            (click)="openSharing()"
          >
            <app-cal-icon i18n="@@calendar.sharing" name="share" [size]="16" class="mr-1 inline" />
            <span i18n="@@calendar.sharing-button">Sharing</span>
          </button>
        </div>
      </div>

      <!-- Offers Banner: calendars waiting for this person to answer -->
      @if (offers().length > 0) {
        <div
          class="bg-amber-50 dark:bg-amber-900/30 border-b border-amber-200 dark:border-amber-800"
        >
          <div class="max-w-7xl mx-auto px-4 py-3">
            <div
              class="flex flex-wrap items-center gap-3 text-sm text-amber-900 dark:text-amber-100"
            >
              <app-cal-icon name="users" [size]="18" class="flex-shrink-0" />
              <span class="font-medium"
                >You have {{ offers().length }} calendar offer{{
                  offers().length === 1 ? '' : 's'
                }}
                waiting for your answer:</span
              >
              @for (offer of offers(); track offer.id) {
                <span
                  class="flex items-center gap-2 bg-white dark:bg-gray-800 px-3 py-1.5 rounded-lg border border-amber-200 dark:border-amber-800"
                >
                  <span class="font-medium">{{ offer.calendar_name }}</span>
                  <span i18n="@@calendar.from-offer-calendar-owner" class="text-xs text-gray-500 dark:text-gray-400"
                    >from {{ offer.calendar_owner }}</span
                  >
                  <span
                    class="px-2 py-0.5 text-xs bg-amber-100 dark:bg-amber-900 text-amber-800 dark:text-amber-200 rounded"
                  >
                    {{ offer.level === 'write' ? 'edit' : 'view' }}
                  </span>
                  <button i18n="@@calendar.accept"
                    type="button"
                    class="px-2 py-0.5 text-xs font-medium text-white bg-green-600 rounded hover:bg-green-700 transition-colors"
                    (click)="acceptOffer(offer)"
                    [disabled]="offersBusy()"
                  >
                    Accept
                  </button>
                  <button i18n="@@calendar.decline"
                    type="button"
                    class="px-2 py-0.5 text-xs font-medium text-gray-700 dark:text-gray-300 bg-gray-100 dark:bg-gray-700 rounded hover:bg-gray-200 dark:hover:bg-gray-600 transition-colors"
                    (click)="declineOffer(offer)"
                    [disabled]="offersBusy()"
                  >
                    Decline
                  </button>
                </span>
              }
            </div>
          </div>
        </div>
      }

      <!-- Calendar -->
      <div class="flex-1 overflow-hidden relative min-h-0">
        <full-calendar #fullCalendar [options]="calendarOptions" class="h-full" (contextmenu)="onCalendarContext($event)" />
      </div>

      <!-- Right-click menu: the slot the pointer landed on decides what the
           two entries are prefilled with. -->
      @if (ctxMenu()) {
        <div class="fixed inset-0 z-40" (click)="closeCtxMenu()" (contextmenu.prevent)="closeCtxMenu()"></div>
        <div
          class="fixed z-50 min-w-44 overflow-hidden rounded-lg border border-slate-200 bg-white py-1 shadow-xl"
          [style.left.px]="ctxMenu()!.x"
          [style.top.px]="ctxMenu()!.y"
        >
          <button
            type="button"
            class="block w-full px-3 py-2 text-left text-sm text-slate-700 hover:bg-slate-50"
            (click)="ctxNewEvent()"
          >
            <span i18n="@@calendar.ctxNewEvent">New event</span>
          </button>
          <button
            type="button"
            class="block w-full px-3 py-2 text-left text-sm text-slate-700 hover:bg-slate-50"
            (click)="ctxNewMeeting()"
          >
            <span i18n="@@calendar.ctxNewMeeting">New meeting</span>
          </button>
        </div>
      }

      <!-- Event Detail Modal -->
      @if (selectedEvent()) {
        <div
          class="fixed inset-0 z-50 flex items-center justify-center p-4 bg-black/50"
          (click)="closeEventDetail()"
        >
          <div
            class="bg-white dark:bg-gray-900 rounded-xl shadow-xl max-w-md w-full max-h-[90vh] overflow-y-auto text-gray-900 dark:text-gray-100"
            (click)="$event.stopPropagation()"
          >
            <div
              class="p-4 border-b border-gray-200 dark:border-gray-700 flex items-start justify-between"
            >
              <h2 class="text-lg font-semibold text-gray-900 dark:text-gray-100">
                {{ selectedEvent()?.extendedProps?.['summary'] || 'Event' }}
              </h2>
              <button
                type="button"
                class="p-1 rounded-lg hover:bg-gray-100 dark:hover:bg-gray-800 transition-colors"
                (click)="closeEventDetail()"
                aria-label="Close"
              >
                <app-cal-icon name="x" [size]="20" />
              </button>
            </div>
            <div class="p-4 space-y-3">
              <div>
                <label i18n="@@calendar.time" class="text-xs font-medium text-gray-500 dark:text-gray-400 uppercase"
                  >Time</label
                >
                <p class="text-sm text-gray-900 dark:text-gray-100">
                  @if (selectedEvent()?.allDay) {
                    All day
                    @if (selectedEvent()?.end) {
                      <span class="text-gray-500 dark:text-gray-400"> · </span>
                      {{ fmtDate(selectedEvent()!.end) }}
                    }
                  } @else {
                    {{ fmtTime(selectedEvent()!.start) }} — {{ fmtTime(selectedEvent()!.end) }}
                  }
                </p>
              </div>
              @if (selectedEvent()?.extendedProps?.['location']) {
                <div>
                  <label i18n="@@calendar.location" class="text-xs font-medium text-gray-500 dark:text-gray-400 uppercase"
                    >Location</label
                  >
                  <p class="text-sm text-gray-900 dark:text-gray-100">
                    {{ selectedEvent()!.extendedProps!['location'] }}
                  </p>
                </div>
              }
              @if (selectedEvent()?.extendedProps?.['attendees']?.length) {
                <div>
                  <label i18n="@@calendar.attendees" class="text-xs font-medium text-gray-500 dark:text-gray-400 uppercase"
                    >Attendees</label
                  >
                  <ul class="text-sm space-y-1">
                    @for (a of selectedEvent()!.extendedProps!['attendees']; track a.address) {
                      <li class="flex items-center gap-2 text-gray-900 dark:text-gray-100">
                        <span
                          class="w-2 h-2 rounded-full"
                          [ngClass]="{
                            'bg-green-500': a.partStat === 'ACCEPTED',
                            'bg-yellow-500': a.partStat === 'TENTATIVE',
                            'bg-red-500': a.partStat === 'DECLINED',
                            'bg-gray-400': a.partStat === 'NEEDS-ACTION',
                          }"
                        ></span>
                        {{ a.name || a.address }}
                        @if (a.partStat !== 'ACCEPTED') {
                          <span class="text-xs text-gray-500 dark:text-gray-400 capitalize">{{
                            a.partStat?.toLowerCase().replace('-', ' ')
                          }}</span>
                        }
                      </li>
                    }
                  </ul>
                </div>
              }
              <!-- A calendar shared to this caller as view only has controls
                   whose only answer would arrive on save, as a refusal. The
                   server refuses them anyway; this just does not ask. -->
              @if (canEditSelected()) {
                <div class="flex gap-2 pt-2 border-t border-gray-200 dark:border-gray-700">
                  <button i18n="@@calendar.edit"
                    type="button"
                    class="flex-1 px-3 py-2 text-sm font-medium text-gray-700 dark:text-gray-300 bg-gray-100 dark:bg-gray-800 rounded-lg hover:bg-gray-200 dark:hover:bg-gray-700 transition-colors"
                    (click)="editEvent(selectedEvent()!)"
                  >
                    Edit
                  </button>
                  <button i18n="@@calendar.delete"
                    type="button"
                    class="flex-1 px-3 py-2 text-sm font-medium text-red-600 bg-red-50 dark:bg-red-900/20 rounded-lg hover:bg-red-100 dark:hover:bg-red-900/30 transition-colors"
                    (click)="deleteEvent(selectedEvent()!)"
                  >
                    Delete
                  </button>
                </div>
              } @else {
                <p i18n="@@calendar.this-calendar-was-shared-with"
                  class="pt-2 border-t border-gray-200 dark:border-gray-700 text-xs text-gray-500 dark:text-gray-400"
                >
                  This calendar was shared with you as view only.
                </p>
              }
            </div>
          </div>
        </div>
      }

      <!-- Create calendar: a personal calendar is made the same way an event
           is, and it lands in the pickers the moment it exists. -->
      @if (createCalendarModal()) {
        <div
          class="fixed inset-0 z-50 flex items-center justify-center p-4 bg-black/50"
          (click)="closeCreateCalendar()"
        >
          <div
            class="bg-white dark:bg-gray-900 rounded-xl shadow-xl max-w-md w-full max-h-[90vh] overflow-y-auto text-gray-900 dark:text-gray-100"
            (click)="$event.stopPropagation()"
          >
            <div
              class="p-4 border-b border-gray-200 dark:border-gray-700 flex items-center justify-between"
            >
              <h2 i18n="@@calendar.new-calendar-2" class="text-lg font-semibold text-gray-900 dark:text-gray-100">New calendar</h2>
              <button
                type="button"
                class="p-1 rounded-lg hover:bg-gray-100 dark:hover:bg-gray-800 transition-colors"
                (click)="closeCreateCalendar()"
                aria-label="Close"
              >
                <app-cal-icon name="x" [size]="20" />
              </button>
            </div>
            <form class="p-4 space-y-4" (ngSubmit)="createCalendar()">
              @if (calendarError()) {
                <p class="text-sm text-rose-600 dark:text-rose-400">{{ calendarError() }}</p>
              }
              <div>
                <label i18n="@@calendar.name"
                  class="block text-sm font-medium text-gray-700 dark:text-gray-300 mb-1"
                  for="calendar-name"
                >
                  Name
                </label>
                <input
                  id="calendar-name"
                  name="calendarName"
                  class="w-full px-3 py-2 text-sm border border-gray-300 dark:border-gray-700 rounded-lg bg-white dark:bg-gray-800 text-gray-900 dark:text-gray-100 focus:ring-2 focus:ring-blue-500"
                  [(ngModel)]="calendarDraft.name"
                  required
                  maxlength="120"
                  i18n-placeholder="@@calendar.trips-the-second-job-the" placeholder="Trips, the second job, the household…"
                />
              </div>
              <div>
                <label i18n="@@calendar.description"
                  class="block text-sm font-medium text-gray-700 dark:text-gray-300 mb-1"
                  for="calendar-description"
                >
                  Description <span class="font-normal text-gray-400">(optional)</span>
                </label>
                <input
                  id="calendar-description"
                  name="calendarDescription"
                  class="w-full px-3 py-2 text-sm border border-gray-300 dark:border-gray-700 rounded-lg bg-white dark:bg-gray-800 text-gray-900 dark:text-gray-100 focus:ring-2 focus:ring-blue-500"
                  [(ngModel)]="calendarDraft.description"
                  maxlength="500"
                />
              </div>
              <div>
                <label i18n="@@calendar.colour"
                  class="block text-sm font-medium text-gray-700 dark:text-gray-300 mb-1"
                  for="calendar-colour"
                >
                  Colour
                </label>
                <input
                  id="calendar-colour"
                  name="calendarColour"
                  type="color"
                  class="w-full h-10 px-1 py-1 border border-gray-300 dark:border-gray-700 rounded-lg bg-white dark:bg-gray-800"
                  [(ngModel)]="calendarDraft.color"
                />
              </div>
              <div class="flex gap-2">
                <button
                  type="submit"
                  class="flex-1 px-4 py-2 text-sm font-medium text-white bg-blue-600 rounded-lg hover:bg-blue-700 transition-colors disabled:opacity-50"
                  [disabled]="calendarBusy() || !calendarDraft.name.trim()"
                >
                  @if (calendarBusy()) { <span i18n="@@calendar.creating">Creating…</span> } @else { <span i18n="@@calendar.create-calendar">Create calendar</span> }
                </button>
                <button i18n="@@calendar.cancel"
                  type="button"
                  class="flex-1 px-4 py-2 text-sm font-medium text-gray-700 dark:text-gray-300 bg-gray-100 dark:bg-gray-800 rounded-lg hover:bg-gray-200 dark:hover:bg-gray-700 transition-colors"
                  (click)="closeCreateCalendar()"
                >
                  Cancel
                </button>
              </div>
            </form>
          </div>
        </div>
      }

      <!-- Sharing Modal -->
      @if (shareModal()) {
        <div
          class="fixed inset-0 z-50 flex items-center justify-center p-4 bg-black/50"
          (click)="closeSharing()"
        >
          <div
            class="bg-white dark:bg-gray-900 rounded-xl shadow-xl max-w-md w-full max-h-[90vh] overflow-y-auto text-gray-900 dark:text-gray-100"
            (click)="$event.stopPropagation()"
          >
            <div
              class="p-4 border-b border-gray-200 dark:border-gray-700 flex items-center justify-between"
            >
              <h2 i18n="@@calendar.who-can-see-this-calendar" class="text-lg font-semibold text-gray-900 dark:text-gray-100">
                Who can see this calendar
              </h2>
              <button
                type="button"
                class="p-1 rounded-lg hover:bg-gray-100 dark:hover:bg-gray-800 transition-colors"
                (click)="closeSharing()"
                aria-label="Close"
              >
                <app-cal-icon name="x" [size]="20" />
              </button>
            </div>
            <div class="p-4 space-y-4">
              <div>
                <label i18n="@@calendar.calendar" class="block text-sm font-medium mb-1 text-gray-900 dark:text-gray-100"
                  >Calendar</label
                >
                <select
                  [ngModel]="shareCalendarId()"
                  (ngModelChange)="selectShareCalendar($event)"
                  name="shareCalendar"
                  class="w-full px-3 py-2 border border-gray-300 dark:border-gray-600 rounded-lg bg-white dark:bg-gray-800 text-gray-900 dark:text-gray-100 focus:ring-2 focus:ring-blue-500"
                >
                  @for (cal of calendars(); track cal.id) {
                    <option [value]="cal.id">
                      {{ cal.display_name || cal.name
                      }}{{ cal.workgroup_id ? ' · organization' : '' }}
                    </option>
                  }
                </select>
              </div>

              @if (shareError()) {
                <p class="text-sm text-rose-600 dark:text-rose-400">{{ shareError() }}</p>
              }

              <div>
                <span i18n="@@calendar.shared-with" class="block text-sm font-medium mb-1 text-gray-900 dark:text-gray-100"
                  >Shared with</span
                >
                @if (shares().length > 0) {
                  <ul class="divide-y divide-gray-200 dark:divide-gray-700">
                    @for (share of shares(); track share.id) {
                      <li class="flex items-center gap-2 py-2">
                        <span class="flex-1 text-sm text-gray-900 dark:text-gray-100">
                          {{ shareLabel(share) }}
                          <span class="text-xs text-gray-500 dark:text-gray-400">
                            {{ share.subject_kind === 'group' ? ' · group' : '' }}
                          </span>
                        </span>
                        <select
                          [ngModel]="share.level"
                          (ngModelChange)="changeShareLevel(share, $event)"
                          [disabled]="shareBusy()"
                          [attr.aria-label]="'Access level for ' + shareLabel(share)"
                          class="px-2 py-1 text-sm border border-gray-300 dark:border-gray-600 rounded-lg bg-white dark:bg-gray-800 text-gray-900 dark:text-gray-100"
                        >
                          <option i18n="@@calendar.may-view" value="read">may view</option>
                          <option i18n="@@calendar.may-edit" value="write">may edit</option>
                        </select>
                        <button
                          type="button"
                          class="p-1 rounded-lg hover:bg-gray-100 dark:hover:bg-gray-800 text-gray-500 hover:text-rose-600 transition-colors"
                          [disabled]="shareBusy()"
                          (click)="removeShare(share)"
                          [attr.aria-label]="'Stop sharing with ' + shareLabel(share)"
                        >
                          <app-cal-icon name="x" [size]="16" />
                        </button>
                      </li>
                    }
                  </ul>
                } @else if (!shareError()) {
                  <p i18n="@@calendar.nobody-else-only-you-can" class="text-sm text-gray-500 dark:text-gray-400">
                    Nobody else: only you can open this calendar.
                  </p>
                }
              </div>

              <form
                (ngSubmit)="addShare()"
                class="space-y-3 border-t border-gray-200 dark:border-gray-700 pt-3"
              >
                <div>
                  <label i18n="@@calendar.share-with" class="block text-sm font-medium mb-1 text-gray-900 dark:text-gray-100"
                    >Share with</label
                  >
                  <select
                    [(ngModel)]="shareSubject"
                    name="shareSubject"
                    class="w-full px-3 py-2 border border-gray-300 dark:border-gray-600 rounded-lg bg-white dark:bg-gray-800 text-gray-900 dark:text-gray-100 focus:ring-2 focus:ring-blue-500"
                  >
                    <option i18n="@@calendar.choose-somebody" value="">Choose somebody…</option>
                    <optgroup label="People">
                      @for (p of orgPeople(); track p.address) {
                        <option [value]="'user:' + p.address">
                          {{ p.display_name || p.address }}
                        </option>
                      }
                    </optgroup>
                    <optgroup label="Groups">
                      @for (g of orgGroups(); track g.id) {
                        <option [value]="'group:' + g.id">
                          {{ g.name }} ({{
                            g.everyone ? 'the whole organization' : g.member_count + ' people'
                          }})
                        </option>
                      }
                    </optgroup>
                  </select>
                </div>
                <div class="flex items-center gap-4">
                  <label class="flex items-center gap-2 text-sm text-gray-900 dark:text-gray-100">
                    <input
                      type="radio"
                      name="shareLevel"
                      value="read"
                      [(ngModel)]="shareLevel"
                      class="w-4 h-4 border-gray-300 dark:border-gray-600 text-blue-600 focus:ring-blue-500"
                    />
                    May view
                  </label>
                  <label class="flex items-center gap-2 text-sm text-gray-900 dark:text-gray-100">
                    <input
                      type="radio"
                      name="shareLevel"
                      value="write"
                      [(ngModel)]="shareLevel"
                      class="w-4 h-4 border-gray-300 dark:border-gray-600 text-blue-600 focus:ring-blue-500"
                    />
                    May edit
                  </label>
                </div>
                <div class="flex gap-2">
                  <button
                    type="submit"
                    class="flex-1 px-3 py-2 text-sm font-medium text-white bg-blue-600 rounded-lg hover:bg-blue-700 transition-colors"
                    [disabled]="shareBusy() || !shareSubject"
                  >
                    @if (shareBusy()) { <span i18n="@@calendar.saving">Saving…</span> } @else { <span i18n="@@calendar.share">Share</span> }
                  </button>
                  <button i18n="@@calendar.close"
                    type="button"
                    class="flex-1 px-3 py-2 text-sm font-medium text-gray-700 dark:text-gray-300 bg-gray-100 dark:bg-gray-800 rounded-lg hover:bg-gray-200 dark:hover:bg-gray-700 transition-colors"
                    (click)="closeSharing()"
                  >
                    Close
                  </button>
                </div>
              </form>
            </div>
          </div>
        </div>
      }

      <!-- Create/Edit Event Modal -->
      @if (showEditModal()) {
        <div
          class="fixed inset-0 z-50 flex items-center justify-center p-4 bg-black/50"
          (click)="closeEditModal()"
        >
          <div
            class="bg-white dark:bg-gray-900 rounded-xl shadow-xl max-w-md w-full max-h-[90vh] overflow-y-auto text-gray-900 dark:text-gray-100"
            (click)="$event.stopPropagation()"
          >
            <div
              class="p-4 border-b border-gray-200 dark:border-gray-700 flex items-center justify-between"
            >
              <h2 class="text-lg font-semibold text-gray-900 dark:text-gray-100">
                {{ editingEvent()?.eventId ? 'Edit Event' : 'New Event' }}
              </h2>
              <button
                type="button"
                class="p-1 rounded-lg hover:bg-gray-100 dark:hover:bg-gray-800 transition-colors"
                (click)="closeEditModal()"
                aria-label="Close"
              >
                <app-cal-icon name="x" [size]="20" />
              </button>
            </div>
            <form (ngSubmit)="saveEvent()" class="p-4 space-y-4">
              <div>
                <label i18n="@@calendar.title" class="block text-sm font-medium mb-1 text-gray-900 dark:text-gray-100"
                  >Title</label
                >
                <input
                  type="text"
                  [(ngModel)]="editForm.title"
                  name="title"
                  required
                  class="w-full px-3 py-2 border border-gray-300 dark:border-gray-600 rounded-lg bg-white dark:bg-gray-800 text-gray-900 dark:text-gray-100 focus:ring-2 focus:ring-blue-500 placeholder-gray-400 dark:placeholder-gray-500"
                  i18n-placeholder="@@calendar.event-title" placeholder="Event title"
                />
              </div>
              <div>
                <label i18n="@@calendar.calendar-2" class="block text-sm font-medium mb-1 text-gray-900 dark:text-gray-100"
                  >Calendar</label
                >
                <select
                  [(ngModel)]="editForm.calendarId"
                  name="calendarId"
                  class="w-full px-3 py-2 border border-gray-300 dark:border-gray-600 rounded-lg bg-white dark:bg-gray-800 text-gray-900 dark:text-gray-100 focus:ring-2 focus:ring-blue-500"
                >
                  @for (cal of calendars(); track cal.id) {
                    <option [value]="cal.id">
                      {{ cal.display_name || cal.name
                      }}{{ cal.workgroup_id ? ' · organization' : ''
                      }}{{ cal.level === 'read' ? ' · view only' : '' }}
                    </option>
                  }
                </select>
              </div>
              <div class="grid grid-cols-2 gap-3">
                <div>
                  <label i18n="@@calendar.start" class="block text-sm font-medium mb-1 text-gray-900 dark:text-gray-100"
                    >Start</label
                  >
                  <input
                    type="datetime-local"
                    [(ngModel)]="editForm.start"
                    name="start"
                    required
                    class="w-full px-3 py-2 border border-gray-300 dark:border-gray-600 rounded-lg bg-white dark:bg-gray-800 text-gray-900 dark:text-gray-100 focus:ring-2 focus:ring-blue-500"
                  />
                </div>
                <div>
                  <label i18n="@@calendar.end" class="block text-sm font-medium mb-1 text-gray-900 dark:text-gray-100"
                    >End</label
                  >
                  <input
                    type="datetime-local"
                    [(ngModel)]="editForm.end"
                    name="end"
                    required
                    class="w-full px-3 py-2 border border-gray-300 dark:border-gray-600 rounded-lg bg-white dark:bg-gray-800 text-gray-900 dark:text-gray-100 focus:ring-2 focus:ring-blue-500"
                  />
                </div>
              </div>
              <div class="flex items-center gap-2">
                <input
                  type="checkbox"
                  [(ngModel)]="editForm.allDay"
                  name="allDay"
                  id="allDay"
                  class="w-4 h-4 rounded border-gray-300 dark:border-gray-600 text-blue-600 focus:ring-blue-500"
                />
                <label i18n="@@calendar.all-day" for="allDay" class="text-sm text-gray-900 dark:text-gray-100">All day</label>
              </div>
              <div>
                <label i18n="@@calendar.location-2" class="block text-sm font-medium mb-1 text-gray-900 dark:text-gray-100"
                  >Location</label
                >
                <input
                  type="text"
                  [(ngModel)]="editForm.location"
                  name="location"
                  class="w-full px-3 py-2 border border-gray-300 dark:border-gray-600 rounded-lg bg-white dark:bg-gray-800 text-gray-900 dark:text-gray-100 focus:ring-2 focus:ring-blue-500 placeholder-gray-400 dark:placeholder-gray-500"
                  placeholder="Location (optional)"
                />
              </div>
              <div>
                <label i18n="@@calendar.timezone" class="block text-sm font-medium mb-1 text-gray-900 dark:text-gray-100"
                  >Timezone</label
                >
                <input
                  type="text"
                  [(ngModel)]="editForm.timezone"
                  name="timezone"
                  class="w-full px-3 py-2 border border-gray-300 dark:border-gray-600 rounded-lg bg-white dark:bg-gray-800 text-gray-900 dark:text-gray-100 focus:ring-2 focus:ring-blue-500 placeholder-gray-400 dark:placeholder-gray-500"
                  placeholder="Europe/London"
                />
              </div>
              <div class="flex gap-2 pt-2 border-t border-gray-200 dark:border-gray-700">
                <button
                  type="submit"
                  class="flex-1 px-3 py-2 text-sm font-medium text-white bg-blue-600 rounded-lg hover:bg-blue-700 transition-colors"
                  [disabled]="saving()"
                >
                  {{ saving() ? 'Saving...' : editingEvent()?.eventId ? 'Save' : 'Create' }}
                </button>
                <button i18n="@@calendar.cancel-2"
                  type="button"
                  class="flex-1 px-3 py-2 text-sm font-medium text-gray-700 dark:text-gray-300 bg-gray-100 dark:bg-gray-800 rounded-lg hover:bg-gray-200 dark:hover:bg-gray-700 transition-colors"
                  (click)="closeEditModal()"
                >
                  Cancel
                </button>
              </div>
            </form>
          </div>
        </div>
      }
    </div>
  `,
  styles: [
    `
      :host {
        display: block;
        height: calc(100vh - 80px);
        min-height: 500px;
      }
      .fc {
        --fc-border-color: #e5e7eb;
        --fc-button-bg-color: #2563eb;
        --fc-button-border-color: #2563eb;
        --fc-button-hover-bg-color: #1d4ed8;
        --fc-button-hover-border-color: #1d4ed8;
        --fc-button-active-bg-color: #1e40af;
        --fc-button-active-border-color: #1e40af;
        --fc-today-bg-color: #dbeafe;
        --fc-event-bg-color: #2563eb;
        --fc-event-border-color: #2563eb;
        --fc-popover-bg: white;
        --fc-popover-border-color: #e5e7eb;
        /* Light theme text colors */
        --fc-page-bg-color: white;
        --fc-neutral-text-color: #111827;
      }
      .fc .fc-toolbar-title {
        color: #111827;
      }
      .fc .fc-button {
        color: white;
      }
      [data-theme='dark'] .fc {
        --fc-border-color: #374151;
        --fc-button-bg-color: #3b82f6;
        --fc-button-border-color: #3b82f6;
        --fc-button-hover-bg-color: #2563eb;
        --fc-button-hover-border-color: #2563eb;
        --fc-button-active-bg-color: #1d4ed8;
        --fc-button-active-border-color: #1d4ed8;
        --fc-today-bg-color: #1e3a5f;
        --fc-event-bg-color: #3b82f6;
        --fc-event-border-color: #3b82f6;
        --fc-popover-bg: #1f2937;
        --fc-popover-border-color: #374151;
        /* Dark theme text colors */
        --fc-page-bg-color: #111827;
        --fc-neutral-text-color: #f3f4f6;
      }
      [data-theme='dark'] .fc .fc-toolbar-title {
        color: #f3f4f6;
      }
      [data-theme='dark'] .fc .fc-button {
        color: white;
      }
      [data-theme='dark'] .fc .fc-col-header-cell {
        background-color: #1f2937;
        color: #f3f4f6;
      }
      [data-theme='dark'] .fc .fc-daygrid-day-number {
        color: #f3f4f6;
      }
      [data-theme='dark'] .fc .fc-timegrid-slot-label {
        color: #9ca3af;
      }
      [data-theme='dark'] .fc .fc-timegrid-axis {
        background-color: #1f2937;
      }
      [data-theme='dark'] .fc .fc-timegrid-divider {
        border-color: #374151;
      }
      /* Dark theme for event detail modal and edit modal */
      [data-theme='dark'] .fixed.bg-white.dark\:bg-gray-900 {
        background-color: #1f2937;
      }
      [data-theme='dark'] .fixed .bg-white.dark\:bg-gray-900 {
        background-color: #1f2937;
      }
      [data-theme='dark'] .fixed .border-b {
        border-color: #374151;
      }
      [data-theme='dark'] .fixed .border-t {
        border-color: #374151;
      }
      [data-theme='dark'] .fixed label {
        color: #d1d5db;
      }
      [data-theme='dark'] .fixed .text-gray-500 {
        color: #9ca3af;
      }
      [data-theme='dark'] .fixed .text-gray-700 {
        color: #d1d5db;
      }
      [data-theme='dark'] .fixed .text-sm {
        color: #d1d5db;
      }
      [data-theme='dark'] .fixed input,
      [data-theme='dark'] .fixed select,
      [data-theme='dark'] .fixed textarea {
        background-color: #374151;
        border-color: #4b5563;
        color: #f3f4f6;
      }
      [data-theme='dark'] .fixed input:focus,
      [data-theme='dark'] .fixed select:focus {
        border-color: #3b82f6;
        box-shadow: 0 0 0 2px rgba(59, 130, 246, 0.3);
      }
      [data-theme='dark'] .fixed input::placeholder {
        color: #9ca3af;
      }
      [data-theme='dark'] .fixed .bg-gray-100.dark\:bg-gray-800 {
        background-color: #374151;
      }
      [data-theme='dark'] .fixed .hover\:bg-gray-200.dark\:hover\:bg-gray-700:hover {
        background-color: #4b5563;
      }
      [data-theme='dark'] .fixed .hover\:bg-gray-800:hover {
        background-color: #374151;
      }
      [data-theme='dark'] .fixed .bg-gray-800 {
        background-color: #1f2937;
      }
      [data-theme='dark'] .fixed .bg-red-50 {
        background-color: rgba(127, 29, 29, 0.3);
      }
      [data-theme='dark'] .fixed .hover\:bg-red-100:hover {
        background-color: rgba(127, 29, 29, 0.5);
      }
      [data-theme='dark'] .fixed .text-gray-400 {
        color: #9ca3af;
      }
      [data-theme='dark'] .fixed .text-gray-300 {
        color: #d1d5db;
      }
      [data-theme='dark'] .fixed .text-gray-600 {
        color: #9ca3af;
      }
      [data-theme='dark'] .fixed .text-gray-900 {
        color: #f3f4f6;
      }
      [data-theme='dark'] .fixed .text-blue-600 {
        color: #60a5fa;
      }
      [data-theme='dark'] .fixed .focus\:ring-blue-500:focus {
        box-shadow: 0 0 0 2px rgba(59, 130, 246, 0.3);
      }
      [data-theme='dark'] .fixed .border-gray-300 {
        border-color: #4b5563;
      }
      [data-theme='dark'] .fixed .border-gray-200 {
        border-color: #374151;
      }
      [data-theme='dark'] .fixed .text-red-600 {
        color: #f87171;
      }
    `,
  ],
})
// FullCalendar is given its own locale: its day names, month names and the
// toolbar title are rendered by the calendar rather than by Angular, so the
export class CalendarComponent implements AfterViewInit, OnDestroy {
  private readonly api = inject(CalendarApi);
  private readonly router = inject(Router);
  // The build's locale, which is the language the whole page is in. The same
  // code is handed to FullCalendar so its headings agree with the rest.
  private readonly locale = inject(LOCALE_ID);
  private readonly fullcalendarLocale = FULLCALENDAR_LOCALES[this.locale.split('-')[0]];
  // The directory the sharing dialog offers its people and groups from: it is
  // the organization's, and it is derived from the caller's own address on the
  // server, so there is nothing to pass it.
  private readonly orgApi = inject(OrganizationApi);
  // The FullCalendar component instance, not the DOM element. The wrapper is
  // what holds the live CalendarApi, so typing this as ElementRef<HTMLElement>
  // would hand back a div with no view on it.
  private readonly calendarRef = viewChild.required<FullCalendarComponent>('fullCalendar');

  // State
  readonly calendars = signal<CalendarModel[]>([]);
  readonly events = signal<EventModel[]>([]);
  readonly freeBusy = signal<Availability[]>([]);
  readonly selectedEvent = signal<EventApi | null>(null);
  readonly editingEvent = signal<EventModel | null>(null);
  readonly showEditModal = signal(false);
  readonly view = signal<'dayGridMonth' | 'timeGridWeek' | 'timeGridDay' | 'listWeek'>(
    'dayGridMonth',
  );
  readonly title = signal('');
  readonly saving = signal(false);
  readonly loading = signal(false);

  // --- sharing ---
  //
  // A calendar is shared by its own side — the owner, or an administrator of
  // the organization that owns it — so the dialog loads the shares for the
  // calendar chosen and shows the server's refusal when the caller is not on
  // that side, rather than deciding the question here and hiding the button.
  readonly shareModal = signal(false);
  readonly shareCalendarId = signal<number | null>(null);
  readonly shares = signal<CalendarShare[]>([]);
  readonly shareBusy = signal(false);
  readonly shareError = signal('');
  readonly orgPeople = signal<Contact[]>([]);
  readonly orgGroups = signal<OrganizationGroup[]>([]);

  // Offers are shares made to this caller that are waiting for an answer.
  // They are not calendars the caller has access to; they are questions
  // about calendars the caller may or may not want.
  readonly offers = signal<ShareOffer[]>([]);
  readonly offersBusy = signal(false);

  // Calendar visibility picker state
  readonly calendarPickerOpen = signal(false);
  readonly hiddenCalendarIds = signal<number[]>([]);

  // visibleCalendars returns the calendars that should be shown in the view.
  // By default all calendars are visible; the user can hide individual ones
  // using the picker in the toolbar.
  readonly visibleCalendars = computed(() => {
    const hidden = new Set(this.hiddenCalendarIds());
    return this.calendars().filter((c) => !hidden.has(c.id));
  });

  toggleCalendarPicker(): void {
    this.calendarPickerOpen.update((v) => !v);
  }

  isCalendarVisible(id: number): boolean {
    return !this.hiddenCalendarIds().includes(id);
  }

  toggleCalendarVisibility(id: number, event: Event): void {
    const checked = (event.target as HTMLInputElement).checked;
    this.hiddenCalendarIds.update((hidden) =>
      checked ? hidden.filter((x) => x !== id) : [...hidden, id],
    );
    // Also update FullCalendar's event sources
    this.updateFullCalendarEvents();
  }

  // Close the calendar picker when clicking outside of it
  @HostListener('document:click', ['$event'])
  onDocumentClick(event: MouseEvent): void {
    const picker = document.querySelector('#calPicker');
    if (this.calendarPickerOpen() && picker && !picker.contains(event.target as Node)) {
      this.calendarPickerOpen.set(false);
    }
  }

  // The subject select carries "user:address" or "group:id" in one value. Two
  // controls where only one may be filled is a rule somebody has to be told;
  // one control with both kinds in it is not.
  shareSubject = '';
  shareLevel: 'read' | 'write' = 'read';

  // Edit form - use a plain object for ngModel binding
  editForm = {
    id: 0,
    calendarId: 0,
    title: '',
    start: '',
    end: '',
    allDay: false,
    location: '',
    timezone: 'Europe/London',
    sequence: 0,
  };

  // Helper to update editForm and trigger change detection
  private updateEditForm(partial: Partial<typeof this.editForm>): void {
    this.editForm = { ...this.editForm, ...partial };
  }

  // --- calendars ---
  //
  // A personal calendar is something a person makes for themselves — a trip, a
  // second job, the household — and the server has always been willing to
  // store one; what was missing was anywhere to ask for it. The dialog posts
  // to the same API the event form picks its calendars from, so the calendar
  // is there in the pickers, in the colours and in the sharing dialog as soon
  // as it is made, with no second step.
  readonly createCalendarModal = signal(false);
  readonly calendarBusy = signal(false);
  readonly calendarError = signal('');

  calendarDraft = { name: '', description: '', color: '#2563eb' };

  openCreateCalendar(): void {
    this.calendarDraft = { name: '', description: '', color: '#2563eb' };
    this.calendarError.set('');
    this.createCalendarModal.set(true);
  }

  closeCreateCalendar(): void {
    this.createCalendarModal.set(false);
  }

  async createCalendar(): Promise<void> {
    const name = this.calendarDraft.name.trim();
    if (!name || this.calendarBusy()) return;

    this.calendarBusy.set(true);
    this.calendarError.set('');
    try {
      await this.api.create({
        name,
        color: this.calendarDraft.color,
        description: this.calendarDraft.description.trim(),
      });
      this.createCalendarModal.set(false);
      await this.loadCalendars();
    } catch (err) {
      this.calendarError.set(errorMessage(err));
    } finally {
      this.calendarBusy.set(false);
    }
  }

  // --- sharing ---

  // openSharing opens the dialog on the calendar the caller is most likely to
  // mean — their default — and fills the pickers it needs alongside it.
  async openSharing(): Promise<void> {
    const calendars = this.calendars();
    const preferred = calendars.find((c) => c.is_default) ?? calendars[0];
    this.shareCalendarId.set(preferred?.id ?? null);
    this.shareSubject = '';
    this.shareLevel = 'read';
    this.shareError.set(preferred ? '' : 'There is no calendar to share yet.');
    this.shareModal.set(true);

    // The pickers are filled once: the directory does not change while a
    // dialog is open, and a second request per open would be one per click on
    // a toolbar button.
    if (this.orgPeople().length === 0) {
      void this.orgApi
        .people()
        .then((res) => this.orgPeople.set(res.people ?? []))
        // Somebody with no organization has nobody to offer, which is also
        // what an empty picker says.
        .catch(() => this.orgPeople.set([]));
    }
    if (this.orgGroups().length === 0) {
      void this.orgApi
        .groups()
        .then((res) => this.orgGroups.set(res.groups ?? []))
        .catch(() => this.orgGroups.set([]));
    }
    await this.loadShares();
  }

  closeSharing(): void {
    this.shareModal.set(false);
  }

  async selectShareCalendar(id: number): Promise<void> {
    this.shareCalendarId.set(Number(id));
    this.shareSubject = '';
    await this.loadShares();
  }

  private async loadShares(): Promise<void> {
    const id = this.shareCalendarId();
    if (id === null) {
      this.shares.set([]);
      return;
    }
    this.shareError.set('');
    try {
      const res = await this.api.listShares(id);
      this.shares.set(res.shares ?? []);
    } catch (err) {
      // A refusal here is the answer to "who may change this calendar's
      // shares", so it is shown: the dialog has nothing else worth drawing,
      // and a blank list would read as "shared with nobody".
      this.shares.set([]);
      this.shareError.set(errorMessage(err));
    }
  }

  // addShare grants the chosen subject the chosen level. The server edits an
  // existing share for the same subject rather than adding a second one, so
  // the list after it is always one row per subject.
  async addShare(): Promise<void> {
    const id = this.shareCalendarId();
    if (id === null) return;
    const separator = this.shareSubject.indexOf(':');
    const kind = separator < 0 ? '' : this.shareSubject.slice(0, separator);
    const value = separator < 0 ? '' : this.shareSubject.slice(separator + 1);
    if (!value) {
      this.shareError.set('Choose a person or a group to share with.');
      return;
    }

    const req: ShareCalendarRequest =
      kind === 'group'
        ? { subject_kind: 'group', subject_group_id: Number(value), level: this.shareLevel }
        : { subject_kind: 'user', subject_address: value, level: this.shareLevel };

    this.shareBusy.set(true);
    this.shareError.set('');
    try {
      await this.api.share(id, req);
      this.shareSubject = '';
      await this.loadShares();
    } catch (err) {
      this.shareError.set(errorMessage(err));
    } finally {
      this.shareBusy.set(false);
    }
  }

  // changeShareLevel raises or lowers an existing share. It resends the same
  // subject with the new level, which the server treats as the edit it is.
  async changeShareLevel(share: CalendarShare, level: string): Promise<void> {
    const id = this.shareCalendarId();
    if (id === null) return;
    const wanted: 'read' | 'write' = level === 'write' ? 'write' : 'read';
    const req: ShareCalendarRequest =
      share.subject_kind === 'group'
        ? { subject_kind: 'group', subject_group_id: share.subject_group_id, level: wanted }
        : { subject_kind: 'user', subject_address: share.subject_address, level: wanted };
    this.shareBusy.set(true);
    this.shareError.set('');
    try {
      await this.api.share(id, req);
      await this.loadShares();
    } catch (err) {
      this.shareError.set(errorMessage(err));
    } finally {
      this.shareBusy.set(false);
    }
  }

  async removeShare(share: CalendarShare): Promise<void> {
    const id = this.shareCalendarId();
    if (id === null) return;
    this.shareBusy.set(true);
    this.shareError.set('');
    try {
      await this.api.unshare(id, share.id);
      await this.loadShares();
    } catch (err) {
      this.shareError.set(errorMessage(err));
    } finally {
      this.shareBusy.set(false);
    }
  }

  // shareLabel reads what a share names, in the words a person recognizes.
  // For pending shares it also notes that the offer is waiting for an answer.
  shareLabel(share: CalendarShare): string {
    const base =
      share.subject_kind === 'group'
        ? share.subject_name || 'a group'
        : share.subject_address || 'somebody';
    if (share.status === 'pending') {
      return `${base} (waiting for acceptance)`;
    }
    return base;
  }

  // acceptOffer records that the caller takes a calendar that was offered to
  // them. The offer disappears and the calendar appears in their list.
  async acceptOffer(offer: ShareOffer): Promise<void> {
    this.offersBusy.set(true);
    try {
      await this.api.acceptOffer(offer.id);
      await this.loadOffers();
      await this.loadCalendars();
    } catch (err) {
      console.error('Failed to accept offer:', err);
    } finally {
      this.offersBusy.set(false);
    }
  }

  // declineOffer records that the caller does not want the calendar. The offer
  // stops asking, but the owner may offer it again later.
  async declineOffer(offer: ShareOffer): Promise<void> {
    this.offersBusy.set(true);
    try {
      await this.api.declineOffer(offer.id);
      await this.loadOffers();
    } catch (err) {
      console.error('Failed to decline offer:', err);
    } finally {
      this.offersBusy.set(false);
    }
  }

  // canEditSelected is whether the event pane should offer its controls.
  // event on a calendar shared as view only would only learn it cannot be
  // edited when the save came back refused, so the offer is not made. A
  // calendar whose level is unknown — the server omits nothing today, but a
  // client that cannot tell should err towards the buttons and let the server
  // answer, rather than silently hiding them.
  canEditSelected(): boolean {
    const ext = this.selectedEvent()?.extendedProps as { calendarId?: number } | undefined;
    if (ext?.calendarId === undefined) return false;
    const cal = this.calendars().find((c) => c.id === ext.calendarId);
    return cal?.level !== 'read';
  }

  // FullCalendar options
  //
  // calendarApi is the live handle on the calendar FullCalendar built for us.
  // Nothing else can hand it over: the wrapper component creates it internally,
  // and the only way to reach it is through the component reference below. That
  // is why ngAfterViewInit has to ask for it explicitly, and why every use is
  // guarded rather than asserted with a non-null assertion.
  private calendarApi: Calendar | null = null;

  readonly calendarOptions: CalendarOptions = {
    plugins: [dayGridPlugin, timeGridPlugin, listPlugin, interactionPlugin, rrulePlugin],
    locale: this.fullcalendarLocale,
    initialView: 'dayGridMonth',
    headerToolbar: false, // We use our own toolbar
    height: 'auto',
    expandRows: true,
    events: [],
    eventTimeFormat: {
      hour: '2-digit',
      minute: '2-digit',
      meridiem: 'short',
    },
    slotMinTime: '06:00:00',
    slotMaxTime: '22:00:00',
    allDaySlot: true,
    nowIndicator: true,
    selectable: true,
    selectMirror: true,
    dayMaxEvents: true,
    weekNumbers: true,
    eventDisplay: 'block',
    eventClick: this.handleEventClick.bind(this),
    eventDrop: this.handleEventDrop.bind(this),
    eventResize: this.handleEventResize.bind(this),
    select: this.handleDateSelect.bind(this),
    datesSet: this.handleDatesSet.bind(this),
    eventContent: this.renderEventContent.bind(this),
  };

  async ngAfterViewInit(): Promise<void> {
    // The CalendarApi exists only once the wrapper has rendered, so this is the
    // first moment it can be read. Until it is, every handler below would find
    // a null api and dereference it.
    this.calendarApi = this.calendarRef().getApi();

    // The calendars have to be known before the events are fetched: the fetch
    // asks each calendar in turn, so starting it first would only ever load the
    // first range of calendars to arrive.
    await this.loadCalendars();
    await this.loadOffers();
    await this.loadEvents();
    // A CalDAV phone or desktop client writes to the same server. The page has
    // no push channel, so it looks again now and then and when it comes back
    // into view; otherwise an event made elsewhere waits for a reload.
    this.refreshTimer = setInterval(() => void this.refreshFromServer(), 60_000);
  }

  ngOnDestroy(): void {
    if (this.refreshTimer !== undefined) clearInterval(this.refreshTimer);
  }

  @HostListener('window:focus')
  protected onWindowFocus(): void {
    void this.refreshFromServer();
  }

  @HostListener('document:visibilitychange')
  protected onVisibilityChange(): void {
    if (!document.hidden) void this.refreshFromServer();
  }

  private refreshTimer?: ReturnType<typeof setInterval>;
  private refreshing = false;

  private async refreshFromServer(): Promise<void> {
    if (this.refreshing || document.hidden) return;
    this.refreshing = true;
    try {
      await this.loadCalendars();
      await this.loadEvents(true);
    } finally {
      this.refreshing = false;
    }
  }

  private async loadCalendars(): Promise<void> {
    try {
      const res = await this.api.list();
      this.calendars.set(res.calendars);
    } catch (err) {
      console.error('Failed to load calendars:', err);
    }
  }

  // loadOffers fetches the calendars offered to this caller that are still
  // waiting for an answer. It is called once on startup so the banner is
  // ready when the first calendar is drawn.
  private async loadOffers(): Promise<void> {
    this.offersBusy.set(true);
    try {
      const res = await this.api.listOffers();
      this.offers.set(res.offers ?? []);
    } catch (err) {
      console.error('Failed to load calendar offers:', err);
      this.offers.set([]);
    } finally {
      this.offersBusy.set(false);
    }
  }

  private async loadEvents(quiet = false): Promise<void> {
    const cal = this.calendarApi;
    if (!cal) return;
    const view = cal.view;
    const start = toRFC3339(view.activeStart);
    const end = toRFC3339(view.activeEnd);

    if (!quiet) this.loading.set(true);
    try {
      // The visible range replaces what was loaded, it does not add to it.
      // Appending meant every navigation, and every refetch after a save,
      // doubled the events on screen.
      const found: EventModel[] = [];
      const calendarIds = this.calendars().map((c) => c.id);
      for (const id of calendarIds) {
        // One calendar that cannot be read (a share whose access changed, a
        // calendar being deleted) must not hide every other calendar's events.
        try {
          const res = await this.api.listEvents(id, start, end);
          found.push(...res.events);
        } catch (err) {
          console.error(`Failed to load events for calendar ${id}:`, err);
        }
      }
      this.events.set(found);
      this.updateFullCalendarEvents();
    } catch (err) {
      console.error('Failed to load events:', err);
    } finally {
      if (!quiet) this.loading.set(false);
    }
  }

  private updateFullCalendarEvents(): void {
    const cal = this.calendarApi;
    if (!cal) return;
    cal.removeAllEvents();
    const visibleIds = new Set(this.visibleCalendars().map((c: CalendarModel) => c.id));
    for (const ev of this.events()) {
      if (visibleIds.has(ev.calendarId)) {
        cal.addEvent(this.toFullCalendarEvent(ev));
      }
    }
  }

  private toFullCalendarEvent(ev: EventModel): any {
    return {
      id: ev.eventId.toString(),
      title: ev.summary,
      start: ev.start,
      end: ev.end,
      allDay: ev.allDay,
      backgroundColor: this.calendarColor(ev.calendarId),
      borderColor: this.calendarColor(ev.calendarId),
      extendedProps: {
        // eventId and uid are carried here as well as id, because the handlers
        // work from extendedProps while editing and from id while dragging, and
        // a save built from one of them has to be able to find the other.
        eventId: ev.eventId,
        uid: ev.uid,
        summary: ev.summary,
        location: ev.location,
        timezone: ev.timezone,
        status: ev.status,
        organizer: ev.organizer,
        organizerAddress: ev.organizerAddress,
        sequence: ev.sequence,
        overridden: ev.overridden,
        attendees: ev.attendees || [],
        recurrenceId: ev.recurrenceId,
        calendarId: ev.calendarId,
      },
    };
  }

  private calendarColor(calendarId: number): string {
    const cal = this.calendars().find((c) => c.id === calendarId);
    return cal?.color || '#3b82f6';
  }

  // View navigation
  prev(): void {
    this.calendarApi?.prev();
  }

  next(): void {
    this.calendarApi?.next();
  }

  today(): void {
    this.calendarApi?.today();
  }

  changeView(viewName: string): void {
    this.view.set(viewName as any);
    this.calendarApi?.changeView(viewName);
  }

  handleDatesSet(arg: DatesSetArg): void {
    // The range is read from the argument FullCalendar passes rather than from
    // the stored api: the argument is the one describing the range that was just
    // set, which is not necessarily the range the api already reflects while
    // this is being called.
    this.title.set(arg.view.title);
    void this.loadEvents();
  }

  // Event interactions
  handleEventClick(arg: EventClickArg): void {
    this.selectedEvent.set(arg.event);
  }

  // onCalendarContext opens the right-click menu at the pointer. The slot under
  // the cursor is remembered so both menu entries can be prefilled with it.
  // Right-clicking an existing event leaves it to the detail panel (the
  // left-click's job) and shows no menu.
  protected onCalendarContext(ev: MouseEvent): void {
    ev.preventDefault();
    const target = ev.target as HTMLElement | null;
    if (!target || target.closest('.fc-event')) {
      this.ctxMenu.set(null);
      return;
    }
    this.ctxSlot = this.slotFromPointer(ev, target);
    // Keep the menu on screen even at the far edges of the viewport.
    this.ctxMenu.set({
      x: Math.max(4, Math.min(ev.clientX, window.innerWidth - 200)),
      y: Math.max(4, Math.min(ev.clientY, window.innerHeight - 110)),
    });
  }

  protected closeCtxMenu(): void {
    this.ctxMenu.set(null);
  }

  // ctxNewEvent creates an event in the clicked slot, as a plain right-click
  // used to do.
  protected ctxNewEvent(): void {
    const slot = this.ctxSlot;
    this.ctxSlot = null;
    this.ctxMenu.set(null);
    this.startCreateEvent(slot?.start, slot?.end, slot?.allDay ?? false);
  }

  // ctxNewMeeting opens the meetings page with the booking form filled in for
  // the clicked slot, so a meeting can be booked exactly where the pointer was.
  protected ctxNewMeeting(): void {
    const slot = this.ctxSlot;
    this.ctxSlot = null;
    this.ctxMenu.set(null);
    const from = slot?.start ?? new Date();
    const to = slot?.end ?? new Date(from.getTime() + 3600000);
    const pad = (n: number): string => String(n).padStart(2, '0');
    void this.router.navigate(['/meetings'], {
      queryParams: {
        new: '1',
        date: `${from.getFullYear()}-${pad(from.getMonth() + 1)}-${pad(from.getDate())}`,
        start: `${pad(from.getHours())}:${pad(from.getMinutes())}`,
        end: `${pad(to.getHours())}:${pad(to.getMinutes())}`,
      },
    });
  }

  // The slot the menu was opened on, kept outside the signal because the menu
  // only needs to show a position; the slot is read when an entry is picked.
  private ctxSlot: { start: Date; end: Date; allDay: boolean } | null = null;
  protected readonly ctxMenu = signal<{ x: number; y: number } | null>(null);

  @HostListener('document:keydown.escape')
  protected onEscapeKey(): void {
    this.closeCtxMenu();
  }

  // slotFromPointer maps a right-click to the calendar slot under the cursor:
  // month cells carry their date, timegrid lanes their time, and the day column
  // under the cursor's x coordinate its date. Returns null when no slot can be
  // determined (e.g. list view), in which case the form opens at "now".
  private slotFromPointer(
    ev: MouseEvent,
    target: HTMLElement,
  ): { start: Date; end: Date; allDay: boolean } | null {
    const view = this.calendarApi?.view;
    if (!view) return null;

    // Time grid views: the lane cell carries the clicked time; the day column
    // under the cursor carries the date (the first column is the time axis).
    const lane = target.closest<HTMLElement>('td.fc-timegrid-slot-lane');
    const laneTime = lane?.dataset['time'];
    if (laneTime) {
      const cols = Array.from(
        document.querySelectorAll<HTMLElement>('.fc-timegrid-col:not(.fc-timegrid-axis)'),
      );
      const idx = cols.findIndex((c) => {
        const r = c.getBoundingClientRect();
        return ev.clientX >= r.left && ev.clientX <= r.right;
      });
      if (idx >= 0) {
        const start = new Date(view.activeStart);
        start.setDate(start.getDate() + idx);
        const [h, m] = laneTime.split(':').map(Number);
        start.setHours(h || 0, m || 0, 0, 0);
        return { start, end: new Date(start.getTime() + 3600000), allDay: false };
      }
    }

    // Day grid month view: each day cell carries its date.
    const cell = target.closest<HTMLElement>('.fc-daygrid-day[data-date]');
    const cellDate = cell?.dataset['date'];
    if (cellDate) {
      const day = new Date(`${cellDate}T00:00:00`);
      if (!isNaN(day.getTime())) {
        const start = new Date(day);
        if (day.toDateString() === new Date().toDateString()) {
          // Today: open at the next full hour rather than a past one.
          start.setHours(new Date().getHours() + 1, 0, 0, 0);
        } else {
          start.setHours(9, 0, 0, 0);
        }
        return { start, end: new Date(start.getTime() + 3600000), allDay: false };
      }
    }
    return null;
  }

  handleDateSelect(arg: DateSelectArg): void {
    const defaultCal = this.calendars().find((c) => c.is_default) || this.calendars()[0];

    this.editForm = {
      id: 0,
      // Falls back to 0, which the server treats as "my default calendar" and
      // creates on demand. Guarding on a loaded calendar here silently dropped
      // every drag-select on a fresh account.
      calendarId: defaultCal ? defaultCal.id : 0,
      title: '',
      start: toLocalInputValue(arg.start),
      end: toLocalInputValue(arg.end),
      allDay: arg.allDay,
      location: '',
      timezone: (defaultCal && defaultCal.timezone) || 'UTC',
      sequence: 0,
    };
    this.editingEvent.set(null);
    this.showEditModal.set(true);
  }

  handleEventDrop(arg: EventDropArg): void {
    this.saveMovedEvent(arg.event);
  }

  handleEventResize(arg: EventResizeDoneArg): void {
    this.saveMovedEvent(arg.event);
  }

  private async saveMovedEvent(event: EventApi): Promise<void> {
    const ext = event.extendedProps as any;
    const calendarId = ext.calendarId;
    const eventId = parseInt(event.id, 10);
    const startDate = new Date(event.start!);
    const endDate = event.end ? new Date(event.end) : new Date(startDate.getTime() + 3600000);

    try {
      await this.api.updateEvent(calendarId, eventId, {
        event: {
          uid: ext.uid,
          summary: ext.summary,
          location: ext.location,
          start: toRFC3339(startDate),
          end: toRFC3339(endDate),
          allDay: event.allDay,
          timezone: ext.timezone,
          status: ext.status,
          showAs: 'BUSY',
          sequence: ext.sequence + 1,
        },
        expectedSequence: ext.sequence,
      });
      // Reload events to sync
      void this.loadEvents();
    } catch (err) {
      console.error('Failed to move event:', err);
      void this.loadEvents(); // Refetch to revert UI
    }
  }

  openCreateEvent(): void {
    this.startCreateEvent();
  }

  // startCreateEvent opens the new-event form, optionally prefilled with the
  // clicked slot (calendar right-click) instead of "now".
  startCreateEvent(start?: Date, end?: Date, allDay = false): void {
    const defaultCal = this.calendars().find((c) => c.is_default) || this.calendars()[0];

    const from = start ?? new Date();
    const to = end ?? new Date(from.getTime() + 3600000);

    this.editForm = {
      id: 0,
      // 0 means "my default calendar"; the server creates it if the account
      // does not have one yet, so the button works on a fresh mailbox.
      calendarId: defaultCal ? defaultCal.id : 0,
      title: '',
      start: toLocalInputValue(from),
      end: toLocalInputValue(to),
      allDay,
      location: '',
      timezone: (defaultCal && defaultCal.timezone) || 'UTC',
      sequence: 0,
    };
    this.editingEvent.set(null);
    this.showEditModal.set(true);
  }

  editEvent(event: EventApi): void {
    const ext = event.extendedProps as any;
    this.closeEventDetail();
    const startDate = new Date(event.start!);
    const endDate = event.end ? new Date(event.end) : new Date(startDate.getTime() + 3600000);
    this.editForm = {
      id: parseInt(event.id, 10),
      calendarId: ext.calendarId,
      title: ext.summary,
      start: toLocalInputValue(startDate),
      end: toLocalInputValue(endDate),
      allDay: event.allDay,
      location: ext.location || '',
      timezone: ext.timezone,
      sequence: ext.sequence,
    };
    // editingEvent is what the modal reads to decide whether it is editing or
    // creating, so it has to be the model as the API returned it. Handing it
    // extendedProps instead meant the modal read a record with no eventId and
    // titled an edit of an existing event "New Event".
    this.editingEvent.set(this.eventModelFor(event));
    this.showEditModal.set(true);
  }

  // eventModelFor rebuilds the model an EventApi was made from. The mapping runs
  // the other way too, in toFullCalendarEvent, so this is its inverse.
  private eventModelFor(event: EventApi): EventModel {
    const ext = event.extendedProps as any;
    const startDate = event.start ? new Date(event.start) : new Date();
    return {
      eventId: parseInt(event.id, 10),
      calendarId: ext.calendarId,
      uid: ext.uid,
      recurrenceId: ext.recurrenceId,
      summary: ext.summary,
      location: ext.location,
      start: startDate.toISOString(),
      end: (event.end
        ? new Date(event.end)
        : new Date(startDate.getTime() + 3600000)
      ).toISOString(),
      allDay: event.allDay,
      timezone: ext.timezone,
      status: ext.status,
      organizer: ext.organizer,
      organizerAddress: ext.organizerAddress,
      sequence: ext.sequence,
      overridden: ext.overridden,
      attendees: ext.attendees || [],
    };
  }

  async saveEvent(): Promise<void> {
    const form = this.editForm;
    if (!form.title.trim()) return;

    // Convert datetime-local strings to RFC3339 UTC
    const toRFC = (s: string): string => {
      const d = new Date(s);
      return d.toISOString().replace(/\.\d{3}Z$/, 'Z');
    };

    this.saving.set(true);
    try {
      const eventData: ICalEvent = {
        // The uid names the series, so it comes from the event being edited
        // rather than from a new one. A save without it leaves the server to
        // invent a uid and quietly create a second event instead of updating
        // the one the user is looking at.
        uid: form.id ? this.events().find((e) => e.eventId === form.id)?.uid : undefined,
        summary: form.title,
        location: form.location,
        start: toRFC(form.start),
        end: toRFC(form.end),
        allDay: form.allDay,
        timezone: form.timezone,
        status: 'CONFIRMED',
        showAs: 'BUSY',
        sequence: form.id ? form.sequence + 1 : 1,
      };

      if (form.id) {
        await this.api.updateEvent(form.calendarId, form.id, {
          event: eventData,
          expectedSequence: form.sequence,
        });
      } else {
        await this.api.createEvent(form.calendarId, { event: eventData });
      }
      this.closeEditModal();
      void this.loadEvents();
    } catch (err) {
      console.error('Failed to save event:', err);
      alert('Failed to save event: ' + (err as Error).message);
    } finally {
      this.saving.set(false);
    }
  }

  async deleteEvent(event: EventApi): Promise<void> {
    if (!confirm('Delete this event?')) return;

    const ext = event.extendedProps as any;
    const calendarId = ext.calendarId;
    const eventId = parseInt(event.id, 10);

    try {
      await this.api.deleteEvent(calendarId, eventId);
      this.closeEventDetail();
      void this.loadEvents();
    } catch (err) {
      console.error('Failed to delete event:', err);
      alert('Failed to delete event: ' + (err as Error).message);
    }
  }

  closeEventDetail(): void {
    this.selectedEvent.set(null);
  }

  closeEditModal(): void {
    this.showEditModal.set(false);
    this.editingEvent.set(null);
    this.editForm = {
      id: 0,
      calendarId: 0,
      title: '',
      start: '',
      end: '',
      allDay: false,
      location: '',
      timezone: 'Europe/London',
      sequence: 0,
    };
  }

  protected formatDateTime = formatDateTime;
  protected formatDate = formatDate;

  // Format helpers for template (FullCalendar EventApi uses Date objects)
  protected fmtTime(d: Date | null | undefined): string {
    return d ? formatDateTime(d.toISOString()) : '';
  }
  protected fmtDate(d: Date | null | undefined): string {
    return d ? formatDate(d.toISOString()) : '';
  }
  protected fmtDateTime(d: Date | null | undefined): string {
    return d ? formatDateTime(d.toISOString()) : '';
  }

  private renderEventContent(eventInfo: any) {
    // Custom event rendering if needed
    return {
      html: `<div class="fc-event-title">${eventInfo.event.title}</div>`,
    };
  }
}
