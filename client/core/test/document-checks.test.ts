import { graphql } from 'gql.tada'
import { describe, expect, it } from 'vitest'
import {
  analyzeMutation, DocumentAnalyzer, GolemConfigurationError, golemContinuationQuery, golemInfiniteQuery, golemLiveContinuationQuery,
  prepareDocumentChecks, streamRequest,
} from '../src/index.js'
import { socialManifest } from './fixtures/manifests.js'
import { continuationManifest } from './fixtures/continuation.js'

const query = 'query Posts($take: Int!) { posts(take: $take) { title } }'

describe('document check request preparation', () => {
  it('uses the same live read and stream requests as the runtime with inferred documents', () => {
    const document = graphql(query)
    const variables = { take: 3 }
    const analysis = new DocumentAnalyzer(socialManifest).analyze(document)
    const batch = prepareDocumentChecks(socialManifest, [{ name: 'Posts', document, variables }])
    expect(batch.formatVersion).toBe(1)
    expect(batch.contract).toBe(socialManifest.contract)
    expect(batch.cases).toEqual([
      { name: 'Posts/read', query: analysis.query, variables },
      ...analysis.streams.map((stream, index) => ({ name: `Posts/stream/${index}`, ...streamRequest(stream, variables) })),
    ])
    expect(batch.cases[0]?.query).toContain('_version')
    expect(batch.cases[0]?.query).toContain('__typename')
    expect(batch.cases[0]?.query).toContain('id')
    expect(JSON.parse(JSON.stringify(batch))).toEqual(batch)
  })

  it('preserves the static projection and snapshots JSON variables', () => {
    const variables = { take: 2, unused: undefined }
    const batch = prepareDocumentChecks(socialManifest, [{ name: 'Static', mode: 'static', document: query, variables }])
    const analysis = new DocumentAnalyzer(socialManifest).analyzeStatic(query)
    expect(batch.cases).toEqual([{ name: 'Static/read', query: analysis.query, variables: { take: 2 } }])
    expect(batch.cases[0]?.query).not.toContain('_version')
    variables.take = 9
    expect(batch.cases[0]?.variables).toEqual({ take: 2 })
  })

  it('uses the existing cursor planner for both infinite modes and supplied pages', () => {
    const variables = { take: 2 }
    const cursor = { ID: '00000000-0000-0000-0000-000000000001' }
    const analysis = new DocumentAnalyzer(socialManifest).analyze(query)
    const plan = golemInfiniteQuery(analysis, variables, socialManifest)
    for (const mode of ['infinite', 'staticInfinite'] as const) {
      const batch = prepareDocumentChecks(socialManifest, [{ name: mode, mode, document: query, variables, pageParams: [cursor] }])
      expect(batch.cases.slice(0, 2)).toEqual([
        { name: `${mode}/read`, ...plan.requestFor(null) },
        { name: `${mode}/page/0`, ...plan.requestFor(cursor) },
      ])
      expect(batch.cases.length).toBe(mode === 'infinite' ? 2 + analysis.streams.length : 2)
    }
  })

  it('uses the continuation planner and includes injected next metadata', () => {
    const document = 'query Feed($seed: Int!) { homeFeed(seed: $seed, take: 25) { items { index } } }'
    const variables = { seed: 7 }
    const analysis = new DocumentAnalyzer(continuationManifest).analyzeStatic(document)
    const plan = golemContinuationQuery(analysis, variables, continuationManifest)
    const batch = prepareDocumentChecks(continuationManifest, [{ name: 'Feed', mode: 'staticContinuation', document, variables, pageParams: ['representative-token'] }])
    expect(batch.cases).toEqual([
      { name: 'Feed/read', ...plan.requestFor(null) },
      { name: 'Feed/page/0', ...plan.requestFor('representative-token') },
    ])
    expect(batch.cases[0]?.query).toContain('_golemNext: next')
  })

  it('prepares live continuation reads, representative pages and operation invalidations', () => {
    const manifest = {
      ...continuationManifest,
      requiredCapabilities: ['operation-invalidation-v1'],
      roots: { homeFeed: { ...continuationManifest.roots.homeFeed, invalidation: { kind: 'operation' as const, subscriptionField: 'homeFeedChanges' } } },
    }
    const document = 'query Feed($seed: Int!) { homeFeed(seed: $seed, take: 25) { items { index } } }'
    const variables = { seed: 7 }
    const analysis = new DocumentAnalyzer(manifest).analyze(document)
    const plan = golemLiveContinuationQuery(analysis, variables, manifest)
    const batch = prepareDocumentChecks(manifest, [{ name: 'Feed', mode: 'continuation', document, variables, pageParams: ['next'] }])
    expect(batch.cases).toEqual([
      { name: 'Feed/read', ...plan.requestFor(null) },
      { name: 'Feed/page/0', ...plan.requestFor('next') },
      ...analysis.streams.map((stream, index) => ({ name: `Feed/stream/${index}`, ...streamRequest(stream, variables) })),
    ])
    expect(batch.cases.some((item) => item.query.includes('homeFeedChanges'))).toBe(true)
  })

  it('uses mutation analysis without inventing read identity projections or subscriptions', () => {
    const document = 'mutation { deletePost(where: { id: "00000000-0000-0000-0000-000000000001" }) { id } }'
    const batch = prepareDocumentChecks(socialManifest, [{ name: 'Delete', mode: 'mutation', document }])
    expect(batch.cases).toEqual([{ name: 'Delete/mutation', query: analyzeMutation(document, socialManifest).query, variables: {} }])
  })

  it('refuses empty catalogs, duplicate names, missing pages and non-JSON inputs', () => {
    expect(() => prepareDocumentChecks(socialManifest, [])).toThrow(GolemConfigurationError)
    for (const name of ['', ' ']) expect(() => prepareDocumentChecks(socialManifest, [{ name, document: query }])).toThrow(GolemConfigurationError)
    expect(() => prepareDocumentChecks(socialManifest, [{ name: 'A', document: query }, { name: 'A', document: query }])).toThrow(GolemConfigurationError)
    expect(() => prepareDocumentChecks(socialManifest, [{ name: 'A', mode: 'infinite', document: query, variables: { take: 2 }, pageParams: [] }])).toThrow(GolemConfigurationError)
    expect(() => prepareDocumentChecks(socialManifest, [{ name: 'A', document: query, variables: { take: 2n } }])).toThrow(GolemConfigurationError)
  })
})
