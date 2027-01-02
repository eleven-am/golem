import { randomUUID } from 'node:crypto'
import { afterEach, expect, expectTypeOf, it, vi } from 'vitest'
import { initGraphQLTada } from 'gql.tada'
import { classifyGolemError } from '@eleven-am/golem-client'
import { GolemProvider, useGolemStatus, useGolemQuery, useGolemStaticQuery, useGolemInfiniteQuery, useGolemStaticInfiniteQuery, useGolemContinuationQuery, useGolemStaticContinuationQuery } from '../src/index.js'
import type { introspection } from './fixtures/objects.introspection.js'
import { screen, until, UPDATE_POST, type Screen } from './harness.js'

const graphql = initGraphQLTada<{ introspection: introspection; scalars: { UUID: string } }>()
const USERS = graphql(`query SelectedUsers($first: Int!) { users(first: $first) { items { id name } } }`)

function selectedTypeChecks() {
  const query = useGolemQuery(USERS, { first: 2 }, { select: (data) => data.users.items.map((user) => user.name), enabled: false })
  const fixed = useGolemStaticQuery(USERS, { first: 2 }, { select: (data) => data.users.items.length })
  const infinite = useGolemInfiniteQuery(USERS, { first: 2 }, { select: (data) => data.pages.flatMap((page) => page.users.items) })
  const staticInfinite = useGolemStaticInfiniteQuery(USERS, { first: 2 }, { select: (data) => data.pages.length })
  const continuation = useGolemContinuationQuery(USERS, { first: 2 }, { select: (data) => data.pages.length })
  const staticContinuation = useGolemStaticContinuationQuery(USERS, { first: 2 }, { select: (data) => data.pages.length })
  expectTypeOf(query.data).toEqualTypeOf<Array<string | null> | undefined>()
  expectTypeOf(fixed.data).toEqualTypeOf<number | undefined>()
  expectTypeOf(infinite.data?.[0]?.name).toEqualTypeOf<string | null | undefined>()
  expectTypeOf(staticInfinite.data).toEqualTypeOf<number | undefined>()
  expectTypeOf(continuation.data).toEqualTypeOf<number | undefined>()
  expectTypeOf(staticContinuation.data).toEqualTypeOf<number | undefined>()
}
void selectedTypeChecks

const LIST = 'query($t: String!) { posts(where: { title: { contains: $t } }, orderBy: [{title: asc}]) { items { id title } } }'
type Rows = { posts: { items: Array<{ id: string; title: string }> } }
const selectTitles = vi.fn((data: unknown) => (data as Rows).posts.items.map((post) => post.title))
const selectCount = vi.fn((data: unknown) => (data as Rows).posts.items.length)

function useTitles(token: string) { return useGolemQuery(LIST, { t: token }, { select: selectTitles }).data ?? [] }
function Titles({ token }: { token: string }) { const titles = useTitles(token); return <p data-titles>{titles.join(',')}</p> }
function useCount(token: string) { return useGolemQuery(LIST, { t: token }, { select: selectCount }).data }
function Count({ token }: { token: string }) { const count = useCount(token); return <p data-count>{count}</p> }

const open: Screen[] = []
afterEach(async () => { vi.restoreAllMocks(); for (const one of open.splice(0)) await one.close() })

it('shares a live stream across distinct selects and maps pushed snapshots', async () => {
  const one = await screen()
  open.push(one)
  const token = `selected-${randomUUID()}`
  const id = await one.createPost(`${token}-first`)
  const subscribe = vi.spyOn(one.client.transport, 'subscribe')
  one.render(<GolemProvider client={one.client}><Titles token={token} /><Count token={token} /></GolemProvider>)
  await until(() => one.container.querySelector('[data-titles]')?.textContent === `${token}-first`)
  expect(one.container.querySelector('[data-count]')?.textContent).toBe('1')
  expect(subscribe).toHaveBeenCalledTimes(1)
  const before = selectTitles.mock.calls.length
  await one.run(UPDATE_POST, { id, data: { title: { set: `${token}-changed` } } })
  await until(() => one.container.querySelector('[data-titles]')?.textContent === `${token}-changed`)
  expect(selectTitles.mock.calls.length).toBeGreaterThan(before)
  expect(subscribe).toHaveBeenCalledTimes(1)
})

const REFUSED = `{ post(where: { ID: "00000000-0000-0000-0000-000000000001" }) { ${Array.from({ length: 2050 }, (_, index) => `f${index}:title`).join(' ')} } }`

function useRefusedQuery() {
  const query = useGolemQuery(REFUSED)
  const status = useGolemStatus(REFUSED)
  return { failed: status?.state === 'FAILED', error: query.isError, kind: query.error === null ? '' : classifyGolemError(query.error).kind }
}
function RefusedQuery() { const view = useRefusedQuery(); return <p data-refused>{`${view.failed}:${view.error}:${view.kind}`}</p> }

it('surfaces a real server refusal before the first live snapshot', async () => {
  const one = await screen()
  open.push(one)
  one.render(<GolemProvider client={one.client}><RefusedQuery /></GolemProvider>)
  await until(() => one.container.querySelector('[data-refused]')?.textContent === 'true:true:limit', 15000, 'typed live refusal')
})

const PAGED = 'query($t: String!, $first: Int!) { posts(where: { title: { contains: $t } }, orderBy: [{id: asc}], first: $first) { items { id title } } }'

function useSelectedPages(token: string) {
  const query = useGolemInfiniteQuery(PAGED, { t: token, first: 2 }, { select: (data) => data.pages.flatMap((page) => (page as Rows).posts.items.map((post) => post.title)) })
  return { titles: query.data ?? [], more: query.hasNextPage, next: () => { void query.fetchNextPage() } }
}
function SelectedPages({ token }: { token: string }) {
  const view = useSelectedPages(token)
  return <section><p data-pages>{view.titles.join(',')}</p><button disabled={!view.more} onClick={view.next}>more</button></section>
}

it('keeps cursor paging and pushed updates when an infinite selector flattens pages', async () => {
  const one = await screen()
  open.push(one)
  const token = `pages-${randomUUID()}`
  const ids = [await one.createPost(`${token}-first`), await one.createPost(`${token}-second`), await one.createPost(`${token}-third`)]
  one.render(<GolemProvider client={one.client}><SelectedPages token={token} /></GolemProvider>)
  const titles = () => one.container.querySelector('[data-pages]')?.textContent?.split(',') ?? []
  await until(() => titles().length === 2)
  one.container.querySelector<HTMLButtonElement>('button')?.click()
  await until(() => titles().length === 3)
  expect(new Set(titles())).toEqual(new Set([`${token}-first`, `${token}-second`, `${token}-third`]))
  await one.run(UPDATE_POST, { id: ids[0], data: { title: { set: `${token}-changed` } } })
  await until(() => titles().includes(`${token}-changed`))
  expect(titles()).toHaveLength(3)
})
