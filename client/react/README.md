# @eleven-am/golem-react

React hooks for the Go backend, using your existing TanStack Query client.

```sh
npm install @eleven-am/golem-react @eleven-am/golem-client @tanstack/react-query react gql.tada graphql graphql-ws
```

Wrap the same QueryClient with QueryClientProvider and GolemProvider. The guide covers live/static queries, mutations, pagination and session changes.

Use matching 0.3.8 client packages with React 18 or 19. GraphQL 16 supports Node 20.19; GraphQL 17 requires Node 22, 24 or 26 and later.

Ordinary queries and mutations omit the schema handshake. Data-incarnation-enabled requests retain the restore guard and authenticated nonce discovery; live subscriptions retain the full handshake. Use Go v0.10.1 or later for capability-enabled or data-incarnation-enabled schemas, and upgrade the server before adopting 0.3.4 or later. Releases through Go v0.10.0 require the previous ordinary-request handshake on capability-enabled schemas.

[Setup and API guide](https://github.com/eleven-am/golem/blob/main/docs/GUIDE.md#react) · [Repository](https://github.com/eleven-am/golem)

Ordinary invalidation refreshes continuation pages in place. Successful unscoped mutations rely on healthy live reads with complete subscription coverage; other reads still refresh conservatively. A dependency resync that the server marks safe retains the displayed result until replacement subscriptions acknowledge and a fresh read succeeds. Session changes, access loss and unverified recovery clear cached data.

Query hooks preserve caller and QueryClient-default persisters while keeping Golem’s managed execution and session fences. Pass a custom persister in the hook options alongside `select` or `enabled`.
