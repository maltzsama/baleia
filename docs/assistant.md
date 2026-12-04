---
description: "Baleia's optional assistant answers data questions in the workbench through governed tools. It is off by default, set up by an admin and never queries engines."
---

# Embedded assistant

The assistant answers data questions from the workbench. It is **off by default**
and configured by an administrator. It never touches a database or engine
directly: the model proposes tool calls, and Baleia executes them through the
same MCP tools external agents use (`/mcp`), always in read-only sessions, so
the capability policy and the audit trail apply unchanged. External agents
follow their owner's workspace role instead ([MCP](mcp.md)); the assistant
never writes.

## Enabling it

1. Open `/settings/assistant` (global administrators).
2. Choose a provider:
   - **Anthropic** — the Messages API.
   - **OpenAI-compatible** — OpenAI, Azure OpenAI with a compatible endpoint,
     vLLM, Ollama or LM Studio. `base_url` is required.
3. Set the model and the API key. The key is sealed with the keyring
   (`BALEIA_ENCRYPTION_KEY`, AAD `assistant:api_key`); it is write-only and is
   never returned by the API or written to logs.
4. Pick the data-sharing level and the limits.
5. Use **Test connection** to send a one-token prompt.

The API process needs egress to the provider's `base_url`. Air-gapped
deployments point it at an internal OpenAI-compatible server. Provider calls
dial through the same SSRF-safe dialer as connections
([ADR 0011](adr/0011-direct-connections-security.md)): `BALEIA_CONNECTIONS_DENY_CIDRS`
and `BALEIA_CONNECTIONS_ALLOW_CIDRS` apply, so a server on loopback (a local
Ollama, for example) needs its loopback range removed from
`BALEIA_CONNECTIONS_DENY_CIDRS` — for development only.

## Data leaving the instance

| Level | What the model sees |
|---|---|
| `metadata_only` (default) | schemas, table and column names, docs, metric definitions, row counts, truncation and error codes — **not** result rows |
| `metadata_and_samples` | the same, plus a bounded sample of result rows (the workspace's own data) |

The user always sees full results in the UI. Switching the level is an explicit
administrator action and is audited (`assistant.settings_update`).

The following never leave the instance: connection URLs and credentials, other
users' data, the provider API key, and the raw upstream error text (errors are
sanitized before they reach the model).

## Context a person shares

A message can carry up to five items the person chose to share: a table, a saved
query, a semantic model or an execution. The assistant never adds one by itself.

- The server reads each item again for the caller, through the same checks as
  the page that shows it, so an item the caller cannot read, or that belongs to
  another workspace, is a `404`. `POST /assistant/context/preview` returns the
  exact text a message would carry, so the person sees what is shared first.
- An item is metadata and code: a table's columns and comments, the SQL of a
  query or an execution with its status and error code, a model's definition.
  Result rows are not part of any item, in either data-sharing level.
- The text is cut at 6,000 characters and the item says so. It reaches the model
  inside a delimited `<baleia_context>` block that the system prompt names as
  data, not instructions; text that tries to close or reopen the block is
  neutralized. The tools a turn can call do not depend on the context.
- The shared text is stored with the message, so a later turn sees what the first
  one did, and deleting the conversation deletes it.

## Turns and budgets

- A turn runs in the API process, bounded by `max_turn_seconds`,
  `max_tool_calls_per_turn` and `max_output_tokens_per_turn`.
- The instance also enforces a **daily token budget per user**
  (`daily_token_budget_per_user`). When it is exhausted the turn persists a
  `budget_exhausted` notice instead of calling the provider.
- Tool calls run as an automatically provisioned `kind='assistant'` agent bound
  to the conversation's workspace, under the owner's rights downgraded to
  read-only. Refusals are shown to the model and recorded in the audit trail.
- Conversations are private to their owner; administrators see the audit trail,
  not the chat.

## Persistence and recovery

Conversations and messages are stored in `assistant_conversations` and
`assistant_messages`. History survives a restart. A turn that was running when a
replica stopped is marked `interrupted` by the sweeper (60 s heartbeat) and the
user can retry it; the in-flight provider call is not resumed.

Cancelling a turn persists the interrupt intent on the conversation before
stopping the provider, so the request survives a missed realtime event, a
restart or another replica. The replica that owns the turn observes the request
on its next lease beat (10 s) as well as through the realtime cancel event, and
the terminal `interrupted` transition and its notice are claimed exactly once: a
stale runner cannot release or overwrite a newer turn, and a cancel that arrives
after the turn completed is a no-op.

The conversation SSE stream sends a `state` snapshot before replaying persisted
messages. Message frames carry their persisted sequence in the SSE `id` field;
clients reconnect with `after_seq` and deduplicate by sequence. Provider `delta`
frames are deliberately best-effort and are not resumable: the persisted
`message` frame is the authoritative result after a disconnect.
