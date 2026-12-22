import { Injectable } from '@angular/core';
import { AiSettings } from './ai.models';

// The personal endpoint lives in the browser and nowhere else. The key is
// typed once, stored here, and sent to the provider the browser names — it
// never reaches the linchange server, in any form. When the browser holds
// none — a fresh device, cleared storage, a key the user removed — get()
// answers null and the assistant asks for it again.
const STORAGE_KEY = 'linchange.ai.personal.v1';

@Injectable({ providedIn: 'root' })
export class PersonalAiService {
  // get returns the stored configuration, or null when there is none or the
  // stored one is incomplete. A corrupted entry is treated as absent rather
  // than surfacing an error over a feature that is optional by nature. The
  // key may be empty — a self-hosted endpoint on a private network answers
  // without one — but a stored entry without the field at all is incomplete.
  get(): AiSettings | null {
    try {
      const raw = localStorage.getItem(STORAGE_KEY);
      if (!raw) return null;
      const parsed = JSON.parse(raw) as Partial<AiSettings>;
      if (parsed.provider !== 'openai' && parsed.provider !== 'anthropic') return null;
      if (typeof parsed.apiKey !== 'string' || !parsed.model) return null;
      return {
        provider: parsed.provider,
        baseUrl: parsed.baseUrl ?? '',
        model: parsed.model,
        apiKey: parsed.apiKey,
      };
    } catch {
      return null;
    }
  }

  // set stores the configuration, replacing whatever was there.
  set(settings: AiSettings): void {
    localStorage.setItem(STORAGE_KEY, JSON.stringify(settings));
  }

  // clear removes the configuration: the assistant falls back to the
  // organization's endpoint, or asks for one again.
  clear(): void {
    localStorage.removeItem(STORAGE_KEY);
  }
}