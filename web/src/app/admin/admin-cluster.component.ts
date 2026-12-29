import { ChangeDetectionStrategy, Component, OnDestroy, OnInit, inject, signal } from '@angular/core';
import { DatePipe } from '@angular/common';
import { HttpClient } from '@angular/common/http';
import { errorMessage } from '../core/http-error';
import {
  AdminButton,
  Busy,
  Notice,
  PageEmpty,
  PageHeader,
  Panel,
} from '../core/admin/ui';
import { AdminNavComponent } from '../core/admin/admin-nav.component';
import { AdminPageComponent } from '../core/admin/admin-page.component';

// One expected cluster instance as the status endpoint reports it.
interface ClusterMember {
  id: string;
  url: string;
  online: boolean;
  last_event?: string;
}

interface ClusterStatus {
  enabled: boolean;
  node: string;
  members: ClusterMember[];
  events: { total: number; latest?: string };
}

// The Cluster page: whether this installation is one node of a cluster or
// stands alone, and — when clustered — every member it expects with a live
// reachability probe and the timestamp of that instance's most recent
// published event. An operator reads it to see which instances are up and
// which have gone quiet, without leaving the browser.
@Component({
  selector: 'app-admin-cluster',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [
    DatePipe,
    AdminButton,
    Busy,
    Notice,
    PageEmpty,
    PageHeader,
    Panel,
    AdminNavComponent,
    AdminPageComponent,
  ],
  template: `
    <admin-page>
      <admin-nav />
      <div class="space-y-6">
        <admin-page-header
          title="Cluster"
          hint="The instances that share this deployment's database and event bus.
            A single-node installation reports here as standalone; a clustered one
            lists each member, whether it answers right now, and how recently it
            last published an event."
        >
          <admin-button (pressed)="load()" [disabled]="loading()">Refresh</admin-button>
        </admin-page-header>

        <admin-notice [message]="error()" tone="error" />

        @if (loading() && !status()) {
          <admin-panel>
            <admin-busy [busy]="true" label="Reading the cluster status…" />
          </admin-panel>
        } @else if (status(); as s) {
          <admin-panel>
            <div class="space-y-1 text-sm">
              <p>
                <span class="font-medium">This instance:</span>
                <code class="ml-1 rounded bg-slate-100 px-1.5 py-0.5 text-xs">{{ s.node || '(single node)' }}</code>
              </p>
              <p class="text-slate-600">
                @if (s.enabled) {
                  Clustered with {{ s.members.length }} other instance{{ s.members.length === 1 ? '' : 's' }}.
                } @else {
                  Standalone — no other instances are configured.
                }
              </p>
              <p class="text-slate-600">
                Events on the bus: {{ s.events.total }}
                @if (s.events.latest; as latest) {
                  — latest {{ latest | date: 'medium' }}.
                }
              </p>
            </div>
          </admin-panel>

          @if (s.members.length) {
            <admin-panel>
              <table class="w-full text-left text-sm">
                <thead class="border-b border-slate-200 text-xs uppercase tracking-wide text-slate-500">
                  <tr>
                    <th class="py-2 pr-4">Instance</th>
                    <th class="py-2 pr-4">Address</th>
                    <th class="py-2 pr-4">Reachable</th>
                    <th class="py-2">Last event</th>
                  </tr>
                </thead>
                <tbody>
                  @for (m of s.members; track m.id) {
                    <tr class="border-b border-slate-100 last:border-0">
                      <td class="py-2 pr-4 font-medium">{{ m.id }}</td>
                      <td class="py-2 pr-4 break-all text-slate-600">{{ m.url }}</td>
                      <td class="py-2 pr-4">
                        @if (m.online) {
                          <span class="rounded-full bg-emerald-100 px-2 py-0.5 text-xs font-medium text-emerald-700">up</span>
                        } @else {
                          <span class="rounded-full bg-rose-100 px-2 py-0.5 text-xs font-medium text-rose-700">down</span>
                        }
                      </td>
                      <td class="py-2 text-slate-600">
                        @if (m.last_event; as last) {
                          {{ last | date: 'medium' }}
                        } @else {
                          —
                        }
                      </td>
                    </tr>
                  }
                </tbody>
              </table>
            </admin-panel>
          } @else {
            <admin-panel>
              <admin-empty text="No cluster members are configured." />
            </admin-panel>
          }
        }
      </div>
    </admin-page>
  `,
})
export class AdminClusterComponent implements OnInit, OnDestroy {
  private readonly http = inject(HttpClient);
  protected readonly loading = signal(true);
  protected readonly status = signal<ClusterStatus | null>(null);
  protected readonly error = signal('');
  private timer?: ReturnType<typeof setInterval>;

  ngOnInit(): void {
    this.load();
    // The probes are live, so the page refreshes on its own rather than only
    // on click — a member going down should show without a manual reload.
    this.timer = setInterval(() => this.load(), 10000);
  }

  ngOnDestroy(): void {
    if (this.timer) clearInterval(this.timer);
  }

  load(): void {
    this.http.get<ClusterStatus>('/api/v1/admin/cluster').subscribe({
      next: (s) => {
        this.status.set(s);
        this.loading.set(false);
        this.error.set('');
      },
      error: (err: unknown) => {
        this.loading.set(false);
        this.error.set(errorMessage(err));
      },
    });
  }
}
