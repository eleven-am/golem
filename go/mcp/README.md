# Golem MCP adapter

This optional module serves a generated application's embedded tool catalog
over Streamable HTTP. Mount the handler returned by `mcp.New` on an
application endpoint and provide a principal resolver and eligibility rule.
The adapter authenticates each HTTP request and applies eligibility to both
listing and invoking a tool. Discovery and tool listings advertise private
scope and a zero-millisecond TTL. HTTP responses carry the `no-store` cache directive.
The adapter accepts format 2 catalogs. Every tool must
provide a description, a human-readable title, and explicit `readOnlyHint`,
`destructiveHint`, `idempotentHint` and `openWorldHint` values, including false.
The hints are sent to clients and application policy governs execution.
A fixed mutation is available when the backend
has an application write boundary and the application registers a source in
`Config.WriteKeys`. Choose a field from validated arguments or call metadata
for each tool. The adapter rejects conflicting values from both locations.

Tool calls accept only catalog-conforming JSON arguments. Successful responses
provide the same JSON as structured content and text. Malformed results and
backend errors are returned without application details by default. A fixed
read can declare a safe code and static text with `golem.MCPPublicError`.
The adapter uses that text only for a matching typed application error. Mutation results
include the known state and receipt in `_meta.golem`. Pending, unknown and
committed writes without a fresh response return state and receipt without
mutation data. An application can expose status through a reviewed read tool.

Fixed flat queries can opt into `golem.MCPEmbeddedResource`. Structured
content keeps the generated metadata schema. An embedded resource carries the
decoded bytes. The base64 GraphQL result still fits the GraphQL result budget,
and the adapter checks decoded size against `MaxResponseBytes`.
Custom writes can join the admitted transaction with
`Caller.JoinMCPTransaction`. A `false, nil` result leaves transaction
selection to the application.

The module pins the official MCP Go SDK v1.9.1 and JSON Schema Go v0.4.3.
Their cached release metadata records December 7 and April 17, 2026,
respectively. The adapter tests exercise the SDK's Streamable HTTP transport
for MCP protocol revisions 2025-03-26, 2025-06-18, 2025-11-25 and 2026-07-28.
For consent, build a `NewWritePreparer` from the handler configuration and
call `Prepare` with the verified principal, raw tool arguments and key metadata.
Preparation applies the adapter eligibility rule and returns the normalized
attempt without running the application authorization policies or opening a
transaction. The application owns the approval record. `Claim` must check the
approval and the exact attempt again at execution.

Adapter v0.1.6 requires Golem core v0.14.6. See `THIRD_PARTY_NOTICES` for direct dependency
licenses.

A `denied` result always has an empty receipt. These are the possible codes
for that state. “Safe” means sending the same request with the same key
cannot repeat a committed effect. It does not imply the request will succeed.

| Code | Retry the same request with the same key |
| --- | --- |
| `FORBIDDEN`, `UNAUTHENTICATED`, `NOT_FOUND` | No |
| `BAD_REQUEST`, `BAD_USER_INPUT`, `GRAPHQL_PARSE_FAILED`, `GRAPHQL_VALIDATION_FAILED` | No |
| `INPUT_LIMIT_EXCEEDED`, `LIMIT_EXCEEDED`, `QUERY_LIMIT_EXCEEDED` | No |
| `CONFLICT` | No. Check the key, request scope or expected state |
| `DEADLINE_EXCEEDED`, `MCP_WRITE_NOT_APPLIED` | Yes. No commit occurred |
| `P9_SEMANTIC_GENERATION` | Reopen the application before retrying. No commit occurred |

A provider or hook failure with a confirmed rollback, including a serialization
conflict, uses `MCP_WRITE_NOT_APPLIED`. A `committed` replay succeeds with the
receipt. A reviewed `golem.MCPReplayReceipt` can also return a fresh result
under the caller’s current eligibility and read policies. The status read
runs after the write transaction. A commit whose result could not be
returned uses `COMMITTED_RESULT_UNAVAILABLE`. Use the application's
status tool for `pending` or `unknown`.
