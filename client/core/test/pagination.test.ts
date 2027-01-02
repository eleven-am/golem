import { randomUUID } from 'node:crypto'
import { InfiniteQueryObserver, type InfiniteData } from '@tanstack/query-core'
import { afterEach, describe, expect, it } from 'vitest'
import { DocumentAnalyzer, GolemError, golemLiveContinuationQuery } from '../src/index.js'
import { DELETE_POST, until, world, type World } from './harness/live.js'
import { collector, manifest } from './harness/social.js'

const PAGED =
  'query($t: String!, $first: Int!) { posts(where: { title: { contains: $t }, published: { equals: true } }, orderBy: [{ title: asc }], first: $first) { items { title } } }'

const CREATE_TAG = 'mutation($data: TagCreateInput!) { createTag(data: $data) { id name } }'
const CREATE_POST_TAG = 'mutation($data: PostTagCreateInput!) { createPostTag(data: $data) { postID tagName } }'
const POST_TAGS = 'query($p: String!, $first: Int!, $after: String) { postTags(where: { tagName: { startsWith: $p } }, orderBy: [{ postID: asc }, { tagName: asc }], first: $first, after: $after) { items { postID tagName } next } }'

type Page = { posts: { items: Array<{ id: string; title: string }> } }

const open: World[] = []

afterEach(async () => {
  for (const one of open.splice(0)) {
    await one.close()
  }
})

const analyzer = new DocumentAnalyzer(manifest)

const token = () => `pg${randomUUID().slice(0, 6)}`

async function fresh(): Promise<World> {
  const created = await world()
  open.push(created)
  return created
}

function paged(w: World, tag: string, first: number) {
  const analysis = analyzer.analyze(PAGED)
  const variables = { t: tag, first }
  const options = w.live.continuationOptions(analysis, variables)
  const plan = golemLiveContinuationQuery(analysis, variables, manifest)
  const observer = new InfiniteQueryObserver<Page, Error, InfiniteData<Page, unknown>, readonly unknown[], unknown>(w.queryClient, options as never)
  const stop = observer.subscribe(() => undefined)
  return {
    analysis,
    variables,
    observer,
    stop,
    titles: () => (observer.getCurrentResult().data?.pages ?? []).flatMap((page) => page.posts.items.map((row) => row.title)),
    shape: () => (observer.getCurrentResult().data?.pages ?? []).map((page) => page.posts.items.map((row) => row.title)),
    calls: () => w.gate.calls.filter((call) => call.query === plan.requestFor(null).query || call.query === plan.requestFor('next').query),
  }
}

const SEED_EVENTS = 'subscription($t: String!) { postEvents(where: { title: { contains: $t } }) { type } }'

async function seed(w: World, tag: string, names: string[]): Promise<Map<string, string>> {
  const seen = collector()
  const stop = w.direct.subscribe({ query: SEED_EVENTS, variables: { t: tag } }, seen.handlers)
  await seen.until(() => seen.acks() === 1)
  const ids = new Map<string, string>()
  for (const name of names) {
    ids.set(name, await w.createPost(`${tag}-${name}`))
  }
  await seen.until(() => seen.events.length === names.length)
  stop()
  return ids
}

const named = (tag: string, ...names: string[]) => names.map((name) => `${tag}-${name}`)

describe('infinite query on the real social server', () => {
  it('pages forward with the server\'s opaque continuation', async () => {
    const w = await fresh()
    const tag = token()
    await seed(w, tag, ['1', '2', '3', '4', '5', '6', '7'])
    const view = paged(w, tag, 3)
    await until(() => view.titles().length === 3)
    expect(view.observer.getCurrentResult().hasNextPage).toBe(true)
    await view.observer.fetchNextPage()
    await view.observer.fetchNextPage()
    expect(view.shape()).toEqual([named(tag, '1', '2', '3'), named(tag, '4', '5', '6'), named(tag, '7')])
    expect(view.observer.getCurrentResult().hasNextPage).toBe(false)
    const continuations = view.calls().filter((call) => call.variables?.golemAfter !== undefined)
    const pageParams = view.observer.getCurrentResult().data?.pageParams ?? []
    expect(continuations.map((call) => call.variables)).toEqual([
      { t: tag, first: 3, golemAfter: pageParams[1] },
      { t: tag, first: 3, golemAfter: pageParams[2] },
    ])
    expect(typeof pageParams[1]).toBe('string')
    expect(typeof pageParams[2]).toBe('string')
    view.stop()
  })

  it('keeps membership after a create that sorts into the first page', async () => {
    const w = await fresh()
    const tag = token()
    await seed(w, tag, ['2', '3', '4', '5', '6', '7'])
    const view = paged(w, tag, 3)
    await until(() => view.titles().length === 3)
    await view.observer.fetchNextPage()
    expect(view.shape()).toEqual([named(tag, '2', '3', '4'), named(tag, '5', '6', '7')])
    await w.createPost(`${tag}-1`)
    await until(() => view.titles().includes(`${tag}-1`))
    await until(() => view.observer.getCurrentResult().isFetching === false)
    expect(view.shape()).toEqual([named(tag, '1', '2', '3'), named(tag, '4', '5', '6')])
    expect(view.observer.getCurrentResult().hasNextPage).toBe(true)
    await view.observer.fetchNextPage()
    expect(view.titles()).toEqual(named(tag, '1', '2', '3', '4', '5', '6', '7'))
    view.stop()
  })

  it('keeps membership after a create that sorts into the second page', async () => {
    const w = await fresh()
    const tag = token()
    await seed(w, tag, ['1', '2', '3', '5', '6', '7'])
    const view = paged(w, tag, 3)
    await until(() => view.titles().length === 3)
    await view.observer.fetchNextPage()
    await w.createPost(`${tag}-4`)
    await until(() => view.titles().includes(`${tag}-4`))
    await until(() => view.observer.getCurrentResult().isFetching === false)
    expect(view.shape()).toEqual([named(tag, '1', '2', '3'), named(tag, '4', '5', '6')])
    await view.observer.fetchNextPage()
    expect(view.titles()).toEqual(named(tag, '1', '2', '3', '4', '5', '6', '7'))
    view.stop()
  })

  it('refreshes both pages when a row leaves the first page', async () => {
    const w = await fresh()
    const tag = token()
    const ids = await seed(w, tag, ['1', '2', '3', '4', '5', '6', '7'])
    const view = paged(w, tag, 3)
    await until(() => view.titles().length === 3)
    await view.observer.fetchNextPage()
    await w.updatePost(ids.get('2') ?? '', { published: { set: false } })
    await until(() => view.titles().length === 6 && !view.titles().includes(`${tag}-2`))
    expect(view.shape()).toEqual([named(tag, '1', '3', '4'), named(tag, '5', '6', '7')])
    expect(view.observer.getCurrentResult().hasNextPage).toBe(false)
    view.stop()
  })

  it('removes a deleted row from the second page and keeps its page neighbours', async () => {
    const w = await fresh()
    const tag = token()
    const ids = await seed(w, tag, ['1', '2', '3', '4', '5', '6', '7'])
    const view = paged(w, tag, 3)
    await until(() => view.titles().length === 3)
    await view.observer.fetchNextPage()
    await w.run(DELETE_POST, { id: ids.get('4') })
    await until(() => view.titles().length === 6 && !view.titles().includes(`${tag}-4`))
    await until(() => view.observer.getCurrentResult().isFetching === false)
    expect(view.titles()).toEqual(named(tag, '1', '2', '3', '5', '6', '7'))
    view.stop()
  })

  it('ends an exact multiple when a live refresh removes the last continuation', async () => {
    const w = await fresh()
    const tag = token()
    const ids = await seed(w, tag, ['1', '2', '3', '4', '5', '6', '7'])
    const view = paged(w, tag, 3)
    await until(() => view.titles().length === 3)
    await view.observer.fetchNextPage()
    expect(view.observer.getCurrentResult().hasNextPage).toBe(true)
    await w.updatePost(ids.get('5') ?? '', { published: { set: false } })
    await until(() => view.titles().length === 6 && !view.titles().includes(`${tag}-5`))
    expect(view.titles()).toEqual(named(tag, '1', '2', '3', '4', '6', '7'))
    expect(view.observer.getCurrentResult().hasNextPage).toBe(false)
    view.stop()
  })

  it('does not lose the next page when a landing page drops a row deleted while it was in flight', async () => {
    const w = await fresh()
    const tag = token()
    const ids = await seed(w, tag, ['1', '2', '3', '4', '5', '6', '7'])
    const view = paged(w, tag, 3)
    await until(() => view.titles().length === 3)
    const before = view.calls().length
    w.gate.hold()
    const delivered = w.deliveries()
    const loading = view.observer.fetchNextPage()
    await until(() => view.calls().length > before)
    await w.run(DELETE_POST, { id: ids.get('5') })
    await until(() => w.deliveries() > delivered)
    w.gate.release()
    await loading
    await until(() => view.observer.getCurrentResult().isFetching === false)
    await until(() => view.titles().length === 6)
    expect(view.titles()).toEqual(named(tag, '1', '2', '3', '4', '6', '7'))
    expect(view.observer.getCurrentResult().hasNextPage).toBe(false)
    view.stop()
  })

  it('returns the server typed error for first past the page maximum', async () => {
    const w = await fresh()
    const view = paged(w, token(), 501)
    await until(() => view.observer.getCurrentResult().status === 'error')
    const error = view.observer.getCurrentResult().error
    expect(error).toBeInstanceOf(GolemError)
    const typed = error as GolemError
    expect(typed.code).toBe('BAD_USER_INPUT')
    expect(typed.extensions).toMatchObject({ reason: 'INVALID_VALUE', argument: 'first', min: 1, max: 499 })
    view.stop()
  })

  it('continues a generated page with a compound primary key', async () => {
    const w = await fresh()
    const tag = token()
    const post = await w.createPost(`${tag}-host`)
    const names = ['a', 'b', 'c', 'd', 'e'].map((suffix) => `pg-${tag}-${suffix}`)
    for (const name of names) {
      await w.run(CREATE_TAG, { data: { name } })
      await w.run(CREATE_POST_TAG, { data: { post: { connect: { ID: post } }, tag: { connect: { Name: name } } } })
    }
    const p = `pg-${tag}`
    type Tags = { postTags: { items: Array<{ postID: string; tagName: string }>; next: string | null } }
    const first = await w.run<Tags>(POST_TAGS, { p, first: 2 })
    expect(first.postTags.items.map((row) => row.tagName)).toEqual(names.slice(0, 2))
    expect(typeof first.postTags.next).toBe('string')
    const second = await w.run<Tags>(POST_TAGS, { p, first: 2, after: first.postTags.next })
    expect(second.postTags.items.map((row) => row.tagName)).toEqual(names.slice(2, 4))
  })
})
