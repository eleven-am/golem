import { QueryClient, QueryObserver } from '@tanstack/query-core'
import { afterEach, expect, it, vi } from 'vitest'
import { DocumentAnalyzer, GolemError, LiveSync, type LiveTransport, type StreamHandlers } from '../src/index.js'
import { socialManifest as manifest } from './fixtures/manifests.js'

const dispose: Array<() => void> = []
afterEach(() => { for (const close of dispose.splice(0)) close() })

function observedLiveQuery(document = '{ posts { title } }') {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  const streams: StreamHandlers[] = []
  const stopped = vi.fn()
  const data = { posts: [{ id: '00000000-0000-0000-0000-000000000001', title: 'first', _version: '1', __typename: 'Post' }] }
  const transport: LiveTransport = {
    execute: async <T>() => data as T,
    subscribe: (_request, handlers) => { streams.push(handlers); return stopped },
    renew: () => undefined,
  }
  const live = new LiveSync({ queryClient, transport, manifest, closeGraceMs: 0, random: () => 0 })
  live.start()
  const analysis = new DocumentAnalyzer(manifest).analyze(document)
  const options = live.options(analysis)
  const observer = new QueryObserver(queryClient, options)
  const unsubscribe = observer.subscribe(() => undefined)
  const query = queryClient.getQueryCache().find({ queryKey: options.queryKey, exact: true })!
  dispose.push(() => { unsubscribe(); live.dispose(); queryClient.clear() })
  return { queryClient, streams, stopped, data, live, observer, query, unsubscribe }
}

it('rejects a pending query with the terminal stream refusal', async () => {
  const view = observedLiveQuery()
  await vi.waitFor(() => expect(view.streams).toHaveLength(1))
  const failure = new GolemError({ message: 'query is too costly', extensions: { code: 'QUERY_LIMIT_EXCEEDED', cost: 20161, max: 10000 } }, false)
  view.streams[0]!.onEnd({ kind: 'error', errors: [failure] })
  await vi.waitFor(() => expect(view.observer.getCurrentResult().isError).toBe(true))
  expect(view.observer.getCurrentResult().error).toBe(failure)
  expect(view.live.statusOf(view.query)).toEqual({ state: 'FAILED', error: failure })
})

it('retains the last accepted snapshot when a later stream fails', async () => {
  const view = observedLiveQuery()
  await vi.waitFor(() => expect(view.streams).toHaveLength(1))
  view.streams[0]!.onAck()
  await vi.waitFor(() => expect(view.observer.getCurrentResult().isSuccess).toBe(true))
  const accepted = view.observer.getCurrentResult().data
  const failure = new GolemError({ message: 'contract changed', extensions: { code: 'GOLEM_CONTRACT_MISMATCH' } }, false)
  view.streams[0]!.onEnd({ kind: 'fatal', status: 'contract-mismatch', error: failure })
  await vi.waitFor(() => expect(view.observer.getCurrentResult().isRefetchError).toBe(true))
  expect(view.observer.getCurrentResult().data).toBe(accepted)
  expect(view.observer.getCurrentResult().error).toBe(failure)
})

it('recovers a transient stream closure without publishing a query error', async () => {
  const view = observedLiveQuery()
  await vi.waitFor(() => expect(view.streams).toHaveLength(1))
  view.streams[0]!.onAck()
  await vi.waitFor(() => expect(view.observer.getCurrentResult().isSuccess).toBe(true))
  view.streams[0]!.onEnd({ kind: 'error', errors: [new GolemError({ message: 'resync', extensions: { code: 'GOLEM_SUBSCRIPTION_RESYNC' } })] })
  expect(view.observer.getCurrentResult().isError).toBe(false)
  await vi.waitFor(() => expect(view.streams).toHaveLength(2))
  view.streams[1]!.onAck()
  await vi.waitFor(() => expect(view.observer.getCurrentResult().isSuccess).toBe(true))
  expect(view.live.statusOf(view.query)?.state).toBe('LIVE')
})

it('closes sibling streams and ignores callbacks after a terminal refusal', async () => {
  const view = observedLiveQuery('{ posts { title comments { body } } }')
  await vi.waitFor(() => expect(view.streams).toHaveLength(2))
  const failure = new GolemError({ message: 'refused', extensions: { code: 'QUERY_LIMIT_EXCEEDED' } }, false)
  view.streams[0]!.onEnd({ kind: 'error', errors: [failure] })
  expect(view.stopped).toHaveBeenCalledTimes(1)
  view.streams[1]!.onAck()
  await vi.waitFor(() => expect(view.observer.getCurrentResult().isError).toBe(true))
  expect(view.live.statusOf(view.query)).toEqual({ state: 'FAILED', error: failure })
})

it('clears an accepted snapshot when authorization is lost', async () => {
  const view = observedLiveQuery()
  await vi.waitFor(() => expect(view.streams).toHaveLength(1))
  view.streams[0]!.onAck()
  await vi.waitFor(() => expect(view.observer.getCurrentResult().isSuccess).toBe(true))
  const failure = new GolemError({ message: 'login required', extensions: { code: 'UNAUTHENTICATED' } }, false)
  view.streams[0]!.onEnd({ kind: 'error', errors: [failure] })
  await vi.waitFor(() => expect(view.observer.getCurrentResult().isError).toBe(true))
  expect(view.observer.getCurrentResult().data).toBeUndefined()
  expect(view.observer.getCurrentResult().error).toBe(failure)
})
