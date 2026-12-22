import { Injectable, inject } from '@angular/core';
import { MailApi } from '../mail/mail-api';
import { CalendarApi } from '../calendar/calendar-api';
import { ContactsApi } from '../contacts/contacts-api';
import { MessageSummary, MessageDetail } from '../mail/mail.models';
import { Calendar, Event, ICalEvent } from '../calendar/calendar.models';
import { Contact, ContactInput } from '../contacts/contacts.models';
import { formatDate } from '../mail/ui';

// The assistant's tools, and the runner that executes them — in the browser,
// against the signed-in user's own session. This is the whole design of the
// assistant's reach: every tool is one of the API calls the user's own
// interface makes, with the user's own rights. A confused or compromised model
// gains nothing the signed-in user could not do themselves, and an assistant
// that acts for a whole organization still acts as each member, on each
// member's machine.

// One tool definition, as the providers' schemas are spelled: the same names,
// arguments and descriptions the server offers in organization mode, so an
// answer behaves the same whichever path carried it.
export interface ClientToolDef {
  name: string;
  description: string;
  parameters: Record<string, unknown>;
}

// The twelve tools: mail, calendar and address book. Mail search retrieves by
// meaning when the server's AI search is on — the assistant asks for it by
// default, and the endpoint falls back to word search when the index is not
// there, flagged, so a search never dead-ends.
export const CLIENT_TOOL_DEFS: ClientToolDef[] = [
  {
    name: 'search_mail',
    description:
      "Search the user's mail for messages matching words in any header or body. Returns message ids, senders, subjects and dates; use read_mail to read one in full.",
    parameters: {
      type: 'object',
      properties: {
        query: {
          type: 'string',
          description:
            "The words to search for, for example an invoice number or a person's name.",
        },
        folder: {
          type: 'string',
          description:
            'Optional folder name to restrict the search to, for example INBOX. Omit to search every folder the user can read.',
        },
        limit: {
          type: 'integer',
          description:
            'Optional maximum number of messages to return, between 1 and 50. Defaults to 20.',
        },
      },
      required: ['query'],
    },
  },
  {
    name: 'read_mail',
    description:
      'Read one message in full: its headers and its text body. Use the id that search_mail or list_mail returned.',
    parameters: {
      type: 'object',
      properties: {
        id: { type: 'integer', description: 'The message id.' },
      },
      required: ['id'],
    },
  },
  {
    name: 'list_mail',
    description:
      'List the most recent messages of one folder, newest first, with their ids. Use it to see what is in a folder before reading or searching it.',
    parameters: {
      type: 'object',
      properties: {
        folder: {
          type: 'string',
          description: 'The folder name, for example INBOX, Sent or Archive.',
        },
        limit: {
          type: 'integer',
          description:
            'Optional maximum number of messages to return, between 1 and 50. Defaults to 20.',
        },
      },
      required: ['folder'],
    },
  },
  {
    name: 'list_events',
    description:
      'List calendar events in a time window, with their ids. Search the calendar by words in the summary or location with the query field, or leave it out to see everything in the window.',
    parameters: {
      type: 'object',
      properties: {
        calendar: {
          type: 'string',
          description:
            'Optional calendar name to restrict the listing to. Omit to look at every calendar the user can read.',
        },
        from: {
          type: 'string',
          description: 'Optional window start, RFC3339 or YYYY-MM-DD. Defaults to now.',
        },
        to: {
          type: 'string',
          description: 'Optional window end, RFC3339 or YYYY-MM-DD. Defaults to one week from now.',
        },
        query: {
          type: 'string',
          description: 'Optional words the summary or location must contain.',
        },
        limit: {
          type: 'integer',
          description:
            'Optional maximum number of events to return, between 1 and 50. Defaults to 20.',
        },
      },
    },
  },
  {
    name: 'read_event',
    description:
      'Read one calendar event in full: summary, time, location, description and attendees. Use the event id that list_events returned.',
    parameters: {
      type: 'object',
      properties: {
        id: { type: 'integer', description: 'The event id.' },
      },
      required: ['id'],
    },
  },
  {
    name: 'create_event',
    description:
      'Create a calendar event. It is saved, not invited: nobody is notified unless the user asks for an invitation separately.',
    parameters: {
      type: 'object',
      properties: {
        calendar: {
          type: 'string',
          description: 'Optional calendar name. Defaults to the user\'s default calendar.',
        },
        summary: {
          type: 'string',
          description: 'What the event is, for example the meeting title.',
        },
        start: {
          type: 'string',
          description: 'When it starts, RFC3339 (2026-01-02T15:00:00Z) or a date for an all-day event.',
        },
        end: {
          type: 'string',
          description:
            'When it ends, same shape as start. For an all-day event the end date is exclusive.',
        },
        all_day: {
          type: 'boolean',
          description: 'True for an event without an hour, like a holiday. Defaults to false.',
        },
        location: {
          type: 'string',
          description: 'Optional place, for example a room or an address.',
        },
        description: {
          type: 'string',
          description: 'Optional longer text about the event.',
        },
      },
      required: ['summary', 'start', 'end'],
    },
  },
  {
    name: 'update_event',
    description:
      'Change an existing event: move it, rename it, give it a location or a description, or cancel it. Only the fields given are changed.',
    parameters: {
      type: 'object',
      properties: {
        id: {
          type: 'integer',
          description: 'The event id, as list_events or read_event returned it.',
        },
        summary: { type: 'string', description: 'Optional new title.' },
        start: { type: 'string', description: 'Optional new start, RFC3339 or YYYY-MM-DD.' },
        end: { type: 'string', description: 'Optional new end, RFC3339 or YYYY-MM-DD.' },
        location: { type: 'string', description: 'Optional new location.' },
        description: { type: 'string', description: 'Optional new description.' },
        cancelled: {
          type: 'boolean',
          description:
            'True to cancel the event, keeping the row so attendees see it was called off.',
        },
      },
      required: ['id'],
    },
  },
  {
    name: 'list_contacts',
    description:
      "List the people in an address book, with their card ids. The user's personal book is the default.",
    parameters: {
      type: 'object',
      properties: {
        book: {
          type: 'string',
          description: 'Optional address book name. Omit for the personal book.',
        },
        limit: {
          type: 'integer',
          description:
            'Optional maximum number of contacts to return, between 1 and 50. Defaults to 20.',
        },
      },
    },
  },
  {
    name: 'search_contacts',
    description:
      'Find people in the address books by name, email, organization or notes. Returns the card ids that read_contact and update_contact need.',
    parameters: {
      type: 'object',
      properties: {
        query: {
          type: 'string',
          description: 'The words to look for, for example a name or a company.',
        },
        book: {
          type: 'string',
          description:
            'Optional address book name to restrict the search to. Omit to search the personal book.',
        },
        limit: {
          type: 'integer',
          description:
            'Optional maximum number of contacts to return, between 1 and 50. Defaults to 20.',
        },
      },
      required: ['query'],
    },
  },
  {
    name: 'read_contact',
    description:
      'Read one contact card in full: name, addresses, phones, organization and notes.',
    parameters: {
      type: 'object',
      properties: {
        id: {
          type: 'integer',
          description: 'The card id, as list_contacts or search_contacts returned it.',
        },
      },
      required: ['id'],
    },
  },
  {
    name: 'create_contact',
    description: 'Add a person to an address book. The personal book is the default.',
    parameters: {
      type: 'object',
      properties: {
        display_name: {
          type: 'string',
          description: "The person's name, for example as it should appear in the book.",
        },
        email: { type: 'string', description: 'Optional email address.' },
        phone: { type: 'string', description: 'Optional phone number.' },
        organization: { type: 'string', description: 'Optional company or organization.' },
        book: {
          type: 'string',
          description: 'Optional address book name. Defaults to the personal book.',
        },
      },
      required: ['display_name'],
    },
  },
  {
    name: 'update_contact',
    description:
      'Change fields of an existing contact card. Only the fields given are changed; everything else on the card is kept.',
    parameters: {
      type: 'object',
      properties: {
        id: {
          type: 'integer',
          description: 'The card id, as search_contacts returned it.',
        },
        display_name: { type: 'string', description: 'Optional new name.' },
        email: {
          type: 'string',
          description: 'Optional new email address, replacing the current ones.',
        },
        phone: {
          type: 'string',
          description: 'Optional new phone number, replacing the current ones.',
        },
        organization: { type: 'string', description: 'Optional new organization.' },
        title: { type: 'string', description: 'Optional new job title.' },
        notes: { type: 'string', description: 'Optional new notes.' },
      },
      required: ['id'],
    },
  },
];

// ClientToolRunner is what the loops see: one call in, the user's session's
// answer out. Both the organization's leg loop and the browser's own personal
// loop run their calls through this, so the tools behave identically.
export interface ClientToolRunner {
  run(name: string, args: Record<string, unknown>): Promise<string>;
}

// ClientTools executes the twelve tools against the signed-in user's own
// session APIs. The owner scopes the mail tools: a chat tied to a shared
// mailbox acts on that mailbox, the way the composer's tie does. The
// calendar and the address book are the user's own, always.
@Injectable({ providedIn: 'root' })
export class ClientTools implements ClientToolRunner {
  private readonly mailApi = inject(MailApi);
  private readonly calendarApi = inject(CalendarApi);
  private readonly contactsApi = inject(ContactsApi);

  // Folder ids, resolved once per name: the tools name folders and the mail
  // API numbers them.
  private readonly folderIds = new Map<string, number>();

  async run(name: string, args: Record<string, unknown>, owner?: string): Promise<string> {
    switch (name) {
      case 'search_mail':
        return this.searchMail(args, owner);
      case 'read_mail':
        return this.readMail(args, owner);
      case 'list_mail':
        return this.listMail(args, owner);
      case 'list_events':
        return this.listEvents(args);
      case 'read_event':
        return this.readEvent(args);
      case 'create_event':
        return this.createEvent(args);
      case 'update_event':
        return this.updateEvent(args);
      case 'list_contacts':
        return this.listContacts(args);
      case 'search_contacts':
        return this.searchContacts(args);
      case 'read_contact':
        return this.readContact(args);
      case 'create_contact':
        return this.createContact(args);
      case 'update_contact':
        return this.updateContact(args);
      default:
        throw new Error(`unknown tool ${name}`);
    }
  }

  // --- mail --------------------------------------------------------------------

  private async searchMail(
    args: Record<string, unknown>,
    owner?: string,
  ): Promise<string> {
    const query = str(args['query']).trim();
    if (!query) throw new Error('search_mail needs a query');
    const folderId = await this.folderID(str(args['folder']), owner);
    // The assistant's search asks for the semantic one by default: the
    // endpoint answers with the index when it is there and with the word
    // search — flagged — when it is not, so this never dead-ends.
    const res = await this.mailApi.search(query, folderId, this.limit(args['limit']), owner, true);
    const lines = this.summarize(res.messages ?? []);
    if (res.ai_requested) {
      return lines + '\n(ai search was not available; the word search answered)';
    }
    return lines;
  }

  private async readMail(args: Record<string, unknown>, owner?: string): Promise<string> {
    const id = int(args['id']);
    if (!id) throw new Error('read_mail needs an id');
    const detail = await this.mailApi.get(id, owner);
    return this.renderDetail(detail);
  }

  private async listMail(args: Record<string, unknown>, owner?: string): Promise<string> {
    const folder = str(args['folder']).trim();
    if (!folder) throw new Error('list_mail needs a folder');
    const folderId = await this.folderID(folder, owner);
    const page = await this.mailApi.listMessages(folderId, {
      limit: this.limit(args['limit']),
      owner,
    });
    return this.summarize(page.messages ?? []);
  }

  private toolLimitBound(n: number): number {
    return Math.max(1, Math.min(50, n));
  }

  private limit(raw: unknown): number {
    const n = Number(raw);
    if (!Number.isFinite(n) || n <= 0) return 20;
    return this.toolLimitBound(Math.floor(n));
  }

  private async folderID(name: string, owner?: string): Promise<number> {
    const key = `${owner ?? ''}\u0000${name.trim().toLowerCase()}`;
    if (!key.endsWith('\u0000')) {
      const cached = this.folderIds.get(key);
      if (cached !== undefined) return cached;
    }
    const trimmed = name.trim();
    if (!trimmed) return 0;
    const res = await this.mailApi.listFolders(owner);
    for (const f of res.folders ?? []) {
      if (f.name.toLowerCase() === trimmed.toLowerCase()) {
        this.folderIds.set(key, f.id);
        return f.id;
      }
    }
    throw new Error(`no folder named ${name}`);
  }

  // summarize renders the messages the way the server's tool output did, so an
  // answer looks the same whichever path carried it.
  private summarize(messages: MessageSummary[]): string {
    if (messages.length === 0) return 'No messages matched.';
    return messages
      .map((m) => {
        let line = `[${m.id}] ${formatDate(m.date)} — ${senderLabel(m.from_name, m.from)}`;
        if (m.subject) line += ` — "${m.subject}"`;
        if (m.has_attachments) line += ' (has attachments)';
        return line;
      })
      .join('\n');
  }

  private renderDetail(d: MessageDetail): string {
    const lines = [`Message ${d.id}`, `Date: ${formatDate(d.date)}`];
    if (d.from?.length) lines.push(`From: ${addressList(d.from)}`);
    if (d.to?.length) lines.push(`To: ${addressList(d.to)}`);
    if (d.cc?.length) lines.push(`Cc: ${addressList(d.cc)}`);
    if (d.subject) lines.push(`Subject: ${d.subject}`);
    if (d.attachments?.length) {
      lines.push(`Attachments: ${d.attachments.map((a) => a.filename).join(', ')}`);
    }
    let body = (d.text_body ?? '').trim();
    if (!body) body = '(the message has no plain-text body)';
    const bodyLimit = 12000;
    if (body.length > bodyLimit) body = body.slice(0, bodyLimit) + '\n… (truncated)';
    return lines.join('\n') + '\n\n' + body;
  }

  // --- calendar ------------------------------------------------------------------

  private async listEvents(args: Record<string, unknown>): Promise<string> {
    const now = new Date();
    const from = this.windowStart(args['from'], now);
    const to = this.windowEnd(args['to'], now);
    const limit = this.limit(args['limit']);
    const query = str(args['query']).trim().toLowerCase();
    const calendars = await this.calendarsFor(str(args['calendar']));

    const found: Event[] = [];
    for (const cal of calendars) {
      try {
        const res = await this.calendarApi.listEvents(
          cal.id,
          from.toISOString(),
          to.toISOString(),
        );
        for (const ev of res.events ?? []) found.push(ev);
      } catch {
        // A calendar that cannot be listed is skipped: the listing is of
        // every calendar the user can read, and one refusal is not the end.
      }
    }
    found.sort((a, b) => a.start.localeCompare(b.start));
    const matched = query
      ? found.filter(
          (ev) =>
            (ev.summary ?? '').toLowerCase().includes(query) ||
            (ev.location ?? '').toLowerCase().includes(query),
        )
      : found;
    if (matched.length === 0) return 'No events in the window.';
    return matched
      .slice(0, limit)
      .map((ev) => {
        let line = `[${ev.eventId}] ${ev.start} — ${ev.summary || '(no title)'}`;
        if (ev.location) line += ` @ ${ev.location}`;
        return line;
      })
      .join('\n');
  }

  private async readEvent(args: Record<string, unknown>): Promise<string> {
    const id = int(args['id']);
    if (!id) throw new Error('read_event needs an id');
    const { calendarId, event } = await this.findEvent(id);
    const lines = [
      `Event ${event.eventId} (calendar ${calendarId})`,
      `Summary: ${event.summary || '(no title)'}`,
      `Start: ${event.start}`,
      `End: ${event.end}`,
      event.allDay ? 'All-day' : '',
      event.location ? `Location: ${event.location}` : '',
      event.status && event.status !== 'CONFIRMED' ? `Status: ${event.status}` : '',
    ].filter(Boolean);
    if (event.attendees?.length) {
      lines.push(
        `Attendees: ${event.attendees
          .map((a) => `${a.displayName || a.address} <${a.address}>`)
          .join(', ')}`,
      );
    }
    // The description is not a column of its own: it is read out of the
    // event's iCalendar document, the way any client reads it.
    const description = await this.eventDescription(calendarId, id);
    if (description) lines.push(`Description: ${description}`);
    return lines.join('\n');
  }

  private async createEvent(args: Record<string, unknown>): Promise<string> {
    const summary = str(args['summary']).trim();
    const start = str(args['start']).trim();
    const end = str(args['end']).trim();
    if (!summary || !start || !end) {
      throw new Error('create_event needs a summary, a start and an end');
    }
    const calendars = await this.writableCalendars(str(args['calendar']));
    if (calendars.length === 0) throw new Error('the user has no writable calendar');
    // The named calendar when one was named, the default when there is one,
    // the first writable otherwise.
    const target =
      calendars.find((c) => c.is_default) ?? calendars[0];
    const draft: ICalEvent = {
      summary,
      start,
      end,
      allDay: args['all_day'] === true,
    };
    const location = str(args['location']).trim();
    if (location) draft.location = location;
    const description = str(args['description']).trim();
    if (description) draft.description = description;
    const created = await this.calendarApi.createEvent(target.id, { event: draft });
    return `Created event ${created.eventId} on "${target.name}": ${summary}, ${start} – ${end}.`;
  }

  private async updateEvent(args: Record<string, unknown>): Promise<string> {
    const id = int(args['id']);
    if (!id) throw new Error('update_event needs an id');
    const { calendarId, event } = await this.findEvent(id);

    if (args['cancelled'] === true) {
      await this.calendarApi.cancelEvent(calendarId, id);
      return `Cancelled event ${id}: ${event.summary || '(no title)'}.`;
    }

    // Only the fields given are changed: the fetched event is the base, and
    // the patch is merged onto it. The sequence rides along so a client that
    // changed the event meanwhile is told, not overwritten.
    const draft: ICalEvent = {
      summary: str(args['summary']).trim() || event.summary,
      start: str(args['start']).trim() || event.start,
      end: str(args['end']).trim() || event.end,
      allDay: event.allDay,
      timezone: event.timezone,
      sequence: event.sequence,
    };
    const location = str(args['location']).trim();
    draft.location = location || event.location;
    const description = str(args['description']).trim();
    if (description) {
      draft.description = description;
    } else {
      // A description the schema does not model rides in the event's
      // iCalendar document; keeping it means reading it out before the write
      // replaces the document.
      const kept = await this.eventDescription(calendarId, id);
      if (kept) draft.description = kept;
    }
    const updated = await this.calendarApi.updateEvent(calendarId, id, {
      event: draft,
      expectedSequence: event.sequence,
    });
    return `Updated event ${updated.eventId}: ${draft.summary}, ${draft.start} – ${draft.end}.`;
  }

  // eventDescription reads the DESCRIPTION property out of an event's
  // iCalendar document: the description is not a column of its own, and a
  // write that replaces the document must carry it over or lose it.
  private async eventDescription(calendarId: number, eventId: number): Promise<string> {
    try {
      const blob = await this.calendarApi.eventICS(calendarId, eventId);
      const text = await blob.text();
      return icsDescription(text);
    } catch {
      return '';
    }
  }

  // findEvent locates the event across the calendars the user can read: the
  // event routes are per-calendar, so the id is tried where it may live. The
  // wrong calendar answers not-found, and the next one is asked.
  private async findEvent(id: number): Promise<{ calendarId: number; event: Event }> {
    const { calendars } = await this.calendarApi.list();
    for (const cal of calendars) {
      try {
        const event = await this.calendarApi.getEvent(cal.id, id);
        return { calendarId: cal.id, event };
      } catch {
        // Not on this calendar; the next one may hold it.
      }
    }
    throw new Error(`no event with id ${id} in a calendar the user can read`);
  }

  // calendarsFor resolves the calendar argument: the named one, or every
  // calendar the user can read.
  private async calendarsFor(name: string): Promise<Calendar[]> {
    const { calendars } = await this.calendarApi.list();
    const trimmed = name.trim();
    if (!trimmed) return calendars;
    const match = calendars.find(
      (c) =>
        c.name.toLowerCase() === trimmed.toLowerCase() ||
        (c.display_name ?? '').toLowerCase() === trimmed.toLowerCase(),
    );
    if (!match) throw new Error(`no calendar named ${name}`);
    return [match];
  }

  // writableCalendars resolves the calendar a new event goes on: the named
  // one, or the ones the user may write to, default first.
  private async writableCalendars(name: string): Promise<Calendar[]> {
    const all = await this.calendarsFor(name);
    if (name.trim()) return all; // a named calendar: its level decides at save time
    const writable = all.filter((c) => c.level !== 'read');
    return writable.length > 0 ? writable : all;
  }

  private windowStart(raw: unknown, now: Date): Date {
    const s = str(raw).trim();
    if (!s) return now;
    return parseWindow(s, now, false);
  }

  private windowEnd(raw: unknown, now: Date): Date {
    const s = str(raw).trim();
    if (!s) return new Date(now.getTime() + 7 * 24 * 60 * 60 * 1000);
    return parseWindow(s, now, true);
  }

  // --- contacts ------------------------------------------------------------------

  private async listContacts(args: Record<string, unknown>): Promise<string> {
    const book = await this.bookFor(str(args['book']));
    const { contacts } = await this.contactsApi.listContacts(book.id);
    const limited = (contacts ?? []).slice(0, this.limit(args['limit']));
    if (limited.length === 0) return `No contacts in "${book.name}".`;
    return limited.map((c) => this.contactLine(c)).join('\n');
  }

  private async searchContacts(args: Record<string, unknown>): Promise<string> {
    const query = str(args['query']).trim().toLowerCase();
    if (!query) throw new Error('search_contacts needs a query');
    const book = await this.bookFor(str(args['book']));
    const { contacts } = await this.contactsApi.listContacts(book.id);
    const words = query.split(/\s+/).filter(Boolean);
    const matched = (contacts ?? []).filter((c) => {
      const hay = [
        c.displayName,
        ...(c.emails ?? []).map((e) => e.value),
        ...(c.phones ?? []).map((p) => p.value),
        c.organization,
        c.title,
        c.notes,
      ]
        .filter(Boolean)
        .join(' ')
        .toLowerCase();
      return words.every((w) => hay.includes(w));
    });
    if (matched.length === 0) return 'No contacts matched.';
    return matched
      .slice(0, this.limit(args['limit']))
      .map((c) => this.contactLine(c))
      .join('\n');
  }

  private async readContact(args: Record<string, unknown>): Promise<string> {
    const id = int(args['id']);
    if (!id) throw new Error('read_contact needs an id');
    // The card is found in the personal book first, then the others: the id
    // the search returned names the card, and the book is usually the one
    // that was searched.
    const { books } = await this.contactsApi.listBooks();
    for (const book of this.booksOrdered(books)) {
      try {
        const contact = await this.contactsApi.getContact(book.id, id);
        return this.renderContact(contact);
      } catch {
        // Not in this book; the next one may hold it.
      }
    }
    throw new Error(`no contact card with id ${id}`);
  }

  private async createContact(args: Record<string, unknown>): Promise<string> {
    const displayName = str(args['display_name']).trim();
    if (!displayName) throw new Error('create_contact needs a display_name');
    const book = await this.bookFor(str(args['book']));
    const input: ContactInput = { displayName };
    const email = str(args['email']).trim();
    if (email) input.emails = [{ value: email }];
    const phone = str(args['phone']).trim();
    if (phone) input.phones = [{ value: phone }];
    const organization = str(args['organization']).trim();
    if (organization) input.organization = organization;
    const created = await this.contactsApi.createContact(book.id, input);
    return `Added ${displayName} to "${book.name}" as card ${created.id}.`;
  }

  private async updateContact(args: Record<string, unknown>): Promise<string> {
    const id = int(args['id']);
    if (!id) throw new Error('update_contact needs an id');
    // The card is found the way read_contact finds it, and the patch is
    // merged onto what the card already holds.
    const { books } = await this.contactsApi.listBooks();
    for (const book of this.booksOrdered(books)) {
      let current: Contact;
      try {
        current = await this.contactsApi.getContact(book.id, id);
      } catch {
        continue;
      }
      const input: ContactInput = {
        displayName: str(args['display_name']).trim() || current.displayName,
        emails:
          str(args['email']).trim() !== ''
            ? [{ value: str(args['email']).trim() }]
            : current.emails,
        phones:
          str(args['phone']).trim() !== ''
            ? [{ value: str(args['phone']).trim() }]
            : current.phones,
        organization: str(args['organization']).trim() || current.organization,
        title: str(args['title']).trim() || current.title,
        notes: str(args['notes']).trim() || current.notes,
      };
      const updated = await this.contactsApi.updateContact(book.id, id, input);
      return `Updated card ${updated.id} in "${book.name}": ${input.displayName}.`;
    }
    throw new Error(`no contact card with id ${id}`);
  }

  // bookFor resolves the address book: the named one, or the personal one.
  private async bookFor(name: string): Promise<{ id: number; name: string }> {
    const { books } = await this.contactsApi.listBooks();
    if (books.length === 0) throw new Error('the user has no address book');
    const trimmed = name.trim();
    if (!trimmed) {
      return books.find((b) => b.scope === 'personal') ?? books[0];
    }
    const match = books.find((b) => b.name.toLowerCase() === trimmed.toLowerCase());
    if (!match) throw new Error(`no address book named ${name}`);
    return match;
  }

  // booksOrdered puts the personal book first: the default the tools answer
  // from, and the book the ids most often name.
  private booksOrdered<T extends { id: number; scope?: string }>(books: T[]): T[] {
    return [...books].sort((a, b) => {
      const ap = a.scope === 'personal' ? 0 : 1;
      const bp = b.scope === 'personal' ? 0 : 1;
      return ap - bp;
    });
  }

  private contactLine(c: Contact): string {
    let line = `[${c.id}] ${c.displayName || '(no name)'}`;
    const email = c.emails?.[0]?.value;
    if (email) line += ` — ${email}`;
    if (c.organization) line += ` (${c.organization})`;
    return line;
  }

  private renderContact(c: Contact): string {
    const lines = [`Contact ${c.id}`, `Name: ${c.displayName || '(no name)'}`];
    if (c.emails?.length) lines.push(`Email: ${c.emails.map((e) => e.value).join(', ')}`);
    if (c.phones?.length) lines.push(`Phone: ${c.phones.map((p) => p.value).join(', ')}`);
    if (c.organization) lines.push(`Organization: ${c.organization}`);
    if (c.title) lines.push(`Title: ${c.title}`);
    if (c.addresses?.length) {
      lines.push(
        `Addresses: ${c.addresses
          .map((a) => [a.street, a.city, a.region, a.country].filter(Boolean).join(', '))
          .join('; ')}`,
      );
    }
    if (c.notes) lines.push(`Notes: ${c.notes}`);
    return lines.join('\n');
  }
}

// parseWindow reads a window bound: RFC3339 as it stands, or a bare date read
// as that day — the start at midnight, the end at the day's close.
function parseWindow(s: string, now: Date, endOfDay: boolean): Date {
  const asDate = /^\d{4}-\d{2}-\d{2}$/.test(s);
  const d = new Date(asDate ? `${s}T00:00:00Z` : s);
  if (Number.isNaN(d.getTime())) return now;
  if (asDate && endOfDay) return new Date(d.getTime() + 24 * 60 * 60 * 1000 - 1000);
  return d;
}

// icsDescription pulls the DESCRIPTION property out of an iCalendar document:
// folded lines are unfolded, and the RFC 5545 escapes are resolved.
function icsDescription(ics: string): string {
  const unfolded = ics.replace(/\r?\n[ \t]/g, '');
  for (const line of unfolded.split(/\r?\n/)) {
    const upper = line.toUpperCase();
    if (!upper.startsWith('DESCRIPTION')) continue;
    const colon = line.indexOf(':');
    if (colon < 0) continue;
    return line
      .slice(colon + 1)
      .replace(/\\n/gi, '\n')
      .replace(/\\([\\,;"])/g, '$1');
  }
  return '';
}

function str(v: unknown): string {
  return typeof v === 'string' ? v : v === undefined || v === null ? '' : String(v);
}

function int(v: unknown): number {
  const n = Number(v);
  return Number.isFinite(n) ? Math.floor(n) : 0;
}

function senderLabel(name: string, address: string): string {
  const n = (name ?? '').trim();
  const a = (address ?? '').trim();
  if (n && a) return `${n} <${a}>`;
  return n || a;
}

function addressList(addrs: Array<{ name?: string; address: string }>): string {
  return addrs
    .map((a) => ((a.name ?? '').trim() ? `${a.name} <${a.address}>` : a.address))
    .join(', ');
}