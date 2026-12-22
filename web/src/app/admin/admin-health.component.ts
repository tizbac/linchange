import { ChangeDetectionStrategy, Component, OnDestroy, OnInit, inject, signal } from '@angular/core';
import { DatePipe } from '@angular/common';
import { HttpErrorResponse } from '@angular/common/http';
import { AdminApi } from '../core/admin/admin-api';
import { HealthStatus } from '../core/admin/admin.models';
import { AdminEmbeddingsStatus } from '../core/ai/ai.models';
import { errorMessage } from '../core/http-error';
import {
  AdminButton,
  Busy,
  Notice,
  PageEmpty,
  PageHeader,
  Panel,
  tableCellClass,
} from '../core/admin/ui';
import { AdminNavComponent } from '../core/admin/admin-nav.component';
import { AdminPageComponent } from '../core/admin/admin-page.component';

// The Health page: the address this installation presents to the internet,
// its reverse DNS entry, and the DNS blocklists that judge it.
//
// The report is not asked for per visit: a poller on the server runs a round
// at start and again on the configured interval, and this page shows the
// latest completed one. While the first round is still running the server
// answers 503, and the page comes back on its own every few seconds instead
// of showing an empty shell.
@Component({
  selector: 'app-admin-health',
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
  templateUrl: './admin-health.component.html',
})
export class AdminHealthComponent implements OnInit, OnDestroy {
  private readonly api = inject(AdminApi);

  protected readonly cell = tableCellClass;
  protected readonly loading = signal(true);
  protected readonly status = signal<HealthStatus | null>(null);
  protected readonly error = signal('');
  // The AI search index's state: it rides along on this page because it is
  // the installation's operations view, and the index is an installation's
  // facility — off, on, and the queue behind it.
  protected readonly embeddings = signal<AdminEmbeddingsStatus | null>(null);

  // retrying says the first round has not completed yet and the page is
  // coming back on its own; retries gives up after a few minutes so a broken
  // poller does not retry forever.
  protected readonly retrying = signal(false);
  private retryTimer?: ReturnType<typeof setInterval>;
  private retries = 0;
  private static readonly maxRetries = 60;

  ngOnInit(): void {
    void this.load();
    void this.loadEmbeddings();
  }

  ngOnDestroy(): void {
    this.stopRetry();
  }

  // loadEmbeddings reads the index's state. A failure leaves the panel at its
  // "could not be read" note: the health report beside it stands on its own.
  private async loadEmbeddings(): Promise<void> {
    try {
      this.embeddings.set(await this.api.embeddingsStatus());
    } catch {
      this.embeddings.set(null);
    }
  }

  protected async load(): Promise<void> {
    this.loading.set(true);
    this.error.set('');
    try {
      const res = await this.api.health();
      this.status.set(res);
      this.retrying.set(false);
      this.stopRetry();
    } catch (err) {
      if (err instanceof HttpErrorResponse && err.status === 503) {
        // The first round is still running. Come back rather than show an
        // empty page, and give up after a few minutes.
        if (this.retries >= AdminHealthComponent.maxRetries) {
          this.retrying.set(false);
          this.stopRetry();
          this.error.set(
            'The health check has not completed a round yet. The poller may be unable to reach the DNS; check the server log.',
          );
          return;
        }
        this.retries++;
        this.retrying.set(true);
        this.startRetry();
      } else {
        this.retrying.set(false);
        this.stopRetry();
        this.error.set(errorMessage(err));
      }
    } finally {
      this.loading.set(false);
    }
  }

  // intervalLabel turns the configured interval into the words the page shows.
  protected intervalLabel(status: HealthStatus | null): string {
    const seconds = status?.interval_seconds ?? 0;
    if (seconds <= 0) return 'on the server schedule';
    if (seconds % 60 === 0) {
      const minutes = seconds / 60;
      return `every ${minutes} minute${minutes === 1 ? '' : 's'}`;
    }
    return `every ${seconds} seconds`;
  }

  private startRetry(): void {
    if (this.retryTimer !== undefined) return;
    this.retryTimer = setInterval(() => void this.load(), 5000);
  }

  private stopRetry(): void {
    if (this.retryTimer !== undefined) {
      clearInterval(this.retryTimer);
      this.retryTimer = undefined;
    }
  }
}