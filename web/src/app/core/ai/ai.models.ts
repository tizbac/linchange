// The AI assistant's wire shapes, as the web client sees them.

export type AiProvider = 'openai' | 'anthropic';

// AiChatMessage is one turn of the conversation the client sends: the earlier
// turns plus the new message. Tool turns belong to the server's own loop and
// never travel from the browser.
export interface AiChatMessage {
  role: 'user' | 'assistant';
  content: string;
}

// AiChatRequest is one chat turn against the organization's assistant.
export interface AiChatRequest {
  messages: AiChatMessage[];
  // contextMessageId is the message the assistant is tied to — the mail the
  // composer was opened from. Absent when there is none.
  context_message_id?: number;
  // mailbox is a shared mailbox the caller holds read access to, which the
  // tools act on instead of the caller's own.
  mailbox?: string;
}

// AiChatEvent is one normalized piece of the streamed answer, whatever the
// provider underneath spelled it in.
export interface AiChatEvent {
  type: 'delta' | 'thinking' | 'tool_call' | 'tool_result' | 'done' | 'error';
  text?: string;
  name?: string;
  arguments?: string;
  result?: string;
  message?: string;
}

// OrgAiStatus is what /ai/status answers: whether the caller's organization
// configured an assistant, and which provider and model it chose. It carries
// no secret.
export interface OrgAiStatus {
  configured: boolean;
  provider?: AiProvider;
  model?: string;
  baseUrl?: string;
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
  enabled?: boolean;
  hasKey?: boolean;
}