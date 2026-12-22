import { Injectable, inject } from '@angular/core';
import { firstValueFrom } from 'rxjs';
import { HttpClient } from '@angular/common/http';
import { AuthService } from '../auth/auth.service';
import {
  AiChatDetail,
  AiChatEvent,
  AiChatSummary,
  AiLegResult,
  AiMessageView,
  OrgAiStatus,
  AiStoredToolCall,
} from './ai.models';

const API = '/api/v1';

// AiApi is the assistant's side of the linchange server: the status the
// composer asks before the first message, the stored chats and their messages,
// and the chat endpoint that streams one leg of a conversation back as
// server-sent events.
//
// The chat call is a raw fetch rather than an HttpClient request because the
// answer is a stream: the events have to reach the UI as they arrive, not
// when the whole answer does. The bearer token is attached by hand, the way
// the interceptor would, because fetch does not go through it.
@Injectable({ providedIn: 'root' })
export class AiApi {
  private readonly http = inject(HttpClient);
  private readonly auth = inject(AuthService);

  // status answers whether there is an assistant for the caller, and whether
  // AI search can run.
  status(): Promise<OrgAiStatus> {
    return firstValueFrom(this.http.get<OrgAiStatus>(`${API}/ai/status`));
  }

  // --- the stored chats ---

  listChats(contextMessageId?: number): Promise<{ chats: AiChatSummary[] }> {
    const suffix = contextMessageId ? `?context_message_id=${contextMessageId}` : '';
    return firstValueFrom(this.http.get<{ chats: AiChatSummary[] }>(`${API}/ai/chats${suffix}`));
  }

  createChat(req: {
    title?: string;
    context_message_id?: number;
    context_mailbox?: string;
  }): Promise<AiChatSummary> {
    return firstValueFrom(this.http.post<AiChatSummary>(`${API}/ai/chats`, req));
  }

  getChat(id: number): Promise<AiChatDetail> {
    return firstValueFrom(this.http.get<AiChatDetail>(`${API}/ai/chats/${id}`));
  }

  renameChat(id: number, title: string): Promise<void> {
    return firstValueFrom(
      this.http.patch<void>(`${API}/ai/chats/${id}`, { title }),
    ) as Promise<void>;
  }

  deleteChat(id: number): Promise<void> {
    return firstValueFrom(this.http.delete<void>(`${API}/ai/chats/${id}`)) as Promise<void>;
  }

  // appendMessage stores one turn the browser wrote. It is the personal
  // mode's way of keeping the conversation on the server: the browser runs
  // its own loop against its own key, and the turns — tool turns included —
  // still live in the user's chats here.
  appendMessage(
    chatId: number,
    msg: {
      role: 'user' | 'assistant' | 'tool';
      content?: string;
      thinking?: string;
      tool_calls?: AiStoredToolCall[];
      tool_call_id?: string;
      tool_name?: string;
    },
  ): Promise<{ id: number }> {
    return firstValueFrom(
      this.http.post<{ id: number }>(`${API}/ai/chats/${chatId}/messages`, msg),
    );
  }

  // updateMessage fills in one message's streaming state — the incremental
  // write the personal mode's answer uses, the same one the server's own
  // answers use.
  updateMessage(
    chatId: number,
    messageId: number,
    patch: { content?: string; thinking?: string; tool_calls?: AiStoredToolCall[] },
  ): Promise<void> {
    return firstValueFrom(
      this.http.patch<void>(`${API}/ai/chats/${chatId}/messages/${messageId}`, patch),
    ) as Promise<void>;
  }

  // --- one leg of the conversation ---

  // chatStream carries one leg and feeds every streamed event to onEvent as
  // it arrives. A leg is either the user's prompt or the tool results the
  // browser's session produced. It resolves when the stream ends — the done
  // or error event included — and rejects on a transport failure or a non-200
  // answer, whose body the server fills with the reason.
  async chatStream(
    req: { chat_id: number; prompt?: string; tool_results?: AiLegResult[] },
    onEvent: (ev: AiChatEvent) => void,
  ): Promise<void> {
    const token = this.auth.state()?.accessToken ?? '';
    const res = await fetch(`${API}/ai/chat`, {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
        Accept: 'text/event-stream',
        ...(token ? { Authorization: `Bearer ${token}` } : {}),
      },
      body: JSON.stringify(req),
    });
    if (!res.ok || !res.body) {
      throw new Error(await chatErrorMessage(res));
    }
    await readEventStream(res.body, onEvent);
  }
}

// chatErrorMessage pulls the server's own reason out of a failed answer, so
// the UI can show "your organization has not set up the AI assistant" rather
// than a status code.
async function chatErrorMessage(res: Response): Promise<string> {
  try {
    const body = (await res.json()) as { error?: string };
    if (body.error) return body.error;
  } catch {
    // The body was not JSON; the status line is all there is.
  }
  return `the assistant answered ${res.status}`;
}

// readEventStream reads a server-sent event stream from a fetch body and hands
// every complete event to onEvent. Events are separated by a blank line; the
// event type travels in the "event:" line and the payload in "data:".
export async function readEventStream(
  body: ReadableStream<Uint8Array>,
  onEvent: (ev: AiChatEvent) => void,
): Promise<void> {
  const reader = body.getReader();
  const decoder = new TextDecoder();
  let buf = '';
  for (;;) {
    const { done, value } = await reader.read();
    if (done) break;
    buf += decoder.decode(value, { stream: true });
    let cut: number;
    while ((cut = buf.indexOf('\n\n')) >= 0) {
      const block = buf.slice(0, cut);
      buf = buf.slice(cut + 2);
      const ev = parseEventBlock(block);
      if (ev) onEvent(ev);
    }
  }
  // Whatever is left after the last blank line is a fragment the provider
  // never finished; an unfinished event is not an event.
}

// parseEventBlock turns one SSE block into an event, or null when the block
// carries neither a type nor a payload.
export function parseEventBlock(block: string): AiChatEvent | null {
  let type = '';
  let data = '';
  for (const line of block.split('\n')) {
    if (line.startsWith('event: ')) type = line.slice(7).trim();
    else if (line.startsWith('data: ')) data = line.slice(6);
  }
  if (!type && !data) return null;
  let payload: Record<string, unknown> = {};
  if (data) {
    try {
      payload = JSON.parse(data) as Record<string, unknown>;
    } catch {
      // An event the stream could not decode is skipped rather than fatal.
      return null;
    }
  }
  const ev: AiChatEvent = { type: (type || 'delta') as AiChatEvent['type'] };
  if (typeof payload['text'] === 'string') ev.text = payload['text'];
  if (typeof payload['id'] === 'string') ev.id = payload['id'];
  if (typeof payload['name'] === 'string') ev.name = payload['name'];
  if (typeof payload['arguments'] === 'string') ev.arguments = payload['arguments'];
  if (typeof payload['tool_calls'] === 'number') ev.tool_calls = payload['tool_calls'];
  if (typeof payload['message'] === 'string') ev.message = payload['message'];
  return ev;
}

// AiMessageView is re-exported for components that render a chat's turns.
export type { AiMessageView };