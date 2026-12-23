import { ChangeDetectionStrategy, Component, OnInit, inject, signal } from '@angular/core';
import { ActivatedRoute, Router, RouterLink } from '@angular/router';
import { OrganizationApi, OrganizationGroup } from '../core/organization/organization-api';
import { Poll, PollRun, PollShare, PollsApi } from '../core/polls/polls-api';
import { errorMessage } from '../core/http-error';

@Component({
  selector: 'app-poll-detail',
  changeDetection: ChangeDetectionStrategy.OnPush,
  imports: [RouterLink],
  template: `
    <main class="mx-auto max-w-4xl px-4 py-8 sm:px-6">
      <header class="flex flex-wrap items-center justify-between gap-3">
        <div>
          <a routerLink="/apps/polls" class="text-sm font-medium text-brand-700 hover:underline" i18n="@@pollDetail.back">← Polls</a>
          <h1 class="mt-1 text-2xl font-semibold tracking-tight text-slate-900">
            {{ pageTitle() }}
          </h1>
        </div>
        @if (!isNew() && poll()?.accessLevel === 'owner') {
          <button type="button" (click)="deletePoll()" class="rounded-lg border border-rose-200 px-3 py-1.5 text-sm font-medium text-rose-600 hover:bg-rose-50" i18n="@@pollDetail.deletePoll">Delete poll</button>
        }
      </header>

      @if (error()) { <p class="mt-4 rounded-lg bg-rose-50 px-3 py-2 text-sm text-rose-700">{{ error() }}</p> }
      @if (note()) { <p class="mt-4 rounded-lg bg-emerald-50 px-3 py-2 text-sm text-emerald-700">{{ note() }}</p> }

      @if (loading()) {
        <p class="mt-4 text-sm text-slate-500" i18n="@@pollDetail.loading">Loading poll…</p>
      } @else if (isNew()) {
        <section class="mt-5 rounded-2xl border border-slate-200 bg-white p-5 shadow-sm">
          <label class="block text-sm font-medium text-slate-700">
            <span i18n="@@pollDetail.title">Title</span>
            <input type="text" [value]="title()" (input)="title.set($any($event.target).value)" placeholder="Poll title" i18n-placeholder="@@pollDetail.titlePlaceholder" class="mt-1 block w-full rounded-lg border border-slate-300 px-3 py-2 text-sm" />
          </label>
          <label class="mt-4 block text-sm font-medium text-slate-700">
            <span i18n="@@pollDetail.description">Description</span>
            <textarea rows="3" [value]="description()" (input)="description.set($any($event.target).value)" class="mt-1 block w-full rounded-lg border border-slate-300 px-3 py-2 text-sm"></textarea>
          </label>
          <div class="mt-4 flex flex-wrap gap-4 text-sm text-slate-700">
            <label class="flex items-center gap-2"><input type="checkbox" [checked]="anonymous()" (change)="anonymous.set($any($event.target).checked)" class="h-4 w-4 rounded border-slate-300 text-brand-600" /> <span i18n="@@pollDetail.anonymousVoting">Anonymous voting</span></label>
            <label class="flex items-center gap-2"><input type="checkbox" [checked]="allowMultiple()" (change)="allowMultiple.set($any($event.target).checked)" class="h-4 w-4 rounded border-slate-300 text-brand-600" /> <span i18n="@@pollDetail.allowMultiple">Allow multiple choices</span></label>
            @if (allowMultiple()) {
              <label class="flex items-center gap-2"><span i18n="@@pollDetail.maxChoices">Max choices</span> <input type="number" min="0" [value]="maxChoices()" (input)="maxChoices.set(+$any($event.target).value)" class="w-20 rounded-lg border border-slate-300 px-2 py-1 text-sm" /><span class="text-xs text-slate-400" i18n="@@pollDetail.unlimited">0 = unlimited</span></label>
            }
          </div>
          <p class="mt-2 text-xs text-slate-500">
            {{ anonymityNote() }}
          </p>
          <div class="mt-5 rounded-xl border border-slate-200 bg-slate-50 p-4">
            <h2 class="text-sm font-semibold text-slate-800" i18n="@@pollDetail.firstRun">First run</h2>
            <label class="mt-3 block text-xs font-medium text-slate-500">
              <span i18n="@@pollDetail.runTitle">Run title</span>
              <input type="text" [value]="newRunTitle()" (input)="newRunTitle.set($any($event.target).value)" placeholder="Week 1" i18n-placeholder="@@pollDetail.runTitlePlaceholder" class="mt-1 block w-full rounded-lg border border-slate-300 bg-white px-3 py-2 text-sm" />
            </label>
            <label class="mt-3 block text-xs font-medium text-slate-500">
              <span i18n="@@pollDetail.options">Options (one per line)</span>
              <textarea rows="4" [value]="newRunOptions()" (input)="newRunOptions.set($any($event.target).value)" class="mt-1 block w-full rounded-lg border border-slate-300 bg-white px-3 py-2 text-sm"></textarea>
            </label>
          </div>
          <button type="button" (click)="createPoll()" [disabled]="busy()" class="mt-5 rounded-lg bg-brand-600 px-4 py-2 text-sm font-semibold text-white hover:bg-brand-700 disabled:opacity-50">
            {{ createLabel() }}
          </button>
        </section>
      } @else if (poll(); as p) {
        <section class="mt-5 rounded-2xl border border-slate-200 bg-white p-5 shadow-sm">
          <div class="flex flex-wrap items-center gap-2">
            <span class="rounded-full bg-slate-100 px-2 py-0.5 text-xs font-medium text-slate-600">{{ modeLabel(p) }}</span>
            <span class="rounded-full bg-slate-100 px-2 py-0.5 text-xs font-medium text-slate-600">{{ choiceSummary(p) }}</span>
            <span class="text-xs text-slate-400" i18n="@@pollDetail.by">by {{ p.owner }}</span>
          </div>
          @if (p.description) { <p class="mt-3 whitespace-pre-wrap text-sm text-slate-600">{{ p.description }}</p> }

          @if (p.accessLevel === 'owner') {
            <details class="mt-4 rounded-xl border border-slate-200 bg-slate-50 p-3">
              <summary class="cursor-pointer text-sm font-medium text-slate-700" i18n="@@pollDetail.editSettings">Edit settings</summary>
              <label class="mt-3 block text-xs font-medium text-slate-500"><span i18n="@@pollDetail.title">Title</span>
                <input type="text" [value]="title()" (input)="title.set($any($event.target).value)" class="mt-1 block w-full rounded-lg border border-slate-300 bg-white px-3 py-2 text-sm" />
              </label>
              <label class="mt-3 block text-xs font-medium text-slate-500"><span i18n="@@pollDetail.description">Description</span>
                <textarea rows="2" [value]="description()" (input)="description.set($any($event.target).value)" class="mt-1 block w-full rounded-lg border border-slate-300 bg-white px-3 py-2 text-sm"></textarea>
              </label>
              <div class="mt-3 flex flex-wrap gap-4 text-sm text-slate-700">
                <label class="flex items-center gap-2"><input type="checkbox" [checked]="anonymous()" [disabled]="hasVotes()" (change)="anonymous.set($any($event.target).checked)" class="h-4 w-4 rounded border-slate-300 text-brand-600" /> <span i18n="@@pollDetail.anonymous">Anonymous</span></label>
                <label class="flex items-center gap-2"><input type="checkbox" [checked]="allowMultiple()" [disabled]="hasVotes()" (change)="allowMultiple.set($any($event.target).checked)" class="h-4 w-4 rounded border-slate-300 text-brand-600" /> <span i18n="@@pollDetail.multipleChoices">Multiple choices</span></label>
                @if (allowMultiple()) {
                  <label class="flex items-center gap-2"><span i18n="@@pollDetail.max">Max</span> <input type="number" min="0" [value]="maxChoices()" [disabled]="hasVotes()" (input)="maxChoices.set(+$any($event.target).value)" class="w-20 rounded-lg border border-slate-300 bg-white px-2 py-1 text-sm" /></label>
                }
              </div>
              <button type="button" (click)="savePoll()" [disabled]="busy()" class="mt-3 rounded-lg bg-brand-600 px-3 py-1.5 text-sm font-semibold text-white hover:bg-brand-700 disabled:opacity-50" i18n="@@pollDetail.saveSettings">Save settings</button>
            </details>
          }
        </section>

        <section class="mt-5 space-y-4">
          @for (run of p.runs; track run.id) {
            <article class="rounded-2xl border border-slate-200 bg-white p-5 shadow-sm" [attr.data-testid]="'poll-run-' + run.id">
              <div class="flex flex-wrap items-center justify-between gap-2">
                <h2 class="text-base font-semibold text-slate-900">{{ run.title }}</h2>
                <div class="flex items-center gap-2 text-xs text-slate-500">
                  <span>{{ voterCount(run.totalVotes) }}</span>
                  @if (p.accessLevel === 'owner') {
                    <button type="button" (click)="deleteRun(run)" class="text-xs font-medium text-rose-600 hover:underline" i18n="@@pollDetail.deleteRun">Delete run</button>
                  }
                </div>
              </div>

              @if (!run.voted) {
                <div class="mt-4 space-y-2">
                  @for (opt of run.options; track opt.id) {
                    <label class="flex items-center gap-2 rounded-lg border border-slate-200 px-3 py-2 text-sm text-slate-700 hover:bg-slate-50">
                      <input
                        [type]="p.allowMultiple ? 'checkbox' : 'radio'"
                        [name]="'run-' + run.id"
                        [checked]="isSelected(run.id, opt.id)"
                        (change)="toggleChoice(run, opt.id, $any($event.target).checked)"
                        class="h-4 w-4 border-slate-300 text-brand-600"
                      />
                      <span>{{ opt.label }}</span>
                    </label>
                  }
                  <button type="button" (click)="vote(run)" [disabled]="votingRun() === run.id || !isSelectedAny(run.id)" class="mt-3 rounded-lg bg-brand-600 px-4 py-2 text-sm font-semibold text-white hover:bg-brand-700 disabled:opacity-40">
                    {{ voteLabel(run.id) }}
                  </button>
                </div>
              } @else {
                <p class="mt-3 rounded-lg bg-slate-50 px-3 py-2 text-sm text-slate-600" [attr.data-testid]="'poll-voted-' + run.id">
                  @if (p.anonymous) {
                    <span i18n="@@pollDetail.alreadyVotedAnonymous">You have already voted in this run. Your choice was not stored and cannot be shown again.</span>
                  } @else {
                    <span i18n="@@pollDetail.alreadyVoted">You have already voted in this run.</span>
                    @if (run.myVotes && run.myVotes.length > 0) {
                      <span i18n="@@pollDetail.yourChoice">Your choice: {{ myVoteLabels(run) }}</span>
                    }
                  }
                </p>
              }

              <div class="mt-5 border-t border-slate-100 pt-4">
                <h3 class="text-xs font-semibold uppercase tracking-wide text-slate-400" i18n="@@pollDetail.results">Results</h3>
                <div class="mt-2 space-y-2">
                  @for (opt of run.options; track opt.id) {
                    <div>
                      <div class="flex items-center justify-between text-sm text-slate-700">
                        <span>{{ opt.label }}</span>
                        <span class="font-medium">{{ opt.votes }}</span>
                      </div>
                      <div class="mt-1 h-2 overflow-hidden rounded-full bg-slate-100">
                        <div class="h-full rounded-full bg-brand-500" [style.width.%]="barWidth(run, opt.votes)"></div>
                      </div>
                    </div>
                  }
                </div>
              </div>
            </article>
          }
        </section>

        @if (p.accessLevel === 'owner') {
          <section class="mt-5 rounded-2xl border border-slate-200 bg-white p-5 shadow-sm">
            <h2 class="text-base font-semibold text-slate-900" i18n="@@pollDetail.addRunTitle">Add a run</h2>
            <div class="mt-3 grid gap-3 sm:grid-cols-2">
              <label class="block text-xs font-medium text-slate-500"><span i18n="@@pollDetail.runTitle">Run title</span>
                <input type="text" [value]="newRunTitle()" (input)="newRunTitle.set($any($event.target).value)" placeholder="Week 2" i18n-placeholder="@@pollDetail.runTitlePlaceholder2" class="mt-1 block w-full rounded-lg border border-slate-300 px-3 py-2 text-sm" />
              </label>
              <label class="block text-xs font-medium text-slate-500 sm:col-span-2"><span i18n="@@pollDetail.options">Options (one per line)</span>
                <textarea rows="3" [value]="newRunOptions()" (input)="newRunOptions.set($any($event.target).value)" class="mt-1 block w-full rounded-lg border border-slate-300 px-3 py-2 text-sm"></textarea>
              </label>
            </div>
            <button type="button" (click)="addRun()" [disabled]="busy()" class="mt-3 rounded-lg border border-brand-300 px-3 py-1.5 text-sm font-semibold text-brand-700 hover:bg-brand-50 disabled:opacity-50" i18n="@@pollDetail.addRun">Add run</button>
          </section>

          <section class="mt-5 rounded-2xl border border-slate-200 bg-white p-5 shadow-sm">
            <h2 class="text-base font-semibold text-slate-900" i18n="@@pollDetail.sharing">Sharing</h2>
            <p class="mt-0.5 text-xs text-slate-500" i18n="@@pollDetail.sharingNote">Shared people and groups are notified and can vote and check results.</p>
            <div class="mt-3 flex flex-wrap items-end gap-2">
              <label class="block text-xs font-medium text-slate-500"><span i18n="@@pollDetail.shareWith">Share with</span>
                <select [value]="shareKind()" (change)="shareKind.set($any($event.target).value)" class="mt-1 block rounded-lg border border-slate-300 bg-white px-2 py-1.5 text-sm">
                  <option value="user" i18n="@@pollDetail.localUser">Local user</option>
                  <option value="group" i18n="@@pollDetail.organizationGroup">Organization group</option>
                </select>
              </label>
              @if (shareKind() === 'user') {
                <label class="block min-w-52 flex-1 text-xs font-medium text-slate-500"><span i18n="@@pollDetail.emailAddress">Email address</span>
                  <input type="email" [value]="shareAddress()" (input)="shareAddress.set($any($event.target).value)" placeholder="person@example.com" class="mt-1 block w-full rounded-lg border border-slate-300 px-2 py-1.5 text-sm" />
                </label>
              } @else {
                <label class="block min-w-52 flex-1 text-xs font-medium text-slate-500"><span i18n="@@pollDetail.group">Group</span>
                  <select [value]="shareGroupId()" (change)="shareGroupId.set(+$any($event.target).value)" class="mt-1 block w-full rounded-lg border border-slate-300 bg-white px-2 py-1.5 text-sm">
                    <option [value]="0" i18n="@@pollDetail.chooseGroup">Choose a group…</option>
                    @for (g of groups(); track g.id) { <option [value]="g.id">{{ g.name }}</option> }
                  </select>
                </label>
              }
              <button type="button" (click)="addShare()" [disabled]="shareBusy()" class="rounded-lg bg-brand-600 px-3 py-2 text-sm font-semibold text-white hover:bg-brand-700 disabled:opacity-50" i18n="@@pollDetail.share">Share</button>
            </div>
            <ul class="mt-3 divide-y divide-slate-100 rounded-xl border border-slate-200">
              @for (s of p.shares ?? []; track s.id) {
                <li class="flex items-center justify-between gap-3 px-3 py-2 text-sm">
                  <span class="min-w-0 truncate text-slate-700">{{ s.subjectKind === 'group' ? (s.groupName || 'Group') : s.address }}</span>
                  <button type="button" (click)="removeShare(s)" class="shrink-0 text-xs font-medium text-rose-600 hover:underline" i18n="@@pollDetail.remove">Remove</button>
                </li>
              }
              @if ((p.shares ?? []).length === 0) { <li class="px-3 py-2 text-xs text-slate-400" i18n="@@pollDetail.notShared">Not shared yet.</li> }
            </ul>
          </section>
        }
      }
    </main>
  `,
})
export class PollDetailComponent implements OnInit {
  private readonly route = inject(ActivatedRoute);
  private readonly router = inject(Router);
  private readonly api = inject(PollsApi);
  private readonly org = inject(OrganizationApi);

  protected readonly loading = signal(true);
  protected readonly busy = signal(false);
  protected readonly shareBusy = signal(false);
  protected readonly votingRun = signal(0);
  protected readonly error = signal('');
  protected readonly note = signal('');
  protected readonly isNew = signal(true);
  protected readonly poll = signal<Poll | null>(null);
  protected readonly title = signal('');
  protected readonly description = signal('');
  protected readonly anonymous = signal(false);
  protected readonly allowMultiple = signal(false);
  protected readonly maxChoices = signal(0);
  protected readonly newRunTitle = signal('');
  protected readonly newRunOptions = signal('');
  protected readonly selected = signal<Record<number, number[]>>({});
  protected readonly groups = signal<OrganizationGroup[]>([]);
  protected readonly shareKind = signal<'user' | 'group'>('user');
  protected readonly shareAddress = signal('');
  protected readonly shareGroupId = signal(0);

  private id = 0;

  async ngOnInit(): Promise<void> {
    const raw = this.route.snapshot.paramMap.get('id');
    this.id = raw ? Number(raw) : 0;
    this.isNew.set(!this.id);
    if (!this.isNew()) {
      await this.load();
    } else {
      this.newRunTitle.set('Run 1');
      this.loading.set(false);
    }
  }

  private async load(): Promise<void> {
    this.loading.set(true);
    this.error.set('');
    try {
      const p = await this.api.get(this.id);
      this.apply(p);
      if (p.accessLevel === 'owner') {
        try {
          this.groups.set((await this.org.groups()).groups ?? []);
        } catch {
          this.groups.set([]);
        }
      }
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.loading.set(false);
    }
  }

  private apply(p: Poll): void {
    this.poll.set(p);
    this.title.set(p.title);
    this.description.set(p.description);
    this.anonymous.set(p.anonymous);
    this.allowMultiple.set(p.allowMultiple);
    this.maxChoices.set(p.maxChoices);
  }

  protected pageTitle(): string {
    if (this.isNew()) return $localize`:@@pollDetail.newPoll:New poll`;
    return this.poll()?.title || $localize`:@@pollDetail.pollFallback:Poll`;
  }

  protected anonymityNote(): string {
    return this.anonymous()
      ? $localize`:@@pollDetail.anonymityNoteAnonymous:Only participation and option counters are stored; your choice is never linked to any voter.`
      : $localize`:@@pollDetail.anonymityNoteRegular:Choices are stored so each voter sees their own selection.`;
  }

  protected createLabel(): string {
    return this.busy()
      ? $localize`:@@pollDetail.creating:Creating…`
      : $localize`:@@pollDetail.createPoll:Create poll`;
  }

  protected modeLabel(p: Poll): string {
    return p.anonymous ? $localize`:@@polls.anonymous:Anonymous` : $localize`:@@polls.regular:Regular`;
  }

  protected choiceSummary(p: Poll): string {
    if (!p.allowMultiple) return $localize`:@@polls.singleChoice:Single choice`;
    if (p.maxChoices > 0) return $localize`:@@pollDetail.upToChoices:Up to ${p.maxChoices} choices`;
    return $localize`:@@polls.multipleChoice:Multiple choice`;
  }

  protected voterCount(n: number): string {
    return n === 1 ? $localize`:@@pollDetail.oneVoter:1 voter` : $localize`:@@pollDetail.nVoters:${n} voters`;
  }

  protected voteLabel(runID: number): string {
    return this.votingRun() === runID
      ? $localize`:@@pollDetail.voting:Voting…`
      : $localize`:@@pollDetail.vote:Vote`;
  }

  protected hasVotes(): boolean {
    return (this.poll()?.runs ?? []).some((r) => r.totalVotes > 0);
  }

  protected parseOptions(): string[] {
    return this.newRunOptions().split(/\r?\n/).map((s) => s.trim()).filter(Boolean);
  }

  protected async createPoll(): Promise<void> {
    if (this.busy()) return;
    this.busy.set(true);
    this.error.set('');
    try {
      const p = await this.api.create({
        title: this.title(),
        description: this.description(),
        anonymous: this.anonymous(),
        allowMultiple: this.allowMultiple(),
        maxChoices: this.allowMultiple() ? this.maxChoices() : 0,
        runs: [{ title: this.newRunTitle(), options: this.parseOptions() }],
      });
      this.id = p.id;
      this.isNew.set(false);
      await this.router.navigate(['/apps/polls', p.id], { replaceUrl: true });
      await this.load();
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  protected async savePoll(): Promise<void> {
    if (this.busy()) return;
    this.busy.set(true);
    this.error.set('');
    this.note.set('');
    try {
      const p = await this.api.update(this.id, {
        title: this.title(),
        description: this.description(),
        anonymous: this.anonymous(),
        allowMultiple: this.allowMultiple(),
        maxChoices: this.allowMultiple() ? this.maxChoices() : 0,
      });
      this.apply(p);
      this.note.set($localize`:@@pollDetail.savedSettings:Poll settings saved.`);
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  protected async deletePoll(): Promise<void> {
    if (!confirm($localize`:@@pollDetail.deleteConfirm:Delete this poll and all its runs and votes?`)) return;
    try {
      await this.api.delete(this.id);
      await this.router.navigateByUrl('/apps/polls');
    } catch (err) {
      this.error.set(errorMessage(err));
    }
  }

  protected async addRun(): Promise<void> {
    if (this.busy()) return;
    this.busy.set(true);
    this.error.set('');
    try {
      const p = await this.api.addRun(this.id, {
        title: this.newRunTitle(),
        options: this.parseOptions(),
      });
      this.apply(p);
      this.newRunTitle.set('');
      this.newRunOptions.set('');
      this.note.set($localize`:@@pollDetail.runAdded:Run added.`);
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.busy.set(false);
    }
  }

  protected async deleteRun(run: PollRun): Promise<void> {
    if (!confirm($localize`:@@pollDetail.deleteRunConfirm:Delete run "${run.title}" and its votes?`)) return;
    try {
      this.apply(await this.api.deleteRun(this.id, run.id));
    } catch (err) {
      this.error.set(errorMessage(err));
    }
  }

  protected isSelected(runID: number, optionID: number): boolean {
    return (this.selected()[runID] ?? []).includes(optionID);
  }

  protected isSelectedAny(runID: number): boolean {
    return (this.selected()[runID] ?? []).length > 0;
  }

  protected toggleChoice(run: PollRun, optionID: number, checked: boolean): void {
    const p = this.poll();
    if (!p) return;
    this.selected.update((all) => {
      const current = all[run.id] ?? [];
      let next: number[];
      if (!p.allowMultiple) {
        next = checked ? [optionID] : [];
      } else if (checked) {
        next = [...new Set([...current, optionID])];
        if (p.maxChoices > 0 && next.length > p.maxChoices) next = next.slice(0, p.maxChoices);
      } else {
        next = current.filter((id) => id !== optionID);
      }
      return { ...all, [run.id]: next };
    });
  }

  protected async vote(run: PollRun): Promise<void> {
    const choices = this.selected()[run.id] ?? [];
    if (choices.length === 0 || this.votingRun()) return;
    const p = this.poll();
    if (!p) return;
    this.votingRun.set(run.id);
    this.error.set('');
    this.note.set('');
    try {
      const updated = await this.api.vote(this.id, run.id, choices);
      this.apply(updated);
      this.selected.update((all) => ({ ...all, [run.id]: [] }));
      if (p.anonymous) {
        this.note.set($localize`:@@pollDetail.voteRecordedAnonymous:Your vote was recorded anonymously. Your choice is not stored and cannot be shown again.`);
      } else {
        this.note.set($localize`:@@pollDetail.voteRecorded:Vote recorded.`);
      }
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.votingRun.set(0);
    }
  }

  protected myVoteLabels(run: PollRun): string {
    const ids = run.myVotes ?? [];
    return run.options.filter((o) => ids.includes(o.id)).map((o) => o.label).join(', ');
  }

  protected barWidth(run: PollRun, votes: number): number {
    const max = Math.max(1, ...run.options.map((o) => o.votes));
    return Math.round((votes / max) * 100);
  }

  protected async addShare(): Promise<void> {
    if (this.shareBusy()) return;
    this.shareBusy.set(true);
    this.error.set('');
    try {
      const body: { subjectKind: 'user' | 'group'; address?: string; groupId?: number } = {
        subjectKind: this.shareKind(),
      };
      if (this.shareKind() === 'user') {
        if (!this.shareAddress().trim()) throw new Error($localize`:@@pollDetail.enterEmail:Enter an email address.`);
        body.address = this.shareAddress().trim();
      } else {
        if (!this.shareGroupId()) throw new Error($localize`:@@pollDetail.chooseGroupError:Choose a group.`);
        body.groupId = this.shareGroupId();
      }
      this.apply(await this.api.addShare(this.id, body));
      this.shareAddress.set('');
      this.shareGroupId.set(0);
      this.note.set($localize`:@@pollDetail.sharedNote:Poll shared and notifications sent.`);
    } catch (err) {
      this.error.set(errorMessage(err));
    } finally {
      this.shareBusy.set(false);
    }
  }

  protected async removeShare(s: PollShare): Promise<void> {
    try {
      this.apply(await this.api.removeShare(this.id, s.id));
    } catch (err) {
      this.error.set(errorMessage(err));
    }
  }
}
