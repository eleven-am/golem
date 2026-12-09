import type { DocumentNode } from 'graphql'
import type { Query, QueryClient } from '@tanstack/query-core'
import { DocumentAnalyzer } from './analysis.js'
import { GolemConfigurationError } from './errors.js'
import { readGolemMeta, type GolemQueryMeta, type GolemStaticQueryMeta } from './live.js'
import type { ClientManifest } from './manifest.js'
import type { SessionStamp, SessionState } from './session-state.js'

export interface GolemInvalidationFilters {
  readonly static?: boolean
  readonly models?: ReadonlyArray<string>
  readonly document?: DocumentNode | string
}

interface ReadInvalidationContext {
  readonly queryClient: QueryClient
  readonly session: SessionState
  readonly stamp: SessionStamp
  readonly manifest: ClientManifest
  readonly confirmedUnscopedCommit?: boolean
}

function matchesRead(meta: GolemQueryMeta | GolemStaticQueryMeta, filters: GolemInvalidationFilters, analyzer: DocumentAnalyzer | undefined): boolean {
  if (filters.static !== undefined && (meta.mode === 'static') !== filters.static) return false
  const dependencies = meta.analysis.dependencies
  const models = filters.models
  if (models !== undefined && !dependencies.opaque && !dependencies.models.some((model) => models.includes(model))) return false
  if (filters.document === undefined || analyzer === undefined) return true
  const analysis = 'mode' in meta.analysis && meta.analysis.mode === 'static' ? analyzer.analyzeStatic(filters.document) : analyzer.analyze(filters.document)
  return meta.analysis.query === analysis.query
}

function selectedReads(queryClient: QueryClient, manifest: ClientManifest, filters: GolemInvalidationFilters): Query[] {
  for (const model of filters.models ?? []) {
    if (!Object.hasOwn(manifest.models, model)) throw new GolemConfigurationError(`unknown Golem model ${model}`)
  }
  if (filters.models?.length === 0) return []
  const analyzer = filters.document === undefined ? undefined : new DocumentAnalyzer(manifest)
  return queryClient.getQueryCache().getAll().filter((query) => {
    const meta = readGolemMeta(query)
    return meta !== undefined && matchesRead(meta, filters, analyzer)
  })
}

export function invalidateGolemReads(context: ReadInvalidationContext, filters: GolemInvalidationFilters): Promise<void> {
  const { queryClient, session, stamp, manifest } = context
  if (!session.current(stamp)) return Promise.resolve()
  const selected = selectedReads(queryClient, manifest, filters)
  const pending: Array<Promise<void>> = []
  for (const query of selected) {
    if (!session.current(stamp)) break
    if (queryClient.getQueryCache().find({ queryKey: query.queryKey, exact: true }) !== query) continue
    const meta = readGolemMeta(query)
    if (context.confirmedUnscopedCommit && meta?.mode !== 'static' && meta?.observesCommit?.(query)) continue
    meta?.invalidate(query)
    if (!session.current(stamp)) break
    pending.push(queryClient.invalidateQueries({ queryKey: query.queryKey, exact: true, predicate: (candidate) => candidate === query && session.current(stamp) }))
  }
  return Promise.all(pending).then(() => undefined)
}
