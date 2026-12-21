import { inject } from '@angular/core';
import { ActivatedRouteSnapshot, CanActivateFn, Router, RouterStateSnapshot } from '@angular/router';
import { AuthService } from './auth.service';

// requireAuth guards the signed-in routes, sending guests to the login page.
//
// Every guard awaits auth.bootstrap() before reading auth state: the router's
// initial navigation can reach a guard before a stored refresh token has been
// restored, which would otherwise read as "signed out" and bounce a returning
// visitor to the login page. The page the visitor wanted is kept, so a sign-in
// from a link (an application-password approval, say) comes back there.
//
// An account under a forced password change is sent to the change form instead
// of anywhere else. The mailbox and calendar APIs refuse it until the change,
// so loading a dashboard first would only show a page of failed requests. The
// target is kept in returnUrl, and the change form goes back there afterwards.
export const requireAuth: CanActivateFn = async (
  _route: ActivatedRouteSnapshot,
  state: RouterStateSnapshot,
) => {
  const auth = inject(AuthService);
  const router = inject(Router);
  await auth.bootstrap();
  if (!auth.isAuthenticated()) return router.parseUrl(`/login?returnUrl=${encodeURIComponent(state.url)}`);
  if (auth.mustChangePassword() && !state.url.startsWith('/change-password')) {
    return router.parseUrl(`/change-password?returnUrl=${encodeURIComponent(state.url)}`);
  }
  return true;
};

// onlyGuests keeps signed-in users off the login and second-factor pages.
export const onlyGuests: CanActivateFn = async () => {
  const auth = inject(AuthService);
  const router = inject(Router);
  await auth.bootstrap();
  return auth.isAuthenticated() ? router.parseUrl('/') : true;
};

// requireAdminArea guards the administration panel: it admits a global
// administrator and an organization administrator, who together are "may
// administer" in the client. The individual pages that are installation-wide
// carry requireGlobalAdmin as well.
export const requireAdminArea: CanActivateFn = async (
  _route: ActivatedRouteSnapshot,
  state: RouterStateSnapshot,
) => {
  const auth = inject(AuthService);
  const router = inject(Router);
  await auth.bootstrap();
  if (auth.mustChangePassword() && !state.url.startsWith('/change-password')) {
    return router.parseUrl(`/change-password?returnUrl=${encodeURIComponent(state.url)}`);
  }
  return auth.isAdmin() ? true : router.parseUrl('/dashboard');
};

// requireGlobalAdmin guards the pages that belong to the installation rather
// than to one organization: domains, organizations, themes, imports, the
// outbound queue, health and the audit log. An organization administrator is
// sent back to the dashboard rather than shown a page whose requests will fail.
export const requireGlobalAdmin: CanActivateFn = async (
  _route: ActivatedRouteSnapshot,
  state: RouterStateSnapshot,
) => {
  const auth = inject(AuthService);
  const router = inject(Router);
  await auth.bootstrap();
  if (auth.mustChangePassword() && !state.url.startsWith('/change-password')) {
    return router.parseUrl(`/change-password?returnUrl=${encodeURIComponent(state.url)}`);
  }
  return auth.isDomainAdmin() ? true : router.parseUrl('/dashboard');
};

// requireDomainAdmin is kept as the global-administration gate; it is the same
// check requireGlobalAdmin makes and remains the name pages already use.
export const requireDomainAdmin: CanActivateFn = async (
  _route: ActivatedRouteSnapshot,
  state: RouterStateSnapshot,
) => {
  const auth = inject(AuthService);
  const router = inject(Router);
  await auth.bootstrap();
  if (auth.mustChangePassword() && !state.url.startsWith('/change-password')) {
    return router.parseUrl(`/change-password?returnUrl=${encodeURIComponent(state.url)}`);
  }
  return auth.isDomainAdmin() ? true : router.parseUrl('/dashboard');
};
