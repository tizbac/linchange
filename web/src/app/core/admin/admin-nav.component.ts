import { ChangeDetectionStrategy, Component, computed, input, inject } from '@angular/core';
import { RouterLink, RouterLinkActive } from '@angular/router';
import { AuthService } from '../auth/auth.service';

interface Tab {
  label: string;
  path: string;
}

const TABS: Tab[] = [
  { label: $localize`:@@adminNav.domains:Domains`, path: '/admin/domains' },
  { label: $localize`:@@adminNav.organizations:Organizations`, path: '/admin/workgroups' },
  { label: $localize`:@@adminNav.themes:Themes`, path: '/admin/themes' },
  { label: $localize`:@@adminNav.users:Users`, path: '/admin/users' },
  { label: $localize`:@@adminNav.aliases:Aliases`, path: '/admin/aliases' },
  { label: $localize`:@@adminNav.sharedMailboxes:Shared mailboxes`, path: '/admin/shared-mailboxes' },
  { label: $localize`:@@adminNav.imports:Imports`, path: '/admin/imports' },
  { label: $localize`:@@adminNav.impersonation:Impersonation`, path: '/admin/impersonation' },
  { label: $localize`:@@adminNav.queue:Outbound queue`, path: '/admin/queue' },
  { label: $localize`:@@adminNav.health:Health`, path: '/admin/health' },
  { label: $localize`:@@adminNav.cluster:Cluster`, path: '/admin/cluster' },
  { label: $localize`:@@adminNav.audit:Audit log`, path: '/admin/audit' },
];

// The tabs that belong to the installation rather than to one organization.
// They are hidden (and guarded) for an organization administrator, whose scope
// is the users, aliases and shared mailboxes of its own domains.
const GLOBAL_ONLY = new Set([
  '/admin/domains',
  '/admin/workgroups',
  '/admin/themes',
  '/admin/imports',
  '/admin/impersonation',
  '/admin/queue',
  '/admin/health',
  '/admin/cluster',
  '/admin/audit',
]);

@Component({
  selector: 'admin-nav',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [RouterLink, RouterLinkActive],
  template: `
    <nav class="flex flex-wrap gap-1 border-b border-slate-200">
      @for (tab of visibleTabs(); track tab.path) {
        <a
          [routerLink]="tab.path"
          routerLinkActive="border-brand-600 text-brand-700"
          [routerLinkActiveOptions]="{ exact: true }"
          class="shrink-0 border-b-2 border-transparent px-4 py-2 text-sm font-medium text-slate-600 hover:text-brand-700 hover:border-brand-300 transition"
        >
          {{ tab.label }}
        </a>
      }
    </nav>
  `,
})
export class AdminNavComponent {
  private readonly auth = inject(AuthService);
  readonly tabs = input<Tab[]>(TABS);
  // A global administrator sees every tab; an organization administrator only
  // the pages its scope can answer for.
  protected readonly visibleTabs = computed(() =>
    this.tabs().filter((tab) => this.auth.isDomainAdmin() || !GLOBAL_ONLY.has(tab.path)),
  );
}