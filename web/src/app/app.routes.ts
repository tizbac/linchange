import { Routes } from '@angular/router';
import { onlyGuests, requireAdminArea, requireAuth, requireGlobalAdmin } from './core/auth/auth.guard';
import { ChangePasswordComponent } from './change-password/change-password.component';
import { DashboardComponent } from './dashboard/dashboard.component';
import { ForgotPasswordComponent } from './forgot-password/forgot-password.component';
import { LoginComponent } from './login/login.component';
import { ResetPasswordComponent } from './reset-password/reset-password.component';
import { SecondFactorComponent } from './second-factor/second-factor.component';

// The pages a signed-out visitor can reach are imported eagerly, because they are
// the first thing anybody loads and they are small.
//
// Everything else is behind loadComponent, so each page arrives when it is
// navigated to. That is not only about the pages that are rarely visited: the
// composer and the signature editor both carry a rich-text engine, which is the
// largest dependency in the application, and a user who never writes a message
// should not pay for it in the first page they open.
export const routes: Routes = [
  {
    path: '',
    pathMatch: 'full',
    component: DashboardComponent,
    canActivate: [requireAuth],
    title: $localize`:@@title.dashboard:Dashboard`,
  },
  // The signed-in landing page has a name of its own: sign-in, the second
  // factor, and the admin guard all send the browser here, so the URL says
  // where the user is instead of pretending to be the site root.
  {
    path: 'dashboard',
    component: DashboardComponent,
    canActivate: [requireAuth],
    title: $localize`:@@title.dashboard:Dashboard`,
  },
  {
    path: 'apps',
    canActivate: [requireAuth],
    children: [
      {
        path: '',
        pathMatch: 'full',
        loadComponent: () => import('./apps/apps.component').then((m) => m.AppsComponent),
        title: $localize`:@@title.apps:Apps`,
      },
      {
        path: 'chat',
        loadComponent: () => import('./xmpp/chat.component').then((m) => m.XmppChatComponent),
        title: $localize`:@@title.chat:Chat`,
      },
      {
        path: 'forms',
        loadComponent: () => import('./forms/forms-list.component').then((m) => m.FormsListComponent),
        title: $localize`:@@title.forms:Forms`,
      },
      {
        path: 'forms/new',
        loadComponent: () => import('./forms/form-builder.component').then((m) => m.FormBuilderComponent),
        title: $localize`:@@title.newForm:New form`,
      },
      {
        path: 'forms/:id',
        loadComponent: () => import('./forms/form-builder.component').then((m) => m.FormBuilderComponent),
        title: $localize`:@@title.editForm:Edit form`,
      },
      {
        path: 'polls',
        loadComponent: () => import('./polls/polls-list.component').then((m) => m.PollsListComponent),
        title: $localize`:@@title.polls:Polls`,
      },
      {
        path: 'polls/new',
        loadComponent: () => import('./polls/poll-detail.component').then((m) => m.PollDetailComponent),
        title: $localize`:@@title.newPoll:New poll`,
      },
      {
        path: 'polls/:id',
        loadComponent: () => import('./polls/poll-detail.component').then((m) => m.PollDetailComponent),
        title: $localize`:@@title.poll:Poll`,
      },
      {
        path: 'gantt',
        loadComponent: () => import('./gantt/gantt-list.component').then((m) => m.GanttListComponent),
        title: $localize`:@@title.gantt:Gantt Charts`,
      },
      {
        path: 'gantt/file/:fileId',
        loadComponent: () => import('./gantt/gantt-editor.component').then((m) => m.GanttEditorComponent),
        title: $localize`:@@title.ganttChart:Gantt chart`,
      },
      {
        path: 'gantt/:id',
        loadComponent: () => import('./gantt/gantt-editor.component').then((m) => m.GanttEditorComponent),
        title: $localize`:@@title.ganttChart:Gantt chart`,
      },
      {
        path: 'craft/:app',
        loadComponent: () => import('./files/files.component').then((m) => m.FilesComponent),
        title: $localize`:@@title.craftEditor:Craft editor`,
      },
    ],
  },
  {
    path: 'notifications',
    canActivate: [requireAuth],
    loadComponent: () => import('./notifications/notifications.component').then((m) => m.NotificationsComponent),
    title: $localize`:@@title.notifications:Notifications`,
  },
  {
    path: 'about',
    canActivate: [requireAuth],
    loadComponent: () => import('./about/about.component').then((m) => m.AboutComponent),
    title: $localize`:@@title.about:About`,
  },
  // A public form link is intentionally unguarded: an external respondent
  // has no account and the capability token, captcha and per-IP limit are the
  // gate.
  {
    path: 'forms/:token',
    loadComponent: () => import('./forms/form-fill.component').then((m) => m.FormFillComponent),
    title: $localize`:@@title.form:Form`,
  },
  {
    path: 'mail',
    canActivate: [requireAuth],
    children: [
      {
        path: '',
        pathMatch: 'full',
        loadComponent: () => import('./mail/mail.component').then((m) => m.MailComponent),
        title: $localize`:@@title.mail:Mail`,
      },
      {
        path: 'compose',
        loadComponent: () => import('./mail/mail.compose.component').then((m) => m.MailComposeComponent),
        title: $localize`:@@title.compose:Compose`,
      },
      {
        path: 'rules',
        loadComponent: () => import('./mail/mail.rules.component').then((m) => m.MailRulesComponent),
        title: $localize`:@@title.rules:Rules`,
      },
      {
        path: 'signature',
        loadComponent: () => import('./settings/signature.component').then((m) => m.SignatureComponent),
        title: $localize`:@@title.signature:Signature`,
      },
      {
        path: 'import',
        children: [
          {
            path: '',
            loadComponent: () =>
              import('./settings/import-chooser.component').then((m) => m.ImportChooserComponent),
            title: $localize`:@@title.import:Import`,
          },
          {
            path: 'imap',
            loadComponent: () => import('./settings/import.component').then((m) => m.ImportComponent),
            title: $localize`:@@title.importImap:Import from IMAP`,
          },
          {
            path: 'pst',
            loadComponent: () =>
              import('./settings/pst-import.component').then((m) => m.PstImportComponent),
            title: $localize`:@@title.importPst:Import from PST`,
          },
        ],
      },
    ],
  },
  {
    path: 'calendar',
    canActivate: [requireAuth],
    loadComponent: () => import('./calendar/calendar.component').then((m) => m.CalendarComponent),
    title: $localize`:@@title.calendar:Calendar`,
  },
  {
    path: 'contacts',
    canActivate: [requireAuth],
    loadComponent: () => import('./contacts/contacts.component').then((m) => m.ContactsComponent),
    title: $localize`:@@title.contacts:Contacts`,
  },
  {
    path: 'files',
    canActivate: [requireAuth],
    loadComponent: () => import('./files/files.component').then((m) => m.FilesComponent),
    title: $localize`:@@title.files:Files`,
  },
  {
    path: 'meetings',
    canActivate: [requireAuth],
    loadComponent: () => import('./meetings/meetings.component').then((m) => m.MeetingsComponent),
    title: $localize`:@@title.meetings:Meetings`,
  },
  // The AI section: the stored conversations, generic and mail-tied alike,
  // and the fresh one on demand. The conversation itself is the composer's
  // drawer's, over the same service — one conversation, two rooms.
  {
    path: 'ai',
    canActivate: [requireAuth],
    children: [
      {
        path: '',
        loadComponent: () => import('./ai/ai-section.component').then((m) => m.AiSectionComponent),
        title: $localize`:@@title.ai:AI`,
      },
      {
        path: ':id',
        loadComponent: () => import('./ai/ai-section.component').then((m) => m.AiSectionComponent),
        title: $localize`:@@title.ai:AI`,
      },
    ],
  },
  {
    path: 'profile',
    canActivate: [requireAuth],
    loadComponent: () => import('./profile/profile.component').then((m) => m.ProfileComponent),
    title: $localize`:@@title.profile:Profile`,
  },
  {
    path: 'app-auth',
    canActivate: [requireAuth],
    loadComponent: () => import('./app-auth/app-auth.component').then((m) => m.AppAuthComponent),
    title: $localize`:@@title.appAuth:Allow a mail client`,
  },
  // The call itself is its own full-screen page, so the meeting details can
  // stay readable and the gallery has the whole viewport.
  {
    path: 'meetings/:uid/room',
    loadComponent: () =>
      import('./meetings/call-room.component').then((m) => m.CallRoomComponent),
    title: $localize`:@@title.room:Meeting room`,
  },
  // The room page is deliberately unguarded: an invitee answers from the link
  // in their invitation with no account here. The page works out which visitor
  // it has from the token in the query, and a signed-out visitor without one
  // is pointed at the login page from inside it.
  {
    path: 'meetings/:uid',
    loadComponent: () =>
      import('./meetings/meeting-room.component').then((m) => m.MeetingRoomComponent),
    title: $localize`:@@title.meeting:Meeting`,
  },
  // A forced password change lands here before any mailbox route. It is signed
  // in and guarded, but nothing else is available until the form is sent.
  {
    path: 'change-password',
    component: ChangePasswordComponent,
    canActivate: [requireAuth],
    title: $localize`:@@title.changePassword:Change password`,
  },
  {
    path: 'login',
    component: LoginComponent,
    canActivate: [onlyGuests],
    title: $localize`:@@title.login:Sign in`,
  },
  {
    path: 'second-factor',
    component: SecondFactorComponent,
    canActivate: [onlyGuests],
    title: $localize`:@@title.secondFactor:Two-factor authentication`,
  },
  {
    path: 'forgot-password',
    component: ForgotPasswordComponent,
    canActivate: [onlyGuests],
    title: $localize`:@@title.forgotPassword:Forgot password`,
  },
  {
    path: 'reset-password',
    component: ResetPasswordComponent,
    title: $localize`:@@title.resetPassword:Reset password`,
  },
  {
    path: 'admin',
    canActivate: [requireAdminArea],
    children: [
      { path: '', pathMatch: 'full', redirectTo: 'users' },
      {
        path: 'workgroups',
        canActivate: [requireGlobalAdmin],
        loadComponent: () => import('./admin/admin-workgroups.component').then((m) => m.AdminWorkgroupsComponent),
        title: $localize`:@@title.adminOrganizations:Organizations`,
      },
      {
        path: 'workgroups/:id',
        canActivate: [requireGlobalAdmin],
        loadComponent: () =>
          import('./admin/admin-workgroup-manage.component').then((m) => m.AdminWorkgroupManageComponent),
        title: $localize`:@@title.adminOrganization:Organization`,
      },
      {
        path: 'themes',
        canActivate: [requireGlobalAdmin],
        loadComponent: () => import('./admin/admin-themes.component').then((m) => m.AdminThemesComponent),
        title: $localize`:@@title.adminThemes:Themes`,
      },
      {
        path: 'domains',
        canActivate: [requireGlobalAdmin],
        loadComponent: () => import('./admin/admin-domains.component').then((m) => m.AdminDomainsComponent),
        title: $localize`:@@title.adminDomains:Domains`,
      },
      {
        path: 'users',
        loadComponent: () => import('./admin/admin-users.component').then((m) => m.AdminUsersComponent),
        title: $localize`:@@title.adminUsers:Users`,
      },
      {
        path: 'users/:address',
        loadComponent: () =>
          import('./admin/admin-user-edit.component').then((m) => m.AdminUserEditComponent),
        title: $localize`:@@title.adminUserEdit:Edit mailbox`,
      },
      {
        path: 'aliases',
        loadComponent: () => import('./admin/admin-aliases.component').then((m) => m.AdminAliasesComponent),
        title: $localize`:@@title.adminAliases:Aliases`,
      },
      {
        path: 'shared-mailboxes',
        loadComponent: () =>
          import('./admin/admin-shared-mailboxes.component').then((m) => m.AdminSharedMailboxesComponent),
        title: $localize`:@@title.adminSharedMailboxes:Shared mailboxes`,
      },
      {
        path: 'impersonation',
        canActivate: [requireGlobalAdmin],
        loadComponent: () =>
          import('./admin/admin-impersonation.component').then((m) => m.AdminImpersonationComponent),
        title: $localize`:@@title.adminImpersonation:Impersonation`,
      },
      {
        path: 'queue',
        canActivate: [requireGlobalAdmin],
        loadComponent: () => import('./admin/admin-queue.component').then((m) => m.AdminQueueComponent),
        title: $localize`:@@title.adminQueue:Outbound queue`,
      },
      {
        path: 'health',
        canActivate: [requireGlobalAdmin],
        loadComponent: () => import('./admin/admin-health.component').then((m) => m.AdminHealthComponent),
        title: $localize`:@@title.adminHealth:Health`,
      },
      {
        path: 'cluster',
        canActivate: [requireGlobalAdmin],
        loadComponent: () => import('./admin/admin-cluster.component').then((m) => m.AdminClusterComponent),
        title: $localize`:@@title.adminCluster:Cluster`,
      },
      {
        path: 'audit',
        canActivate: [requireGlobalAdmin],
        loadComponent: () => import('./admin/admin-audit.component').then((m) => m.AdminAuditComponent),
        title: $localize`:@@title.adminAudit:Audit log`,
      },
      {
        path: 'imports/pst',
        canActivate: [requireGlobalAdmin],
        loadComponent: () =>
          import('./admin/admin-pst-import.component').then((m) => m.AdminPstImportComponent),
        title: $localize`:@@title.adminPstImports:PST import`,
      },
      {
        path: 'imports',
        canActivate: [requireGlobalAdmin],
        loadComponent: () => import('./admin/admin-imports.component').then((m) => m.AdminImportsComponent),
        title: $localize`:@@title.adminImports:Imports`,
      },
      { path: '**', redirectTo: 'users' },
    ],
  },
  { path: '**', redirectTo: '' },
];
