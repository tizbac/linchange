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

// requireDomainAdmin guards the admin panel so only a domain admin can reach it.
// A user who is merely a normal mailbox owner or who has an expired session is
// sent back to the dashboard, where the link is hidden. The forced password
// change comes first, because administration is no more available than the
// mailbox while it is pending.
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
