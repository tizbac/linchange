import { AiChatEvent, AiSettings } from './ai.models';
import { CLIENT_TOOL_DEFS } from './client-tools';

// The personal endpoint: the user configures it in the browser, and the
// browser asks the linchange server to forward each completion to it — the
// endpoint itself is usually a self-hosted address on a private network, and
// those do not answer a browser's cross-origin request. The agent loop runs
// here: the tools execute against the signed-in user's own session through the
// ordinary APIs, and the key travels with each forwarded request to be used
// for it alone — the server stores none of it. The protocol handling mirrors
// the server's provider clients, event for event, so the chat UI cannot tell
// which path an answer came from.

const PROXY_URL = '/api/v1/ai/proxy';

// DirectMessage is one turn of the agent conversation in canonical form —
// the same shape the server's loop uses.
export interface DirectMessage {
  role: 'user' | 'assistant' | 'tool';
  content: string;
  toolCalls?: DirectToolCall[];
  toolCallId?: string;
  toolName?: string;
}

export interface DirectToolCall {
  id: string;
  name: string;
  arguments: string;
}

// StreamEvent is what a provider stream emits: the normalized wire event, the
// browser loop's own tool_result as each call is answered, and leg as each
// provider round opens — the boundaries the chat's turns are drawn at.
export type StreamEvent =
  | (AiChatEvent & { id?: string })
  | { type: 'tool_result'; id?: string; name?: string; result?: string }
  | { type: 'leg' };

// AiAuthError is the provider refusing the key: 401 or 403. The UI clears the
// stored key and asks for it again — the requirement is that a missing or
// rejected personal key is re-entered, never silently worked around.
export class AiAuthError extends Error {
  constructor(message: string) {
    super(message);
    this.name = 'AiAuthError';
  }
}

// MaxToolRounds bounds one answer's tool round-trips, the same bound the
// server's loop uses: a confused model must not run up the user's tokens.
export const MaxToolRounds = 12;

const defaultOpenAIBase = 'https://api.openai.com/v1';
const defaultAnthropicBase = 'https://api.anthropic.com';
const anthropicMaxTokens = 4096;

// runPersonalTurn drives one answer against the caller's own endpoint: it
// streams the provider's output through the server's forward, executes the
// tool calls the model asks for through the runner, feeds the results back,
// and streams again until the model answers without tools or the bound is
// reached. The token is the caller's session: the forward is theirs to use.
export async function runPersonalTurn(
  settings: AiSettings,
  system: string,
  history: DirectMessage[],
  prompt: string,
  tools: { run(name: string, args: Record<string, unknown>): Promise<string> },
  onEvent: (ev: StreamEvent) => void,
  token: string,
): Promise<void> {
  const msgs: DirectMessage[] = [
    ...history,
    { role: 'user' as const, content: prompt },
  ];
  const stream = settings.provider === 'anthropic' ? streamAnthropic : streamOpenAI;

  for (let round = 0; ; round++) {
    if (round >= MaxToolRounds) {
      throw new Error(`the answer needed more than ${MaxToolRounds} tool rounds`);
    }
    onEvent({ type: 'leg' });
    const calls: DirectToolCall[] = [];
    await stream(settings, system, msgs, token, (ev) => {
      if (ev.type === 'tool_call' && ev.name) {
        calls.push({ id: ev.id ?? '', name: ev.name, arguments: ev.arguments ?? '' });
      }
      onEvent(ev);
    });
    if (calls.length === 0) return;
    msgs.push({ role: 'assistant', content: '', toolCalls: calls });
    for (const call of calls) {
      let result: string;
      try {
        const args = call.arguments.trim()
          ? (JSON.parse(call.arguments) as Record<string, unknown>)
          : {};
        result = await tools.run(call.name, args);
      } catch (err) {
        // A failed call is answered to the model as an error string, the way
        // the server's loop does: it can retry or explain, and one bad call
        // must not end the answer.
        result = 'error: ' + (err instanceof Error ? err.message : String(err));
      }
      onEvent({ type: 'tool_result', id: call.id, name: call.name, result });
      msgs.push({ role: 'tool', content: result, toolCallId: call.id, toolName: call.name });
    }
  }
}

// --- the OpenAI-compatible dialect -------------------------------------------

function openAIMessages(
  system: string,
  msgs: DirectMessage[],
): Array<Record<string, unknown>> {
  const out: Array<Record<string, unknown>> = [];
  if (system.trim()) out.push({ role: 'system', content: system });
  for (const m of msgs) {
    if (m.role === 'assistant') {
      const msg: Record<string, unknown> = { role: 'assistant', content: m.content };
      if (m.toolCalls?.length) {
        msg['tool_calls'] = m.toolCalls.map((c) => ({
          id: c.id,
          type: 'function',
          function: { name: c.name, arguments: c.arguments },
        }));
      }
      out.push(msg);
    } else if (m.role === 'tool') {
      out.push({ role: 'tool', tool_call_id: m.toolCallId, content: m.content });
    } else {
      out.push({ role: 'user', content: m.content });
    }
  }
  return out;
}

// postProxy sends one completion to the server's forward, which passes it to
// the endpoint the user configured and streams the answer back in the
// provider's own dialect. The settings ride the request and are used for it
// alone: the server stores none of them.
async function postProxy(
  provider: string,
  settings: AiSettings,
  body: Record<string, unknown>,
  token: string,
): Promise<Response> {
  // The server forwards to the address it is given; an unset one means the
  // provider's own default, resolved here so the forward has an address.
  const base =
    (settings.baseUrl ?? '').trim() ||
    (provider === 'anthropic' ? defaultAnthropicBase : defaultOpenAIBase);
  return fetch(PROXY_URL, {
    method: 'POST',
    headers: {
      'Content-Type': 'application/json',
      Accept: 'text/event-stream',
      ...(token ? { Authorization: `Bearer ${token}` } : {}),
    },
    body: JSON.stringify({
      provider,
      baseUrl: base,
      apiKey: settings.apiKey ?? '',
      request: body,
    }),
  });
}

async function streamOpenAI(
  settings: AiSettings,
  system: string,
  msgs: DirectMessage[],
  token: string,
  emit: (ev: StreamEvent) => void,
): Promise<void> {
  const body: Record<string, unknown> = {
    model: settings.model,
    stream: true,
    messages: openAIMessages(system, msgs),
    tools: CLIENT_TOOL_DEFS.map((t) => ({
      type: 'function',
      function: { name: t.name, description: t.description, parameters: t.parameters },
    })),
  };
  const res = await postProxy('openai', settings, body, token);
  if (!res.ok || !res.body) {
    await throwProviderError(res);
    return; // throwProviderError always throws; the return keeps the types honest
  }

  // The tool-call fragments arrive indexed; parallel calls stay apart until
  // the stream ends and they are emitted together.
  const accs = new Map<number, { id: string; name: string; args: string }>();
  const order: number[] = [];
  await scanSSE(res.body, (data) => {
    let chunk: any;
    try {
      chunk = JSON.parse(data);
    } catch {
      return; // a fragment this server spelled differently is skipped
    }
    for (const choice of chunk.choices ?? []) {
      const delta = choice.delta ?? {};
      // Reasoning arrives as "reasoning" or "reasoning_content" depending on
      // the compatible server; both are shown as thinking. Only strings are
      // shown: a server that sends a structured field here would otherwise
      // put "[object Object]" in the panel.
      const thinking = delta.reasoning ?? delta.reasoning_content;
      if (typeof thinking === 'string' && thinking) {
        emit({ type: 'thinking', text: thinking });
      }
      if (typeof delta.content === 'string' && delta.content) {
        emit({ type: 'delta', text: delta.content });
      }
      for (const tc of delta.tool_calls ?? []) {
        let acc = accs.get(tc.index);
        if (!acc) {
          acc = { id: '', name: '', args: '' };
          accs.set(tc.index, acc);
          order.push(tc.index);
        }
        if (tc.id) acc.id = tc.id;
        if (tc.function?.name) acc.name = tc.function.name;
        acc.args += tc.function?.arguments ?? '';
      }
    }
  });
  for (const idx of order) {
    const acc = accs.get(idx)!;
    if (!acc.name) continue;
    emit({ type: 'tool_call', name: acc.name, arguments: acc.args, id: acc.id });
  }
}

// --- the Anthropic dialect -----------------------------------------------------

// anthropicMessages converts the canonical conversation into the Anthropic
// dialect: tool results are user messages carrying tool_result blocks, and
// consecutive results merge into one message, because the API insists on
// strictly alternating roles.
function anthropicMessages(msgs: DirectMessage[]): Array<Record<string, unknown>> {
  const out: Array<Record<string, unknown>> = [];
  for (const m of msgs) {
    if (m.role === 'assistant') {
      const blocks: Array<Record<string, unknown>> = [];
      if (m.content.trim()) blocks.push({ type: 'text', text: m.content });
      for (const c of m.toolCalls ?? []) {
        let input: unknown = {};
        try {
          input = c.arguments.trim() ? JSON.parse(c.arguments) : {};
        } catch {
          input = {};
        }
        blocks.push({ type: 'tool_use', id: c.id, name: c.name, input });
      }
      if (blocks.length === 1 && blocks[0]['type'] === 'text') {
        out.push({ role: 'assistant', content: m.content });
      } else {
        out.push({ role: 'assistant', content: blocks });
      }
    } else if (m.role === 'tool') {
      const block = { type: 'tool_result', tool_use_id: m.toolCallId, content: m.content };
      const last = out.length ? out[out.length - 1] : undefined;
      const lastContent = last?.['content'];
      if (
        last?.['role'] === 'user' &&
        Array.isArray(lastContent) &&
        lastContent.length > 0 &&
        lastContent[0]?.['type'] === 'tool_result'
      ) {
        lastContent.push(block);
      } else {
        out.push({ role: 'user', content: [block] });
      }
    } else {
      out.push({ role: 'user', content: m.content });
    }
  }
  return out;
}

async function streamAnthropic(
  settings: AiSettings,
  system: string,
  msgs: DirectMessage[],
  token: string,
  emit: (ev: StreamEvent) => void,
): Promise<void> {
  const body: Record<string, unknown> = {
    model: settings.model,
    stream: true,
    max_tokens: anthropicMaxTokens,
    messages: anthropicMessages(msgs),
    tools: CLIENT_TOOL_DEFS.map((t) => ({
      name: t.name,
      description: t.description,
      input_schema: t.parameters,
    })),
  };
  if (system.trim()) body['system'] = system;
  const res = await postProxy('anthropic', settings, body, token);
  if (!res.ok || !res.body) {
    await throwProviderError(res);
    return; // throwProviderError always throws; the return keeps the types honest
  }

  // Blocks are indexed as the stream opens them: thinking, text and tool_use
  // each accumulate their own state until the block stops.
  const blocks = new Map<
    number,
    { kind: string; id: string; name: string; args: string }
  >();
  await scanSSE(res.body, (data) => {
    let ev: any;
    try {
      ev = JSON.parse(data);
    } catch {
      return;
    }
    switch (ev.type) {
      case 'content_block_start':
        blocks.set(ev.index, {
          kind: ev.content_block?.type ?? '',
          id: ev.content_block?.id ?? '',
          name: ev.content_block?.name ?? '',
          args: '',
        });
        break;
      case 'content_block_delta': {
        const st = blocks.get(ev.index);
        if (!st) break;
        const d = ev.delta ?? {};
        if (d.type === 'text_delta' && typeof d.text === 'string' && d.text) {
          emit({ type: 'delta', text: d.text });
        } else if (d.type === 'thinking_delta' && typeof d.thinking === 'string' && d.thinking) {
          emit({ type: 'thinking', text: d.thinking });
        } else if (d.type === 'input_json_delta') st.args += d.partial_json ?? '';
        break;
      }
      case 'content_block_stop': {
        const st = blocks.get(ev.index);
        if (st?.kind === 'tool_use' && st.name) {
          emit({ type: 'tool_call', name: st.name, arguments: st.args, id: st.id });
        }
        break;
      }
      case 'error':
        throw new Error(ev.error?.message ?? 'the provider reported an error');
    }
  });
}

// --- the shared stream reader ---------------------------------------------------

// scanSSE reads a provider's server-sent event stream and hands every "data:"
// payload to onData. The event: lines carry names the two dialects spell
// differently, so the type is read from the JSON payload, not from the line.
async function scanSSE(
  body: ReadableStream<Uint8Array>,
  onData: (data: string) => void | Promise<void>,
): Promise<void> {
  const reader = body.getReader();
  const decoder = new TextDecoder();
  let buf = '';
  for (;;) {
    const { done, value } = await reader.read();
    if (done) break;
    buf += decoder.decode(value, { stream: true });
    let cut: number;
    while ((cut = buf.indexOf('\n')) >= 0) {
      const line = buf.slice(0, cut);
      buf = buf.slice(cut + 1);
      if (!line.startsWith('data:')) continue;
      const data = line.slice(5).trim();
      if (!data) continue;
      if (data === '[DONE]') return;
      await onData(data);
    }
  }
}

// throwProviderError turns a failed provider answer into an error: the
// provider's own message when it sent one, and the auth failure — the case
// where the stored key is gone or wrong — as the AiAuthError the UI acts on.
async function throwProviderError(res: Response): Promise<never> {
  let detail = '';
  try {
    const body = (await res.json()) as { error?: { message?: string } | string };
    if (typeof body.error === 'string') detail = body.error;
    else if (body.error?.message) detail = body.error.message;
  } catch {
    // The body was not JSON; the status line is all there is.
  }
  if (res.status === 401 || res.status === 403) {
    throw new AiAuthError(
      detail || 'the provider rejected the API key — enter it again',
    );
  }
  throw new Error(detail || `the provider answered ${res.status}`);
}