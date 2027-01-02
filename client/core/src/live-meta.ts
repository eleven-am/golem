import type { Query } from '@tanstack/query-core'
import type { DocumentAnalysis, StaticDocumentAnalysis } from './analysis-types.js'

export interface GolemQueryMeta {
  readonly mode?: never
  readonly observesCommit?: (query: Query) => boolean
  readonly invalidate: (query: Query) => void
  readonly analysis: DocumentAnalysis
  readonly variables: Readonly<Record<string, unknown>>
  readonly continuation?: true
}

export interface GolemStaticQueryMeta {
  readonly mode: 'static'
  readonly invalidate: (query: Query) => void
  readonly analysis: DocumentAnalysis | StaticDocumentAnalysis
  readonly variables: Readonly<Record<string, unknown>>
  readonly continuation?: true
}

export function readGolemMeta(query: Query): GolemQueryMeta | GolemStaticQueryMeta | undefined {
  const meta = query.meta?.golem
  if (typeof meta !== 'object' || meta === null || !('invalidate' in meta) || typeof meta.invalidate !== 'function') return undefined
  return meta as GolemQueryMeta | GolemStaticQueryMeta
}

export function readMeta(query: Query): GolemQueryMeta | undefined {
  const meta = readGolemMeta(query)
  return meta?.mode === 'static' ? undefined : meta
}
