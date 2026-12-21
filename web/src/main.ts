import { registerLocaleData } from '@angular/common';
import localeDe from '@angular/common/locales/de';
import localeIt from '@angular/common/locales/it';
import localePl from '@angular/common/locales/pl';
import { bootstrapApplication } from '@angular/platform-browser';
import { appConfig } from './app/app.config';
import { App } from './app/app';

// Angular's date pipe formats with the build's LOCALE_ID, but that locale's
// data is not registered by default: without this, every date shown through
// the pipe kept English month and day names in the Italian, German and Polish
// builds. The builds share one bundle, so registering all three is harmless;
// the active LOCALE_ID selects the one that is used.
registerLocaleData(localeIt);
registerLocaleData(localeDe);
registerLocaleData(localePl);

bootstrapApplication(App, appConfig)
  .catch((err) => console.error(err));
