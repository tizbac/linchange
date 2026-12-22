import { AiChatEvent, AiSettings } from './ai.models';

// The personal endpoint: the browser talks to the provider directly, with the
// user's own key, and runs the agent loop here — the mail tools execute
// against the signed-in user's mailbox through the ordinary mail API, and the
// key never travels to the linchange server. The protocol handling mirrors
// the server's provider clients, event for event, so the chat UI cannot tell
// which path an answer came from.

// MailToolRunner executes one mailbox tool call. The assistant component
// implements it over the mail API; the loop below only ever sees this.
export interface MailToolRunner {
  run(name: string, args: Record<string, unknown>): Promise<string>;
}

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

// StreamEvent is what a provider stream emits: the normalized event plus the
// call id the loop needs to feed results back.
export interface StreamEvent extends AiChatEvent {
  id?: string;
}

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
export const MaxToolRounds = 8;

const defaultOpenAIBase = 'https://api.openai.com/v1';
const defaultAnthropicBase = 'https://api.anthropic.com';
const anthropicVersion = '2023-06-01';
const anthropicMaxTokens = 4096;

// The tool schemas are the server's, spelled again for the browser's own
// loop: the same three tools, with the same names and arguments, so an answer
// looks and behaves the same whichever path carried it.
export const MAIL_TOOLS: Array<{
  name: string;
  description: string;
  parameters: Record<string, unknown>;
}> = [
  {
    name: 'search_mail',
    description:
      "Search the user's mail for messages matching words in any header or body. Returns message ids, senders, subjects and dates; use read_mail to read one in full.",
    parameters: {
      type: 'object',
      properties: {
        query: { type: 'string', description: 'The words to search for.' },
        folder: {
          type: 'string',
          description: 'Optional folder name to restrict the search to, for example INBOX.',
        },
        limit: { type: 'integer', description: 'Optional maximum, 1 to 50. Defaults to 20.' },
      },
      required: ['query'],
    },
  },
  {
    name: 'read_mail',
    description:
      'Read one message in full: its headers and its text body. Use the id that search_mail or list_mail returned.',
    parameters: {
      type: 'object',
      properties: {
        id: { type: 'integer', description: 'The message id.' },
      },
      required: ['id'],
    },
  },
  {
    name: 'list_mail',
    description:
      'List the most recent messages of one folder, newest first, with their ids.',
    parameters: {
      type: 'object',
      properties: {
        folder: { type: 'string', description: 'The folder name, for example INBOX or Sent.' },
        limit: { type: 'integer', description: 'Optional maximum, 1 to 50. Defaults to 20.' },
      },
      required: ['folder'],
    },
  },
];

// runPersonalTurn drives one answer against the caller's own endpoint: it
// streams the provider's output, executes the tool calls the model asks for
// through the runner, feeds the results back, and streams again until the
// model answers without tools or the bound is reached.
export async function runPersonalTurn(
  settings: AiSettings,
  system: string,
  history: DirectMessage[],
  prompt: string,
  tools: MailToolRunner,
  onEvent: (ev: StreamEvent) => void,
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
    const calls: DirectToolCall[] = [];
    await stream(settings, system, msgs, (ev) => {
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
      onEvent({ type: 'tool_result', name: call.name, result });
      msgs.push({ role: 'tool', content: result, toolCallId: call.id, toolName: call.name });
    }
  }
}

// --- the OpenAI-compatible dialect -------------------------------------------

function openAIEndpoint(base: string): string {
  const trimmed = (base || '').trim() || defaultOpenAIBase;
  const clean = trimmed.replace(/\/+$/, '');
  if (clean.endsWith('/chat/completions')) return clean;
  return clean + '/chat/completions';
}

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

async function streamOpenAI(
  settings: AiSettings,
  system: string,
  msgs: DirectMessage[],
  emit: (ev: StreamEvent) => void,
): Promise<void> {
  const body: Record<string, unknown> = {
    model: settings.model,
    stream: true,
    messages: openAIMessages(system, msgs),
    tools: MAIL_TOOLS.map((t) => ({
      type: 'function',
      function: { name: t.name, description: t.description, parameters: t.parameters },
    })),
  };
  const res = await fetch(openAIEndpoint(settings.baseUrl), {
    method: 'POST',
    headers: {
      'Content-Type': 'application/json',
      Authorization: `Bearer ${settings.apiKey}`,
    },
    body: JSON.stringify(body),
  });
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

function anthropicEndpoint(base: string): string {
  const trimmed = (base || '').trim() || defaultAnthropicBase;
  const clean = trimmed.replace(/\/+$/, '');
  if (clean.endsWith('/messages')) return clean;
  if (clean.endsWith('/v1')) return clean + '/messages';
  return clean + '/v1/messages';
}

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
  emit: (ev: StreamEvent) => void,
): Promise<void> {
  const body: Record<string, unknown> = {
    model: settings.model,
    stream: true,
    max_tokens: anthropicMaxTokens,
    messages: anthropicMessages(msgs),
    tools: MAIL_TOOLS.map((t) => ({
      name: t.name,
      description: t.description,
      input_schema: t.parameters,
    })),
  };
  if (system.trim()) body['system'] = system;
  const res = await fetch(anthropicEndpoint(settings.baseUrl), {
    method: 'POST',
    headers: {
      'Content-Type': 'application/json',
      'x-api-key': settings.apiKey,
      'anthropic-version': anthropicVersion,
      // The browser is a first-class client of the Anthropic API only with
      // this header; without it the API refuses the cross-origin call.
      'anthropic-dangerous-direct-browser-access': 'true',
    },
    body: JSON.stringify(body),
  });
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