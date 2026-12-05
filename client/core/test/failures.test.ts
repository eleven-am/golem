import { afterEach, expect, it, vi } from 'vitest'
import { classifyGolemError, GolemError, GolemPartialCommitError, GolemProtocolError, Transport } from '../src/index.js'
import { socialManifest as manifest } from './fixtures/manifests.js'

const transports: Transport[] = []
afterEach(() => { for (const transport of transports.splice(0)) transport.dispose(); vi.useRealTimers() })

async function requestFailure(status: number, body: string, headers?: HeadersInit): Promise<unknown> {
  const transport = new Transport({ url: 'http://golem.invalid/graphql', manifest, fetch: async () => new Response(body, { status, headers }) })
  transports.push(transport)
  try { await transport.execute({ query: '{ posts { id } }' }) } catch (error) { return error }
  throw new Error('request unexpectedly succeeded')
}

it.each(['unauthorized', '', 'null', '{}', '{"errors":[{"message":"invalid","extensions":{"code":"BAD_USER_INPUT"}}]}'])('classifies any 401 body as unauthenticated: %s', async (body) => {
  expect(classifyGolemError(await requestFailure(401, body)).kind).toBe('unauthenticated')
})

it('classifies forbidden and not found HTTP responses', async () => {
  expect(classifyGolemError(await requestFailure(403, 'denied')).kind).toBe('forbidden')
  expect(classifyGolemError(await requestFailure(404, 'missing')).kind).toBe('notFound')
})

it('retains delta and date Retry-After delays on a rate limit', async () => {
  vi.useFakeTimers({ toFake: ['Date'] })
  vi.setSystemTime(new Date('2026-12-05T12:00:00Z'))
  expect(classifyGolemError(await requestFailure(429, 'busy', { 'Retry-After': '12' }))).toMatchObject({ kind: 'rateLimited', retryAfterMs: 12000 })
  expect(classifyGolemError(await requestFailure(429, '{}', { 'Retry-After': 'Sat, 05 Dec 2026 12:00:30 GMT' }))).toMatchObject({ kind: 'rateLimited', retryAfterMs: 30000 })
})

it('preserves public input diagnostics and query budgets', () => {
  expect(classifyGolemError(new GolemError({ message: 'role expects AddressRole', extensions: { code: 'BAD_USER_INPUT', reason: 'INVALID_VALUE' } }))).toMatchObject({ kind: 'input', reason: 'INVALID_VALUE', message: 'role expects AddressRole' })
  for (const code of ['QUERY_LIMIT_EXCEEDED', 'INPUT_LIMIT_EXCEEDED']) {
    expect(classifyGolemError(new GolemError({ message: 'over budget', extensions: { code, cost: 20161, limit: 'MaxComplexity', max: 10000 } }))).toMatchObject({ kind: 'limit', code, cost: 20161, limit: 'MaxComplexity', max: 10000 })
  }
})

it('classifies a fetch failure without exposing its internal message', async () => {
  const transport = new Transport({ url: 'http://golem.invalid/graphql', manifest, fetch: async () => { throw new TypeError('private endpoint diagnostics') } })
  transports.push(transport)
  const error = await transport.execute({ query: '{ posts { id } }' }).catch((failure: unknown) => failure)
  expect(classifyGolemError(error)).toMatchObject({ kind: 'network' })
  expect(classifyGolemError(error).message).not.toContain('private endpoint')
})

it('keeps intentional cancellation distinct from a network failure', async () => {
  const controller = new AbortController()
  const abort = new DOMException('cancelled by caller', 'AbortError')
  controller.abort(abort)
  const transport = new Transport({ url: 'http://golem.invalid/graphql', manifest, fetch: async () => { throw abort } })
  transports.push(transport)
  await expect(transport.execute({ query: '{ posts { id } }', signal: controller.signal })).rejects.toBe(abort)
  expect(classifyGolemError(abort).kind).not.toBe('network')
})

it('hides unknown and internal-server messages', async () => {
  const failure = await requestFailure(503, '{"errors":[{"message":"private database diagnostics","extensions":{"code":"INTERNAL"}}]}')
  expect(classifyGolemError(failure).kind).toBe('server')
  expect(classifyGolemError(failure).message).not.toContain('private')
  expect(classifyGolemError(new Error('private application diagnostics')).message).not.toContain('private')
})

it('preserves partial commit evidence and never makes it retryable', async () => {
  const failure = await requestFailure(401, '{"data":{"updatePost":null},"errors":[{"message":"unauthorized","extensions":{"code":"UNAUTHENTICATED"}}],"extensions":{"golem":{"commit":"PARTIAL"}}}')
  expect(failure).toBeInstanceOf(GolemPartialCommitError)
  expect((failure as GolemPartialCommitError).retryable).toBe(false)
  expect(classifyGolemError(failure).kind).toBe('unauthenticated')
})

it.each([[401, 'unauthenticated'], [403, 'forbidden'], [429, 'rateLimited'], [503, 'server']] as const)('retains HTTP %s when rejecting malformed commit metadata', async (status, kind) => {
  const failure = await requestFailure(status, '{"errors":[{"message":"refused"}],"extensions":{"golem":{"commit":"INVALID"}}}', { 'Retry-After': '9' })
  expect(failure).toBeInstanceOf(GolemProtocolError)
  expect(classifyGolemError(failure).kind).toBe(kind)
  if (status === 429) expect(classifyGolemError(failure).retryAfterMs).toBe(9000)
})
