import { ChangeDetectionStrategy, Component, OnInit, inject, signal } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { AdminApi } from '../core/admin/admin-api';
import { SharedMailbox, SharedMailboxGrant } from '../core/admin/admin.models';
import { errorMessage } from '../core/http-error';
import {
  AdminButton,
  Busy,
  Field,
  Multiselect,
  Notice,
  PageEmpty,
  PageHeader,
  Panel,
  inputClass,
  tableCellClass,
  tableHeadClass,
} from '../core/admin/ui';
import { AdminNavComponent } from '../core/admin/admin-nav.component';
import { AdminPageComponent } from '../core/admin/admin-page.component';
import { AdminListFooter, AdminSearch } from '../core/admin/admin-list';

@Component({
  selector: 'app-admin-shared-mailboxes',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [
    FormsModule,
    AdminButton,
    Busy,
    Field,
    Multiselect,
    Notice,
    PageEmpty,
    PageHeader,
    Panel,
    AdminNavComponent,
    AdminPageComponent,
    AdminSearch,
    AdminListFooter,
  ],
  templateUrl: './admin-shared-mailboxes.component.html',
})
export class AdminSharedMailboxesComponent implements OnInit {
  private readonly api = inject(AdminApi);

  protected readonly head = tableHeadClass;
  protected readonly cell = tableCellClass;
  protected readonly inputClass = inputClass;

  protected readonly boxes = signal<SharedMailbox[]>([]);
  protected readonly total = signal(0);
  protected query = '';
  protected page = 1;
  protected readonly pageSize = 20;
  protected readonly loading = signal(true);
  protected readonly busy = signal(false);
  protected readonly creating = signal(false);
  protected readonly error = signal('');
  protected readonly ok = signal('');
  protected readonly memberFor = signal('');
  protected readonly availableUsers = signal<string[]>([]);

  protected memberAddresses: string[] = [];
  // Every grant starts as a deliberate role choice: the form opens on read, so
  // a higher level is chosen each time rather than inherited from the last
  // grant somebody made on this page.
  protected memberLevel: SharedMailboxGrant['level'] = 'read';
  protected draft = {
    address: '',
    displayName: '',
    description: '',
    openAccess: false,
  };

  ngOnInit(): void {
    this.reload();
  }

  protected async reload(): Promise<void> {
    this.loading.set(true);
    this.error.set('');
    try {
      const [boxesRes, usersRes] = await Promise.all([
        this.api.listSharedMailboxes({
          search: this.query || undefined,
          limit: this.pageSize,
          offset: (this.page - 1) * this.pageSize,
        }),
        this.api.listUsers(),
      ]);
      this.boxes.set(boxesRes.shared_mailboxes ?? []);
      this.total.set(boxesRes.total);
      this.availableUsers.set((usersRes.users ?? []).map(u => u.address));
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.loading.set(false);
    }
  }

  protected search(value: string): void {
    this.query = value;
    this.page = 1;
    void this.reload();
  }

  protected goPage(page: number): void {
    this.page = page;
    void this.reload();
  }

  protected async create(): Promise<void> {
    this.busy.set(true);
    this.error.set('');
    try {
      await this.api.declareSharedMailbox({
        address: this.draft.address.trim(),
        display_name: this.draft.displayName.trim(),
        description: this.draft.description.trim(),
        open_access: this.draft.openAccess,
      });
      this.ok.set(`${this.draft.address.trim()} was declared as a shared mailbox.`);
      this.draft = { address: '', displayName: '', description: '', openAccess: false };
      this.creating.set(false);
      await this.reload();
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  protected openMembers(box: SharedMailbox): void {
    this.error.set('');
    this.memberAddresses = [];
    this.memberLevel = 'read';
    this.memberFor.set(this.memberFor() === box.address ? '' : box.address);
  }

  // mailboxDomain is the domain part of a shared mailbox address. Open access
  // is an audience of that domain, and "anyone" without the name is ambiguous
  // in a multi-domain organization.
  protected mailboxDomain(address: string): string {
    const at = address.lastIndexOf('@');
    return at < 0 ? address : address.slice(at + 1);
  }

  // confirmOwner is the confirmation an owner grant asks for: the mailbox and
  // the recipients are named in it, because owner is the level that sends as
  // the mailbox.
  private confirmOwner(mailbox: string, recipients: string[]): boolean {
    return confirm(
      `Grant owner of ${mailbox} to:\n${recipients.join('\n')}\n\n` +
        `An owner can read, manage folders and send mail as ${mailbox}. Continue?`,
    );
  }

  protected async addMember(box: SharedMailbox): Promise<void> {
    if (this.memberAddresses.length === 0) return;
    const level = this.memberLevel;
    if (level === 'owner' && !this.confirmOwner(box.address, this.memberAddresses)) {
      return;
    }
    this.busy.set(true);
    this.error.set('');
    this.ok.set('');
    try {
      // One refusal must not lose the grants that were accepted, so each
      // address is settled on its own and the page reports both halves.
      const results = await Promise.allSettled(
        this.memberAddresses.map(addr =>
          this.api.addSharedMailboxMember(box.address, addr, level)
        )
      );
      const accepted: string[] = [];
      const refused: string[] = [];
      results.forEach((r, i) => {
        if (r.status === 'fulfilled') accepted.push(this.memberAddresses[i]);
        else refused.push(this.memberAddresses[i]);
      });
      // The roster is reloaded either way: what the server holds, not what the
      // browser attempted, is what the page shows.
      await this.reload();
      this.memberFor.set('');
      this.memberAddresses = [];
      this.memberLevel = 'read';
      if (accepted.length > 0) {
        this.ok.set(
          `${accepted.join(', ')} can now reach ${box.address} as ${level}.` +
            (refused.length > 0 ? ` Refused: ${refused.join(', ')}.` : ''),
        );
      }
      if (refused.length > 0) {
        this.error.set(
          `The server refused the grant for ${refused.join(', ')}; the roster shows what was accepted.`,
        );
      }
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  // Changing a member's level re-grants, which the server treats as an upsert:
  // the grant row is updated in place, so the member is never removed and
  // re-added and keeps everything tied to that grant.
  protected async setMemberLevel(
    box: SharedMailbox,
    m: SharedMailboxGrant,
    level: SharedMailboxGrant['level'],
  ): Promise<void> {
    if (level === m.level) return;
    // Raising somebody to owner is the same act as granting it: the level that
    // sends as the mailbox is confirmed with the mailbox and the person named.
    // A cancelled confirmation leaves the selector showing the level the server
    // still holds, so the roster is re-read rather than left half-applied.
    if (level === 'owner' && !this.confirmOwner(box.address, [m.member_address])) {
      await this.reload();
      return;
    }
    this.busy.set(true);
    this.error.set('');
    this.ok.set('');
    try {
      await this.api.addSharedMailboxMember(box.address, m.member_address, level);
      this.ok.set(`${m.member_address} now has ${level} access to ${box.address}.`);
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      // Reload either way so the selector shows what the server actually holds
      // rather than the value the browser just tried to apply.
      await this.reload();
      this.busy.set(false);
    }
  }

  protected async removeMember(box: SharedMailbox, m: SharedMailboxGrant): Promise<void> {
    this.busy.set(true);
    this.error.set('');
    try {
      await this.api.removeSharedMailboxMember(box.address, m.member_address);
      await this.reload();
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  protected async undeclare(box: SharedMailbox): Promise<void> {
    if (
      !confirm(
        `Undeclare ${box.address}? It stops being a shared mailbox. Its mail is kept, but the ` +
          `address will no longer accept mail until it is declared again.`,
      )
    ) {
      return;
    }
    this.busy.set(true);
    this.error.set('');
    try {
      await this.api.undeclareSharedMailbox(box.address);
      this.ok.set(`${box.address} is no longer a shared mailbox.`);
      await this.reload();
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }
}
