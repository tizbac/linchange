import { Injectable } from '@angular/core';
import { AiSettings } from './ai.models';

// The personal endpoint lives in the browser and nowhere else as a setting.
// The key is typed once and stored here, and travels with each completion to
// the server's forward, which uses it for that request alone — it is never
// stored, logged, or sent anywhere but the endpoint it belongs to. When the
// browser holds none — a fresh device, cleared storage, a key the user
// removed — get() answers null and the assistant asks for it again.
const STORAGE_KEY = 'linchange.ai.personal.v1';

// isInsecureEndpoint reports whether a configured endpoint would carry the
// conversation in the clear to somewhere beyond the local network: plain HTTP
// to an address that is not in the IANA private ranges and not this machine.
// The local set is the private ranges — 10/8, 172.16/12, 192.168/16, and
// their IPv6 counterpart fc00::/7 — plus the loopback block and localhost.
// Nagging about a server on the user's own network would nag about the
// feature's main use; an https address, or no address at all (the provider's
// default), is never this. A name the address cannot be placed by warns: it
// may point anywhere.
export function isInsecureEndpoint(url: string): boolean {
  const trimmed = (url || '').trim().toLowerCase();
  if (!trimmed.startsWith('http://')) return false;
  let rest = trimmed.slice('http://'.length);
  // Credentials, if anyone puts them here, end before the host.
  const at = rest.lastIndexOf('@');
  if (at >= 0) rest = rest.slice(at + 1);
  // host[:port][/path]; IPv6 hosts travel in brackets.
  let host: string;
  let ipv6 = false;
  if (rest.startsWith('[')) {
    const end = rest.indexOf(']');
    host = end < 0 ? '' : rest.slice(1, end);
    ipv6 = true;
  } else {
    host = rest.split(/[/:?#]/)[0];
  }
  if (host === 'localhost' || host.endsWith('.localhost')) return false;
  if (ipv6) {
    // The loopback address, and the unique-local range fc00::/7.
    if (host === '::1') return false;
    return !/^f[cd]/.test(host);
  }
  const m = host.match(/^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/);
  if (!m) return true; // a name, not an address: it may point anywhere
  const a = Number(m[1]);
  const b = Number(m[2]);
  if (a === 127) return false; // the loopback block
  if (a === 10) return false; // private
  if (a === 172 && b >= 16 && b <= 31) return false; // private
  if (a === 192 && b === 168) return false; // private
  return true;
}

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