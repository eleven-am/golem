# Golem MCP adapter

This optional module serves a generated application's embedded tool catalog
over Streamable HTTP. Mount the handler returned by `mcp.New` on an
application endpoint and provide a principal resolver and eligibility rule.
The adapter authenticates each HTTP request and applies eligibility to both
listing and invoking a tool. A fixed mutation is available when the backend
has an application write boundary and the application registers a source in
`Config.WriteKeys`. Choose a field from validated arguments or call metadata
for each tool. The adapter rejects conflicting values from both locations.

Tool calls accept only catalog-conforming JSON arguments. Successful responses
provide the same JSON as structured content and text. Malformed results and
backend errors are returned without application details. Mutation results
include the known state and receipt in `_meta.golem`. Pending, unknown and
committed writes without a fresh response return state and receipt without
mutation data. An application can expose status through a reviewed read tool.

The module pins the official MCP Go SDK v1.9.1 and JSON Schema Go v0.4.3.
Their cached release metadata records December 7 and April 17, 2026,
respectively. The adapter tests exercise the SDK's Streamable HTTP transport
for MCP protocol revisions 2025-03-26, 2025-06-18, 2025-11-25 and 2026-07-28.
The Golem core pin is v0.13.1. See `THIRD_PARTY_NOTICES` for direct dependency
licenses.
