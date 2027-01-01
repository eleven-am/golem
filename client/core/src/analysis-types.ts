import type { DocumentNode } from 'graphql'
import type { GolemNotLiveError } from './errors.js'
import type { SubscriptionRequest } from './session.js'

export interface StreamPlan {
  readonly kind?: 'rows'
  readonly key: string
  readonly model: string
  readonly eventsRoot: string
  readonly patchable: boolean
  readonly derived: boolean
  readonly scope: 'exact' | 'policy-only'
  readonly paths: ReadonlyArray<string>
  readonly query: string
  readonly variableNames: ReadonlyArray<string>
}

export interface OperationInvalidationPlan {
  readonly kind: 'invalidation'
  readonly key: string
  readonly query: string
  readonly variableNames: ReadonlyArray<string>
  // Deliberately no row identity, patch scope or returned-model dependency.
  readonly model?: never
  readonly eventsRoot?: never
  readonly patchable?: never
  readonly derived?: never
  readonly scope?: never
  readonly paths?: never
}
export type LivePlan = StreamPlan | OperationInvalidationPlan

export interface ReadDependencies {
  readonly models: ReadonlyArray<string>
  // Opaque resolvers may depend on facts absent from the public manifest.
  readonly opaque: boolean
}

export interface DocumentAnalysis {
  readonly dependencies: ReadDependencies
  readonly document: DocumentNode
  readonly query: string
  readonly streams: ReadonlyArray<LivePlan>
  readonly nullableRoots: ReadonlySet<string>
  readonly notLive: ReadonlyArray<GolemNotLiveError>
  readonly live: boolean
}

// Static requests validate the same document vocabulary without broadening
// model projections for live row identity/version bookkeeping.
export interface StaticDocumentAnalysis {
  readonly dependencies: ReadDependencies
  readonly mode: 'static'
  readonly document: DocumentNode
  readonly query: string
}

export function assertLive(analysis: DocumentAnalysis): void {
  const first = analysis.notLive[0]
  if (first !== undefined) {
    throw first
  }
}

export function streamRequest(stream: LivePlan, variables: Readonly<Record<string, unknown>> = {}): SubscriptionRequest {
  const picked: Record<string, unknown> = {}
  for (const name of stream.variableNames) {
    if (name in variables) {
      picked[name] = variables[name]
    }
  }
  return { query: stream.query, variables: picked }
}
