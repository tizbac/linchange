// The AI assistant's wire shapes, as the web client sees them.
//
// The conversation is stored server-side: a chat belongs to the signed-in
// address, its rows are the canonical history, and one exchange — a leg — is
// one streamed answer. When the model asks for tools, the server does not run
// them: the leg ends with the calls, the browser runs them against the user's
// own session, and the results go back as the next leg's input.

export type AiProvider = 'openai' | 'anthropic';

// AiStoredToolCall is one tool call as the chat stores it: the id the next leg
// matches results by, what the model asked for, and — in the view the browser
// renders — what the user's session answered.
export interface AiStoredToolCall {
  id: string;
  name: string;
  arguments: string;
  result?: string;
}

// AiChatSummary is one chat in the list: its title, its tie, and the newest
// answer's opening as a preview.
export interface AiChatSummary {
  id: number;
  title: string;
  context_message_id?: number;
  context_mailbox?: string;
  created_at: string;
  updated_at: string;
  last_message?: string;
}

// AiMessageView is one stored turn, as the browser renders it: the assistant's
// tool calls carry their results, folded in from the tool rows.
export interface AiMessageView {
  id: number;
  role: 'user' | 'assistant';
  content: string;
  thinking?: string;
  tool_calls?: AiStoredToolCall[];
  created_at: string;
}

// AiChatDetail is one chat with its messages, oldest first.
export interface AiChatDetail {
  chat: AiChatSummary;
  messages: AiMessageView[];
}

// AiLegResult is one tool result the browser sends back: the call it answers
// and what the user's own session returned.
export interface AiLegResult {
  call_id: string;
  name: string;
  content: string;
}

// AiChatEvent is one normalized piece of the streamed answer, whatever the
// provider underneath spelled it in.
export interface AiChatEvent {
  type: 'delta' | 'thinking' | 'tool_call' | 'done' | 'error';
  text?: string;
  id?: string;
  name?: string;
  arguments?: string;
  tool_calls?: number;
  message?: string;
}

// AiSearchState is the AI-search half of the status: whether the deployment
// turned the index on, and whether it can answer right now.
export interface AiSearchState {
  enabled: boolean;
  available: boolean;
}

// OrgAiStatus is what /ai/status answers: whether there is an assistant for
// the caller — and which layer set it up — plus the AI-search state. It
// carries no secret.
export interface OrgAiStatus {
  configured: boolean;
  provider?: AiProvider;
  model?: string;
  baseUrl?: string;
  // source is the layer that answered: the organization's own configuration,
  // or the deployment's server-wide endpoint.
  source?: 'organization' | 'server';
  search?: AiSearchState;
}

// AiCoverage says how much of the user's items the index holds: below full
// coverage the interface warns that results may not be complete.
export interface AiCoverage {
  indexed: number;
  total: number;
  complete: boolean;
}

// AiSettings is the caller's own endpoint. It lives in the browser and nowhere
// else: the key is sent to the provider the browser names, and never to the
// linchange server. When the browser holds none — a fresh device, cleared
// storage — the assistant asks for it again.
export interface AiSettings {
  provider: AiProvider;
  baseUrl: string;
  model: string;
  apiKey: string;
}

// AdminAiConfig is the organization configuration as the administration UI
// sees it: everything about it except the key, plus whether a key is set.
export interface AdminAiConfig {
  configured: boolean;
  provider?: AiProvider;
  baseUrl?: string;
  model?: string;
  // embeddingModel is the organization's override for the model its members'
  // mail and files are embedded with.
  embeddingModel?: string;
  enabled?: boolean;
  hasKey?: boolean;
}

// AdminEmbeddingsStatus is the index's state as the administration page sees
// it: whether it is on and can run, what it runs with, and the queue's
// standing. It carries no key and no mail.
export interface AdminEmbeddingsStatus {
  enabled: boolean;
  available: boolean;
  mode?: string;
  model?: string;
  dimensions?: number;
  endpoint?: string;
  counts?: { pending?: number; processing?: number; ready?: number; failed?: number };
  last_error?: string;
}

// AdminAIProxyHost is one allowed destination of the assistant's forwarded
// completions: a hostname, an address, or a network, as the deployment's
// allowlist holds it.
export interface AdminAIProxyHost {
  id: number;
  entry: string;
  created_at: string;
}