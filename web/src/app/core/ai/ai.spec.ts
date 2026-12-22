import { describe, expect, it, vi, afterEach } from 'vitest';
import { parseEventBlock } from './ai-api';
import { PersonalAiService } from './personal-ai.service';
import { AiAuthError, StreamEvent, runPersonalTurn } from './direct-provider';
import type { AiSettings } from './ai.models';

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

  it('runs a tool round against the OpenAI dialect', async () => {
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
    await runPersonalTurn(settings, 'system', [], 'find invoices', runner, (ev) =>
      events.push(ev),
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

    // The second request carries the tool result under the call's id, so the
    // model sees what the mailbox answered. The first message is the system
    // prompt: user, the assistant's tool call, then the tool's answer.
    const second = requests[1].body.messages as Array<Record<string, unknown>>;
    expect(second.length).toBe(4);
    expect(second[1]).toMatchObject({ role: 'user' });
    expect(second[2]).toMatchObject({ role: 'assistant' });
    expect(second[3]).toMatchObject({ role: 'tool', tool_call_id: 'c1' });
    expect(requests[0].url).toBe('https://fake.test/v1/chat/completions');
  });

  it('streams the Anthropic dialect', async () => {
    const urls: string[] = [];
    vi.stubGlobal(
      'fetch',
      vi.fn(async (url: string) => {
        urls.push(url);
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
    );
    expect(events).toEqual([{ type: 'leg' }, { type: 'delta', text: 'Bonjour' }]);
    // The default endpoint, with the version the API requires.
    expect(urls[0]).toBe('https://api.anthropic.com/v1/messages');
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
      runPersonalTurn(settings, 'system', [], 'hi', { run: async () => '' }, () => {}),
    ).rejects.toBeInstanceOf(AiAuthError);
  });
});