import { Injectable, inject, signal } from '@angular/core';
import { AiApi } from './ai-api';
import { PersonalAiService, isInsecureEndpoint } from './personal-ai.service';
import { ClientTools } from './client-tools';
import {
  AiAuthError,
  DirectMessage,
  StreamEvent,
  runPersonalTurn,
} from './direct-provider';
import { AiChatEvent, AiLegResult, AiSettings, OrgAiStatus } from './ai.models';
import { MailApi } from '../mail/mail-api';
import { AuthService } from '../auth/auth.service';
import { errorMessage } from '../http-error';

// One tool call as the chat shows it: the name and arguments as they streamed,
// the result once the user's session answered.
export interface ChatToolCall {
  id: string;
  name: string;
  arguments: string;
  result?: string;
  running: boolean;
}

// One chat turn. A user turn is plain text; an assistant turn accumulates its
// answer, its reasoning and its tool calls while it streams.
export interface ChatTurn {
  role: 'user' | 'assistant';
  text: string;
  thinking: string;
  toolCalls: ChatToolCall[];
  streaming: boolean;
}

// The tie a chat can carry: the message the composer was opened from. The
// server holds it on the chat row and reads it into the system prompt; the
// personal mode fetches the message itself and renders it.
export interface ChatTie {
  contextMessageId?: number;
  contextMailbox?: string;
}

// AiChatService holds the conversation the user is having: which chat is
// open, its turns, and the loop that carries one exchange to its end.
//
// Both modes run their tools here, in the browser, against the signed-in
// user's own session — the organization's mode streams legs from the server
// and answers its tool calls with the next leg's input; the personal mode
// runs the whole loop against the caller's own endpoint. The conversations
// both live in the user's stored chats: the server's rows are the history,
// and the personal mode writes its turns through the same chat endpoints.
@Injectable({ providedIn: 'root' })
export class AiChatService {
  private readonly aiApi = inject(AiApi);
  private readonly personalAi = inject(PersonalAiService);
  private readonly tools = inject(ClientTools);
  private readonly mailApi = inject(MailApi);
  private readonly auth = inject(AuthService);

  // The endpoint in use: the caller's own when the browser holds one — it
  // takes precedence, and its completions travel through the server's
  // forward, which stores neither the settings nor the key — the organization's
  // assistant when it configured one, or none.
  readonly mode = signal<'loading' | 'personal' | 'org' | 'none'>('loading');
  readonly status = signal<OrgAiStatus | null>(null);
  // Whether the endpoint in use would carry the conversation in the clear
  // beyond the local network: the banner the panel shows when it would.
  readonly personalInsecure = signal(false);
  readonly turns = signal<ChatTurn[]>([]);
  readonly busy = signal(false);
  readonly error = signal('');
  readonly chatId = signal<number | null>(null);
  readonly chatTitle = signal('');

  // The tie of the conversation being held, kept so a chat created mid-
  // conversation carries it.
  private tie: ChatTie = {};
  // The tied message, rendered for the personal system prompt.
  private contextText = '';
  private contextLoaded = false;

  // --- opening a conversation ---------------------------------------------------

  // open prepares the panel: it resolves the endpoint (personal key first),
  // and — when the tie names a message — reopens the chat that is already
  // tied to it, so the composer does not start a second conversation for the
  // same mail. The chat itself is created at the first message, so opening
  // the panel never leaves an empty chat behind.
  async open(tie: ChatTie = {}): Promise<void> {
    this.tie = tie;
    this.contextText = '';
    this.contextLoaded = false;
    this.error.set('');
    await this.resolveEndpoint();
    if (this.mode() === 'personal' || this.mode() === 'org') {
      if (tie.contextMessageId) {
        try {
          const { chats } = await this.aiApi.listChats(tie.contextMessageId);
          const existing = chats?.[0];
          if (existing) {
            await this.loadChat(existing.id);
            return;
          }
        } catch {
          // The list is a convenience: a failure leaves the conversation to
          // be started fresh at the first message.
        }
      }
    }
    this.chatId.set(null);
    this.turns.set([]);
    this.chatTitle.set('');
  }

  // openChat loads a stored chat by id — the /ai section's way in.
  async openChat(id: number): Promise<void> {
    await this.resolveEndpoint();
    await this.loadChat(id);
  }

  // newConversation clears the panel for a fresh chat: the same tie when one
  // is given, none otherwise.
  async newConversation(tie: ChatTie = {}): Promise<void> {
    await this.open(tie);
  }

  private async loadChat(id: number): Promise<void> {
    const detail = await this.aiApi.getChat(id);
    this.chatId.set(id);
    this.chatTitle.set(detail.chat?.title ?? '');
    this.tie = {
      contextMessageId: detail.chat?.context_message_id || undefined,
      contextMailbox: detail.chat?.context_mailbox || undefined,
    };
    this.contextText = '';
    this.contextLoaded = false;
    this.error.set('');
    this.turns.set(
      (detail.messages ?? []).map((m) => ({
        role: m.role === 'user' ? ('user' as const) : ('assistant' as const),
        text: m.content ?? '',
        thinking: m.thinking ?? '',
        toolCalls: (m.tool_calls ?? []).map((c) => ({
          id: c.id,
          name: c.name,
          arguments: c.arguments,
          result: c.result,
          running: false,
        })),
        streaming: false,
      })),
    );
  }

  // resolveEndpoint works out which assistant answers: the browser's own key
  // when it holds one, the organization's configuration otherwise. The
  // personal endpoint takes precedence and is checked first: a browser that
  // holds a key never asks the server about the assistant.
  private async resolveEndpoint(): Promise<void> {
    const saved = this.personalAi.get();
    if (saved) {
      this.mode.set('personal');
      this.personalInsecure.set(isInsecureEndpoint(saved.baseUrl ?? ''));
      return;
    }
    this.personalInsecure.set(false);
    try {
      const status = await this.aiApi.status();
      this.status.set(status);
      this.mode.set(status.configured ? 'org' : 'none');
    } catch (err) {
      this.error.set(errorMessage(err));
      this.mode.set('none');
    }
  }

  // resolve re-works out the endpoint: after the caller saves or removes the
  // browser's own key, the assistant in use may have changed.
  async resolve(): Promise<void> {
    await this.resolveEndpoint();
  }

  // --- one exchange ----------------------------------------------------------------

  // send carries one user message to its end: the answer streams in, the tool
  // calls run here, and the loop continues until the model answers without
  // them or the bound is reached.
  async send(prompt: string): Promise<void> {
    const text = prompt.trim();
    if (!text || this.busy()) return;
    const mode = this.mode();
    if (mode === 'none' || mode === 'loading') return;
    this.error.set('');
    this.busy.set(true);
    try {
      await this.ensureChat();
      if (mode === 'personal') {
        await this.sendPersonal(text);
      } else {
        await this.sendOrg(text);
      }
    } catch (err) {
      if (err instanceof AiAuthError) {
        // The provider rejected the key: forget it and ask again. A missing
        // or rejected personal key is re-entered, never worked around.
        this.personalAi.clear();
        this.mode.set('none');
      }
      this.error.set(err instanceof Error ? err.message : String(err));
    } finally {
      this.busy.set(false);
      this.turns.update((ts) =>
        ts.map((turn, i) => (i === ts.length - 1 ? { ...turn, streaming: false } : turn)),
      );
    }
  }

  // ensureChat creates the chat at the first message, with the tie it carries.
  private async ensureChat(): Promise<void> {
    if (this.chatId() !== null) return;
    const chat = await this.aiApi.createChat({
      ...(this.tie.contextMessageId ? { context_message_id: this.tie.contextMessageId } : {}),
      ...(this.tie.contextMailbox ? { context_mailbox: this.tie.contextMailbox } : {}),
    });
    this.chatId.set(chat.id);
    this.chatTitle.set(chat.title ?? '');
  }

  // sendOrg carries the legs: the prompt goes as one, the tool calls the
  // stream asks for run here, and their results come back as the next leg's
  // input. The server stores every turn; the browser only mirrors the stream.
  private async sendOrg(prompt: string): Promise<void> {
    const chatId = this.chatId()!;
    this.appendUser(prompt);
    let results: AiLegResult[] | undefined;
    for (let leg = 0; ; leg++) {
      const calls: Array<{ id: string; name: string; arguments: string }> = [];
      this.appendAssistant();
      await this.aiApi.chatStream(
        leg === 0 ? { chat_id: chatId, prompt } : { chat_id: chatId, tool_results: results },
        (ev) => {
          if (ev.type === 'tool_call' && ev.name) {
            calls.push({ id: ev.id ?? '', name: ev.name, arguments: ev.arguments ?? '' });
          }
          this.applyEvent(ev);
        },
      );
      if (calls.length === 0) return;
      // The browser runs the calls against the user's own session and posts
      // the results as the next leg.
      const answered: AiLegResult[] = [];
      for (const call of calls) {
        let content: string;
        try {
          const args = call.arguments.trim()
            ? (JSON.parse(call.arguments) as Record<string, unknown>)
            : {};
          content = await this.tools.run(call.name, args, this.tie.contextMailbox);
        } catch (err) {
          // A failed call is answered to the model as an error string: it can
          // retry or explain, and one bad call must not end the answer.
          content = 'error: ' + (err instanceof Error ? err.message : String(err));
        }
        this.foldResult(call.id, call.name, content);
        answered.push({ call_id: call.id, name: call.name, content });
      }
      results = answered;
    }
  }

  // sendPersonal runs the whole loop here, against the caller's own endpoint,
  // and writes the turns into the stored chat as they happen: the same rows
  // the organization's mode fills, so both conversations are resumable.
  private async sendPersonal(prompt: string): Promise<void> {
    const settings = this.personalAi.get();
    if (!settings) throw new AiAuthError('the API key is missing — enter it again');
    const chatId = this.chatId()!;
    const system = await this.buildPersonalSystem();
    const history = await this.personalHistory(chatId);

    this.appendUser(prompt);
    await this.safeAppend(chatId, { role: 'user', content: prompt });

    // The answer being streamed lives in one stored row: opened empty at the
    // round that asks for it, filled in place as the round ends. The rows are
    // the conversation — the next continuation reads them back.
    let pendingId: number | null = null;
    let pendingText = '';
    let pendingThinking = '';
    let pendingCalls: Array<{ id: string; name: string; arguments: string }> = [];
    // The row being opened, so the final flush can wait for it: a run that
    // ends while its last row is still being opened must not leave the answer
    // without a row to live in.
    let opening: Promise<void> = Promise.resolve();
    const flushPending = async (): Promise<void> => {
      if (pendingId === null) return;
      const id = pendingId;
      pendingId = null;
      await this.safeUpdate(chatId, id, {
        content: pendingText,
        thinking: pendingThinking,
        tool_calls: pendingCalls,
      });
      pendingText = '';
      pendingThinking = '';
      pendingCalls = [];
    };

    try {
      await runPersonalTurn(
        settings,
        system,
        history,
        prompt,
        this.tools,
        async (ev) => {
        switch (ev.type) {
          case 'leg': {
            // A new provider round: the round before it is complete and its
            // row is filled; this one opens its own. The panel's turn opens
            // first and without yielding: the next round's deltas are emitted
            // while this handler runs, and one that lands after a yield would
            // fold into the turn before it.
            this.appendAssistant();
            opening = (async () => {
              await flushPending();
              try {
                const row = await this.aiApi.appendMessage(chatId, { role: 'assistant' });
                pendingId = row?.id ?? null;
              } catch {
                pendingId = null;
              }
            })();
            return;
          }
          case 'tool_call':
            this.applyEvent(ev);
            if (ev.name) {
              pendingCalls.push({ id: ev.id ?? '', name: ev.name, arguments: ev.arguments ?? '' });
            }
            return;
          case 'tool_result':
            this.foldResult(ev.id ?? '', ev.name ?? '', ev.result ?? '');
            await this.safeAppend(chatId, {
              role: 'tool',
              content: ev.result ?? '',
              tool_call_id: ev.id,
              tool_name: ev.name,
            });
            return;
          case 'delta':
            this.applyEvent(ev);
            pendingText += ev.text ?? '';
            return;
          case 'thinking':
            this.applyEvent(ev);
            pendingThinking += ev.text ?? '';
            return;
        }
        },
        this.auth.state()?.accessToken ?? '',
      );
    } finally {
      // Whatever the run reached — the answer, or the half of it — is stored.
      // The last row is opened before the flush runs, so the answer always
      // has the row it was streamed into.
      await opening;
      await flushPending();
    }
  }

  // safeAppend stores one turn and never throws into the loop: a conversation
  // the server cannot store is still a conversation the user is having.
  private async safeAppend(
    chatId: number,
    msg: {
      role: 'user' | 'assistant' | 'tool';
      content?: string;
      tool_calls?: Array<{ id: string; name: string; arguments: string }>;
      tool_call_id?: string;
      tool_name?: string;
    },
  ): Promise<void> {
    try {
      await this.aiApi.appendMessage(chatId, msg);
    } catch {
      // The panel keeps the turn; the stored chat simply misses it.
    }
  }

  // safeUpdate fills in one stored turn, the incremental write the streaming
  // answer uses, and never throws into the loop.
  private async safeUpdate(
    chatId: number,
    messageId: number,
    patch: { content?: string; thinking?: string; tool_calls?: Array<{ id: string; name: string; arguments: string }> },
  ): Promise<void> {
    try {
      await this.aiApi.updateMessage(chatId, messageId, patch);
    } catch {
      // The panel keeps the answer; the stored row simply misses it.
    }
  }

  // personalHistory is the stored conversation in the shape the direct loop
  // reads. The view folds the tool rows into the calls that asked for them;
  // the loop needs them as they were stored: the assistant's calls, then the
  // answers beside them, in order.
  private async personalHistory(chatId: number): Promise<DirectMessage[]> {
    try {
      const detail = await this.aiApi.getChat(chatId);
      const out: DirectMessage[] = [];
      for (const m of detail.messages ?? []) {
        if (m.role === 'user') {
          out.push({ role: 'user', content: m.content ?? '' });
          continue;
        }
        out.push({
          role: 'assistant',
          content: m.content ?? '',
          toolCalls: (m.tool_calls ?? []).map((c) => ({
            id: c.id,
            name: c.name,
            arguments: c.arguments,
          })),
        });
        for (const c of m.tool_calls ?? []) {
          if (c.result) {
            out.push({
              role: 'tool',
              content: c.result,
              toolCallId: c.id,
              toolName: c.name,
            });
          }
        }
      }
      return out;
    } catch {
      return [];
    }
  }

  // buildPersonalSystem renders the system prompt the browser sends with the
  // personal endpoint: the role, the mailbox, and — when the conversation is
  // tied to a message — that message, fetched here because the server is not
  // in the loop.
  private async buildPersonalSystem(): Promise<string> {
    const owner = this.tie.contextMailbox || this.auth.user();
    let system =
      'You are the mail assistant inside linchange, a mail server. ' +
      'You help the signed-in user with their mail: answering questions about it, ' +
      'finding messages, and summarizing or drafting around them. You can also ' +
      'look at, search and change their calendar events and address books.\n\n' +
      `Today is ${new Date().toISOString().slice(0, 10)}. The mailbox you are helping is ${owner}.\n` +
      'Use the tools to search and read mail, and to list, read, create or update ' +
      'calendar events and contacts; never invent a message, an event, a contact, ' +
      'an id or a content you have not seen through a tool. Answer in the user\'s ' +
      'language. Keep answers concise unless the user asks for detail.';
    const contextId = this.tie.contextMessageId;
    if (contextId && !this.contextLoaded) {
      this.contextLoaded = true;
      try {
        const detail = await this.mailApi.get(contextId, this.tie.contextMailbox);
        this.contextText = renderContext(detail);
      } catch {
        // A context that cannot be read leaves the prompt without it: the
        // tools can still find the message.
        this.contextText = '';
      }
    }
    if (this.contextText) {
      system +=
        '\n\nThe user is composing around this message, which is your default topic:\n\n' +
        this.contextText;
    }
    return system;
  }

  // --- the panel's turns -----------------------------------------------------------

  private appendUser(text: string): void {
    this.turns.update((ts) => [
      ...ts,
      { role: 'user', text, thinking: '', toolCalls: [], streaming: false },
    ]);
  }

  private appendAssistant(): void {
    this.turns.update((ts) => [
      ...ts,
      { role: 'assistant', text: '', thinking: '', toolCalls: [], streaming: true },
    ]);
  }

  // applyEvent folds one streamed event into the assistant turn being written.
  private applyEvent(ev: AiChatEvent): void {
    this.turns.update((ts) => {
      const next = [...ts];
      const last = next[next.length - 1];
      if (!last || last.role !== 'assistant') return ts;
      switch (ev.type) {
        case 'delta':
          next[next.length - 1] = { ...last, text: last.text + (ev.text ?? '') };
          break;
        case 'thinking':
          next[next.length - 1] = { ...last, thinking: last.thinking + (ev.text ?? '') };
          break;
        case 'tool_call':
          next[next.length - 1] = {
            ...last,
            toolCalls: [
              ...last.toolCalls,
              { id: ev.id ?? '', name: ev.name ?? '', arguments: ev.arguments ?? '', running: true },
            ],
          };
          break;
        case 'error':
          this.error.set(ev.message ?? 'the assistant failed');
          break;
      }
      return next;
    });
  }

  // foldResult writes one tool's answer into the call that asked for it, by
  // the id the stream carried.
  private foldResult(id: string, name: string, result: string): void {
    this.turns.update((ts) => {
      const next = [...ts];
      for (let t = next.length - 1; t >= 0; t--) {
        const turn = next[t];
        if (turn.role !== 'assistant') continue;
        const calls = [...turn.toolCalls];
        let folded = false;
        for (let i = calls.length - 1; i >= 0; i--) {
          if (calls[i].running && (calls[i].id === id || (!id && calls[i].name === name))) {
            calls[i] = { ...calls[i], result, running: false };
            folded = true;
            break;
          }
        }
        if (folded) {
          next[t] = { ...turn, toolCalls: calls };
          return next;
        }
      }
      return ts;
    });
  }
}

// renderContext renders the tied message for the personal system prompt: the
// headers the model needs and the plain-text body, bounded so a very long
// message cannot crowd out the conversation.
function renderContext(d: {
  id: number;
  date: string;
  from?: Array<{ name?: string; address: string }>;
  to?: Array<{ name?: string; address: string }>;
  cc?: Array<{ name?: string; address: string }>;
  subject?: string;
  attachments?: Array<{ filename: string }>;
  text_body?: string;
}): string {
  const lines = [`Message ${d.id}`, `Date: ${d.date}`];
  const list = (addrs?: Array<{ name?: string; address: string }>) =>
    (addrs ?? [])
      .map((a) => ((a.name ?? '').trim() ? `${a.name} <${a.address}>` : a.address))
      .join(', ');
  if (d.from?.length) lines.push(`From: ${list(d.from)}`);
  if (d.to?.length) lines.push(`To: ${list(d.to)}`);
  if (d.cc?.length) lines.push(`Cc: ${list(d.cc)}`);
  if (d.subject) lines.push(`Subject: ${d.subject}`);
  if (d.attachments?.length) {
    lines.push(`Attachments: ${d.attachments.map((a) => a.filename).join(', ')}`);
  }
  let body = (d.text_body ?? '').trim();
  if (!body) body = '(the message has no plain-text body)';
  const bodyLimit = 12000;
  if (body.length > bodyLimit) body = body.slice(0, bodyLimit) + '\n… (truncated)';
  return lines.join('\n') + '\n\n' + body;
}