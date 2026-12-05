import { QueryClient, QueryObserver } from '@tanstack/query-core'
import { afterEach, expect, it, vi } from 'vitest'
import { GolemClient, GolemConfigurationError, invalidateGolemQueries } from '../src/index.js'
import { socialManifest as manifest } from './fixtures/manifests.js'

const LIST = 'query($take: Int!) { posts(take: $take) { title } }'
const otherDocument = 'query($take: Int!) { posts(take: $take) { views } }'
const close: Array<() => void> = []
afterEach(() => { for (const dispose of close.splice(0)) dispose() })

async function observedQueries() {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } })
  const calls = new Map<string, number>()
  const client = new GolemClient({ queryClient, manifest, url: 'http://golem.invalid/graphql', fetch: async (_url, init) => {
    const request = JSON.parse(String(init?.body))
    const labels: Record<number, string> = { 1: 'live', 2: 'static', 3: 'other', 4: 'users' }
    const tag = labels[request.variables.take]!
    calls.set(tag, (calls.get(tag) ?? 0) + 1)
    return new Response(JSON.stringify({ data: request.query.includes('users') ? { users: [] } : { posts: [{ id: '00000000-0000-0000-0000-000000000001', title: tag, views: 1, _version: '1', __typename: 'Post' }] } }))
  } })
  const live = new QueryObserver(queryClient, client.queryOptions(LIST, { take: 1 }))
  const fixed = new QueryObserver(queryClient, client.staticQueryOptions(LIST, { take: 2 }))
  const other = new QueryObserver(queryClient, client.staticQueryOptions(otherDocument, { take: 3 }))
  const users = new QueryObserver(queryClient, client.staticQueryOptions('query($take: Int!) { users(take: $take) { handle } }', { take: 4 }))
  const ordinaryFetch = vi.fn(async () => 'ordinary')
  const ordinary = new QueryObserver(queryClient, { queryKey: ['ordinary'], queryFn: ordinaryFetch })
  const observers = [live, fixed, other, users, ordinary]
  const unsubscribe = observers.map((observer) => observer.subscribe(() => undefined))
  close.push(() => { for (const stop of unsubscribe) stop(); client.dispose(); queryClient.clear() })
  await vi.waitFor(() => expect(observers.every((observer) => observer.getCurrentResult().isSuccess)).toBe(true))
  return { client, queryClient, calls, ordinaryFetch }
}

it('refreshes only static Golem queries', async () => {
  const view = await observedQueries()
  await invalidateGolemQueries(view.queryClient, { static: true })
  expect(Object.fromEntries(view.calls)).toEqual({ live: 1, static: 2, other: 2, users: 2 })
  expect(view.ordinaryFetch).toHaveBeenCalledTimes(1)
})

it('filters by document across variables and honors live-only selection', async () => {
  const view = await observedQueries()
  await invalidateGolemQueries(view.queryClient, { document: LIST })
  expect(Object.fromEntries(view.calls)).toEqual({ live: 2, static: 2, other: 1, users: 1 })
  await invalidateGolemQueries(view.queryClient, { static: false })
  expect(Object.fromEntries(view.calls)).toEqual({ live: 3, static: 2, other: 1, users: 1 })
})

it('filters models and rejects unknown model names before invalidating', async () => {
  const view = await observedQueries()
  await invalidateGolemQueries(view.queryClient, { models: ['User'] })
  expect(Object.fromEntries(view.calls)).toEqual({ live: 1, static: 1, other: 1, users: 2 })
  await expect(invalidateGolemQueries(view.queryClient, { models: ['Missing'] })).rejects.toBeInstanceOf(GolemConfigurationError)
  await invalidateGolemQueries(view.queryClient, { models: [] })
  expect(Object.fromEntries(view.calls)).toEqual({ live: 1, static: 1, other: 1, users: 2 })
})

it('does not refresh ordinary queries on an unclaimed QueryClient', async () => {
  const queryClient = new QueryClient()
  close.push(() => queryClient.clear())
  const fetch = vi.fn(async () => 'ordinary')
  await queryClient.fetchQuery({ queryKey: ['ordinary'], queryFn: fetch })
  await invalidateGolemQueries(queryClient)
  expect(fetch).toHaveBeenCalledTimes(1)
})
