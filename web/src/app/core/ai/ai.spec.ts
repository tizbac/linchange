import { describe, expect, it, vi, afterEach, beforeEach } from 'vitest';
import { TestBed } from '@angular/core/testing';
import { parseEventBlock, AiApi } from './ai-api';
import { AiChatService } from './ai-chat.service';
import { PersonalAiService, isInsecureEndpoint } from './personal-ai.service';
import { ClientTools } from './client-tools';
import { MailApi } from '../mail/mail-api';
import { AuthService } from '../auth/auth.service';
import { AiAuthError, StreamEvent, runPersonalTurn } from './direct-provider';
import type { AiChatDetail, AiMessageView, AiSettings } from './ai.models';

describe('parseEventBlock', () => {
  it('reads the type and the payload', () => {
    const ev = parseEventBlock(
      'event: tool_call\ndata: {"name":"search_mail","arguments":"{\\"query\\":\\"x\\"}"}',
    );
    expect(ev).toEqual({ type: 'tool_call', name: 'search_mail', arguments: '{"query":"x"}' });
  });

  it('defaults a data-only block to a delta', () => {
    expect(parseEventBlock('data: {"text":"hi"}')).toEqual({ type: 'delta', text: 'hi' });
  });

  it('skips a block it cannot decode', () => {
    expect(parseEventBlock('event: delta\ndata: {oops}')).toBeNull();
    expect(parseEventBlock('')).toBeNull();
  });
});

describe('PersonalAiService', () => {
  afterEach(() => localStorage.clear());

  it('holds nothing until a key is set', () => {
    expect(new PersonalAiService().get()).toBeNull();
  });

  it('round-trips the configuration', () => {
    const svc = new PersonalAiService();
    const settings: AiSettings = {
      provider: 'openai',
      baseUrl: 'https://gateway.test/v1',
      model: 'gpt-4o-mini',
      apiKey: 'sk-1',
    };
    svc.set(settings);
    expect(svc.get()).toEqual(settings);
    svc.clear();
    expect(svc.get()).toBeNull();
  });

  it('treats a corrupted or incomplete entry as absent', () => {
    localStorage.setItem('linchange.ai.personal.v1', '{oops');
    expect(new PersonalAiService().get()).toBeNull();
    // A provider and a model but no key field at all is not a configuration:
    // the assistant must ask for the settings again, not half-work with them.
    localStorage.setItem(
      'linchange.ai.personal.v1',
      JSON.stringify({ provider: 'openai', model: 'm' }),
    );
    expect(new PersonalAiService().get()).toBeNull();
  });

  it('accepts an empty key for an endpoint that needs none', () => {
    // A self-hosted endpoint on a private network answers without a key: an
    // explicitly empty one is a configuration, not an incomplete entry.
    const svc = new PersonalAiService();
    svc.set({ provider: 'openai', baseUrl: 'http://gateway.test/v1', model: 'm', apiKey: '' });
    expect(svc.get()).toEqual({
      provider: 'openai',
      baseUrl: 'http://gateway.test/v1',
      model: 'm',
      apiKey: '',
    });
  });
});

// The warning the assistant shows for an endpoint that would carry the
// conversation in the clear beyond the local network: the IANA private ranges
// and the local machine stay quiet, anything else that is plain HTTP does not.
describe('isInsecureEndpoint', () => {
  it('warns for plain HTTP beyond the local network', () => {
    expect(isInsecureEndpoint('http://203.0.113.5/v1')).toBe(true);
    expect(isInsecureEndpoint('http://gateway.example.com/v1')).toBe(true);
    expect(isInsecureEndpoint('HTTP://203.0.113.5:8080/v1')).toBe(true);
  });

  it('stays quiet for the private ranges and the local machine', () => {
    expect(isInsecureEndpoint('http://10.254.251.168/v1')).toBe(false);
    expect(isInsecureEndpoint('http://192.168.1.10:8080/v1')).toBe(false);
    expect(isInsecureEndpoint('http://172.16.0.5/v1')).toBe(false);
    expect(isInsecureEndpoint('http://172.31.255.1/v1')).toBe(false);
    expect(isInsecureEndpoint('http://127.0.0.1:8191/v1')).toBe(false);
    expect(isInsecureEndpoint('http://localhost:8080/v1')).toBe(false);
    expect(isInsecureEndpoint('http://[::1]:8080/v1')).toBe(false);
    expect(isInsecureEndpoint('http://[fd00::5]:8080/v1')).toBe(false);
  });

  it('never warns for https or for no endpoint at all', () => {
    expect(isInsecureEndpoint('https://203.0.113.5/v1')).toBe(false);
    expect(isInsecureEndpoint('')).toBe(false);
    expect(isInsecureEndpoint('   ')).toBe(false);
  });

  it('does not exempt the neighbours of the private ranges', () => {
    expect(isInsecureEndpoint('http://9.255.255.255/v1')).toBe(true);
    expect(isInsecureEndpoint('http://11.0.0.1/v1')).toBe(true);
    expect(isInsecureEndpoint('http://172.15.0.1/v1')).toBe(true);
    expect(isInsecureEndpoint('http://172.32.0.1/v1')).toBe(true);
    // Link-local and shared space are not the private-use ranges.
    expect(isInsecureEndpoint('http://169.254.1.1/v1')).toBe(true);
    expect(isInsecureEndpoint('http://100.64.0.1/v1')).toBe(true);
  });
});

// sseBody is a provider's stream as a ReadableStream: the chunks the fake
// provider answers with, enqueued and closed.
function sseBody(chunks: string[]): ReadableStream<Uint8Array> {
  const encoder = new TextEncoder();
  return new ReadableStream({
    start(controller) {
      for (const chunk of chunks) controller.enqueue(encoder.encode(chunk));
      controller.close();
    },
  });
}

describe('runPersonalTurn', () => {
  afterEach(() => vi.unstubAllGlobals());

  const settings: AiSettings = {
    provider: 'openai',
    baseUrl: 'https://fake.test/v1',
    model: 'm',
    apiKey: 'sk-test',
  };

  it('runs a tool round through the server forward', async () => {
    const requests: Array<{ url: string; body: any }> = [];
    vi.stubGlobal(
      'fetch',
      vi.fn(async (url: string, init: any) => {
        requests.push({ url, body: JSON.parse(init.body) });
        if (requests.length === 1) {
          return {
            ok: true,
            status: 200,
            body: sseBody([
              'data: {"choices":[{"delta":{"content":"Let me look"}}]}\n\n',
              'data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","function":{"name":"search_mail","arguments":"{\\"query\\":\\"invoice\\"}"}}]}}]}\n\n',
              'data: [DONE]\n\n',
            ]),
          };
        }
        return {
          ok: true,
          status: 200,
          body: sseBody([
            'data: {"choices":[{"delta":{"content":"Done."}}]}\n\n',
            'data: [DONE]\n\n',
          ]),
        };
      }),
    );

    const events: StreamEvent[] = [];
    const runner = {
      run: async (name: string, args: Record<string, unknown>) =>
        `ran ${name} ${JSON.stringify(args)}`,
    };
    await runPersonalTurn(
      settings,
      'system',
      [],
      'find invoices',
      runner,
      (ev) => events.push(ev),
      'session-token',
    );

    // Each provider round opens a leg; the tool call streams, the browser's
    // session answers it, and the next leg carries the answer to the model.
    expect(events.map((e) => e.type)).toEqual([
      'leg',
      'delta',
      'tool_call',
      'tool_result',
      'leg',
      'delta',
    ]);
    const result = events.find((e) => e.type === 'tool_result');
    expect(result?.type === 'tool_result' && result.result).toContain('search_mail');
    expect(result?.type === 'tool_result' && result.result).toContain('invoice');

    // Everything goes to the server's forward, which carries the endpoint the
    // user configured, the key for this request, and the completion itself.
    expect(requests[0].url).toBe('/api/v1/ai/proxy');
    expect(requests[0].body).toMatchObject({
      provider: 'openai',
      baseUrl: 'https://fake.test/v1',
      apiKey: 'sk-test',
    });

    // The second forward carries the tool result under the call's id, so the
    // model sees what the mailbox answered. The first message is the system
    // prompt: user, the assistant's tool call, then the tool's answer.
    const second = requests[1].body.request.messages as Array<Record<string, unknown>>;
    expect(second.length).toBe(4);
    expect(second[1]).toMatchObject({ role: 'user' });
    expect(second[2]).toMatchObject({ role: 'assistant' });
    expect(second[3]).toMatchObject({ role: 'tool', tool_call_id: 'c1' });
  });

  it('streams the Anthropic dialect', async () => {
    const bodies: Array<Record<string, unknown>> = [];
    vi.stubGlobal(
      'fetch',
      vi.fn(async (_url: string, init: any) => {
        bodies.push(JSON.parse(init.body));
        return {
          ok: true,
          status: 200,
          body: sseBody([
            'event: content_block_start\n',
            'data: {"type":"content_block_start","index":0,"content_block":{"type":"text"}}\n\n',
            'data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Bonjour"}}\n\n',
            'data: {"type":"content_block_stop","index":0}\n\n',
            'event: message_stop\n',
            'data: {"type":"message_stop"}\n\n',
          ]),
        };
      }),
    );

    const events: StreamEvent[] = [];
    await runPersonalTurn(
      { provider: 'anthropic', baseUrl: '', model: 'claude', apiKey: 'sk' },
      'system',
      [],
      'hi',
      { run: async () => '' },
      (ev) => events.push(ev),
      'session-token',
    );
    expect(events).toEqual([{ type: 'leg' }, { type: 'delta', text: 'Bonjour' }]);
    // The default endpoint, resolved in the browser for the forward.
    expect(bodies[0]).toMatchObject({
      provider: 'anthropic',
      baseUrl: 'https://api.anthropic.com',
    });
    // The Anthropic request shape: max_tokens, and the tools under their
    // input_schema.
    expect((bodies[0]['request'] as any).max_tokens).toBe(4096);
    expect((bodies[0]['request'] as any).tools[0]).toMatchObject({
      input_schema: expect.any(Object),
    });
  });

  it('raises AiAuthError when the provider rejects the key', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn(async () => ({
        ok: false,
        status: 401,
        json: async () => ({ error: { message: 'invalid key' } }),
      })),
    );
    await expect(
      runPersonalTurn(
        settings,
        'system',
        [],
        'hi',
        { run: async () => '' },
        () => {},
        'session-token',
      ),
    ).rejects.toBeInstanceOf(AiAuthError);
  });
});

// The personal mode's persistence: the loop runs here, in the browser, and the
// turns it lives through are written into the user's stored chat as they
// happen — the rows the next continuation reads back. Two things the stored
// chat must carry, because a conversation that resumes without them is not the
// conversation the user had: the streamed answer, written into the row opened
// for it; and the tool results, beside the calls that asked for them.
describe('AiChatService personal mode', () => {
  beforeEach(() => localStorage.clear());
  afterEach(() => {
    vi.unstubAllGlobals();
    localStorage.clear();
  });

  interface Recorded {
    appended: Array<{ chatId: number; msg: Record<string, unknown> }>;
    updated: Array<{ chatId: number; id: number; patch: Record<string, unknown> }>;
    stored: AiMessageView[];
  }

  function setup(stored: AiMessageView[]): { svc: AiChatService; rec: Recorded } {
    const rec: Recorded = { appended: [], updated: [], stored };
    let nextId = 100;
    const api = {
      createChat: async () => ({ id: 1, title: '' }),
      getChat: async (): Promise<AiChatDetail> => ({
        chat: { id: 1, title: '', created_at: '', updated_at: '' },
        messages: rec.stored,
      }),
      appendMessage: async (chatId: number, msg: Record<string, unknown>) => {
        rec.appended.push({ chatId, msg });
        return { id: nextId++ };
      },
      updateMessage: async (
        chatId: number,
        id: number,
        patch: Record<string, unknown>,
      ) => {
        rec.updated.push({ chatId, id, patch });
      },
      status: async () => ({ configured: false }),
      listChats: async () => ({ chats: [] }),
      chatStream: async () => {},
    };
    TestBed.configureTestingModule({
      providers: [
        { provide: AiApi, useValue: api },
        PersonalAiService,
        { provide: ClientTools, useValue: { run: async () => 'found 3 messages' } },
        { provide: MailApi, useValue: {} },
        { provide: AuthService, useValue: { user: () => 'alice@example.com', state: () => null } },
      ],
    });
    return { svc: TestBed.inject(AiChatService), rec };
  }

  function personalSettings(): void {
    new PersonalAiService().set({
      provider: 'openai',
      baseUrl: 'https://fake.test/v1',
      model: 'm',
      apiKey: 'sk-test',
    });
  }

  it('writes the streamed answer into the row opened for it', async () => {
    const { svc, rec } = setup([]);
    personalSettings();
    await svc.open();
    expect(svc.mode()).toBe('personal');

    const requests: Array<Record<string, unknown>> = [];
    vi.stubGlobal(
      'fetch',
      vi.fn(async (_url: string, init: { body: string }) => {
        requests.push(JSON.parse(init.body));
        if (requests.length === 1) {
          // One round that asks for a tool, and the round that answers it.
          return {
            ok: true,
            status: 200,
            body: sseBody([
              'data: {"choices":[{"delta":{"content":"Let me look"}}]}\n\n',
              'data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","function":{"name":"search_mail","arguments":"{\\"query\\":\\"invoice\\"}"}}]}}]}\n\n',
              'data: [DONE]\n\n',
            ]),
          };
        }
        return {
          ok: true,
          status: 200,
          body: sseBody([
            'data: {"choices":[{"delta":{"content":"Done."}}]}\n\n',
            'data: [DONE]\n\n',
          ]),
        };
      }),
    );

    await svc.send('find invoices');
    expect(svc.error()).toBe('');

    // The panel: the user's turn, the tool round with its answer folded in,
    // and the answer.
    expect(svc.turns().map((t) => t.text)).toEqual(['find invoices', 'Let me look', 'Done.']);
    expect(svc.turns()[1].toolCalls[0]).toMatchObject({
      id: 'c1',
      name: 'search_mail',
      result: 'found 3 messages',
      running: false,
    });

    // The stored rows: the user's turn, the first round's placeholder (opened
    // empty), the tool's answer, the second round's placeholder.
    expect(rec.appended.map((a) => a.msg['role'])).toEqual([
      'user',
      'assistant',
      'tool',
      'assistant',
    ]);
    expect(rec.appended[2].msg).toMatchObject({
      role: 'tool',
      content: 'found 3 messages',
      tool_call_id: 'c1',
      tool_name: 'search_mail',
    });

    // The streamed answers are written into their rows, not only shown: the
    // first round's row carries what it streamed and the call it made, the
    // second's carries its answer. A resumed chat reads these back.
    expect(rec.updated).toHaveLength(2);
    expect(rec.updated[0].patch).toMatchObject({
      content: 'Let me look',
      tool_calls: [{ id: 'c1', name: 'search_mail', arguments: '{"query":"invoice"}' }],
    });
    expect(rec.updated[1].patch).toMatchObject({ content: 'Done.' });
    expect(rec.updated[0].id).not.toBe(rec.updated[1].id);
  });

  it('sends the stored tool results back to the provider', async () => {
    // A chat resumed from its rows: the previous round asked for a tool and
    // its answer was stored. The continuation must carry both, or the model
    // sees a call it never had answered.
    const { svc } = setup([
      { id: 1, role: 'user', content: 'find invoices', created_at: '' },
      {
        id: 2,
        role: 'assistant',
        content: '',
        created_at: '',
        tool_calls: [
          {
            id: 'c1',
            name: 'search_mail',
            arguments: '{"query":"invoice"}',
            result: 'found 3 messages',
          },
        ],
      },
    ]);
    personalSettings();
    await svc.open();

    const requests: Array<Record<string, unknown>> = [];
    vi.stubGlobal(
      'fetch',
      vi.fn(async (_url: string, init: { body: string }) => {
        requests.push(JSON.parse(init.body));
        return {
          ok: true,
          status: 200,
          body: sseBody([
            'data: {"choices":[{"delta":{"content":"You are welcome."}}]}\n\n',
            'data: [DONE]\n\n',
          ]),
        };
      }),
    );

    await svc.send('thanks');
    expect(svc.error()).toBe('');

    const messages = (requests[0]['request'] as Record<string, unknown>)['messages'] as Array<Record<string, unknown>>;
    // The system prompt, the stored exchange — the user's question, the call,
    // and the answer beside it — then the new question.
    expect(messages.map((m) => m['role'])).toEqual([
      'system',
      'user',
      'assistant',
      'tool',
      'user',
    ]);
    expect(messages[2]['tool_calls']).toMatchObject([
      { id: 'c1', function: { name: 'search_mail', arguments: '{"query":"invoice"}' } },
    ]);
    expect(messages[3]).toMatchObject({
      role: 'tool',
      tool_call_id: 'c1',
      content: 'found 3 messages',
    });
    expect(messages[4]).toMatchObject({ role: 'user', content: 'thanks' });
  });
});