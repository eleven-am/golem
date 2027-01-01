import { CancelledError, replaceEqualDeep, type Query, type QueryCacheNotifyEvent, type QueryClient, type QueryFunction, type QueryFunctionContext, type QueryKey, type QueryPersister } from '@tanstack/query-core'
import { BREAK, visit } from 'graphql'
import { assertLive, streamRequest, type DocumentAnalysis, type StaticDocumentAnalysis, type LivePlan, type StreamPlan } from './analysis.js'
import { Coalescer, COALESCE_MAX_WAIT_MS, COALESCE_WINDOW_MS } from './coalescer.js'
import { GolemConfigurationError, GolemNotFoundError, GolemProtocolError, GolemError, classifyGolemError } from './errors.js'
import type { ClientManifest } from './manifest.js'
import { applyRemoval, decideUpdate, EMPTY_MERGE_STATE, noteChange, parseVersion, resolveResponse, type MergeState } from './merge.js'
import { backoffDelay } from './protocol.js'
import { golemContinuationQuery, golemInfiniteQuery, golemLiveContinuationQuery, type ContinuationPageParam, type ContinuationQueryPlan, type Cursor, type PageSpec } from './pagination.js'
import { Patcher, type EventIdentity, type RowKey } from './patcher.js'
import type { StreamEnd, StreamHandlers, SubscriptionRequest } from './session.js'
import { sessionState, type SessionStamp, type SessionState } from './session-state.js'
import type { ExecuteRequest } from './transport.js'

export const CLOSE_GRACE_MS = 1000
export const STABLE_STREAM_MS = 10_000
// A fixed leading deadline survives replacement streams. Unlike a trailing
// debounce, sustained writes cannot postpone reopening forever. These values
// are provisional pending real workload measurement; normal network backoff
// remains separate. Once replacement acknowledgements arrive, recovery fetches
// immediately: the ordinary event coalescer cannot extend this 300 ms bound
// (excluding acknowledgement/network time).
export const RECOVERY_COOLDOWN_MS = 250
export const RECOVERY_JITTER_MS = 50

export const SubscriptionCode = {
  Cancelled: 'GOLEM_SUBSCRIPTION_CANCELLED',
  Resync: 'GOLEM_SUBSCRIPTION_RESYNC',
  Overflow: 'GOLEM_SUBSCRIPTION_OVERFLOW',
  Revalidation: 'GOLEM_SUBSCRIPTION_REVALIDATION',
  Forbidden: 'GOLEM_SUBSCRIPTION_FORBIDDEN',
  Limit: 'GOLEM_SUBSCRIPTION_LIMIT',
  SourceClosed: 'GOLEM_SUBSCRIPTION_SOURCE_CLOSED',
} as const

export const REASON_DEPENDENCY_CHANGED = 'DEPENDENCY_CHANGED'

export type LiveState = 'CONNECTING' | 'LIVE' | 'RECOVERING' | 'LIMIT' | 'FORBIDDEN' | 'NOT_FOUND' | 'FAILED'

export type LiveStatus =
  | { readonly state: 'FAILED'; readonly error: Error }
  | { readonly state: Exclude<LiveState, 'FAILED'>; readonly error: Error | undefined }

export interface GolemQueryMeta {
  readonly mode?: never
  readonly observesCommit?: (query: Query) => boolean
  readonly invalidate: (query: Query) => void
  readonly analysis: DocumentAnalysis
  readonly variables: Readonly<Record<string, unknown>>
  readonly pagination?: PageSpec
  readonly continuation?: true
}

export interface GolemStaticQueryMeta {
  readonly mode: 'static'
  readonly invalidate: (query: Query) => void
  readonly analysis: DocumentAnalysis | StaticDocumentAnalysis
  readonly variables: Readonly<Record<string, unknown>>
  readonly continuation?: true
}

export interface LiveTransport {
  execute<T = unknown>(request: ExecuteRequest): Promise<T>
  subscribe(request: SubscriptionRequest, handlers: StreamHandlers): () => void
  renew(): void
}

export interface LiveSyncOptions {
  readonly queryClient: QueryClient
  readonly transport: LiveTransport
  readonly manifest: ClientManifest
  readonly clock?: () => number
  readonly closeGraceMs?: number
  readonly windowMs?: number
  readonly maxWaitMs?: number
  readonly random?: () => number
}

export interface GolemReadExecutionOptions {
  readonly persister?: QueryPersister
}

export interface GolemReadPersister<TPageParam = never> {
  <TQueryKey extends QueryKey>(queryFn: QueryFunction<unknown, TQueryKey, TPageParam>, context: QueryFunctionContext<TQueryKey>, query: Query): Promise<unknown>
}

type StreamPhase = 'opening' | 'live' | 'limit' | 'forbidden' | 'failed' | 'closed'

interface StreamState {
  readonly plan: LivePlan
  phase: StreamPhase
  acked: boolean
  ackedAt: number
  attempt: number
  generation: number
  stop: (() => void) | undefined
  timer: ReturnType<typeof setTimeout> | undefined
}

interface QueryRecovery { generation: number }

interface ManagedRead {
  readonly query: Query
  readonly session: SessionStamp
  readonly recovery: QueryRecovery
  readonly generation: number
  readonly live?: { readonly entry: Entry | undefined; response: unknown }
  failure?: { readonly error: Error; readonly generation: number }
}

interface BorrowedQueryFunction {
  readonly queryFn: QueryFunction
  retire(): Promise<unknown> | undefined
  release(): void
}

interface Entry {
  readonly query: Query
  readonly meta: GolemQueryMeta
  readonly streams: StreamState[]
  readonly coalescer: Coalescer
  readonly waiters: Set<() => void>
  merge: MergeState
  inFlight: number
  derivedStale: boolean
  outage: boolean
  readonly recovery: QueryRecovery
  acceptedGeneration: number | undefined
  recoveryAt: number
  everLive: boolean
  failure: Error | undefined
  notFound: GolemNotFoundError | undefined
  closeTimer: ReturnType<typeof setTimeout> | undefined
  closed: boolean
}

interface ReadStamp {
  readonly auth: object
  readonly recovery?: QueryRecovery
  readonly generation?: number
}

interface EventFrame {
  readonly version: string
  readonly type: string
  readonly id: EventIdentity
  readonly entity: Record<string, unknown> | null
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

function frameOf(plan: StreamPlan, data: unknown): EventFrame {
  const frame = typeof data === 'object' && data !== null ? (data as Record<string, unknown>)[plan.eventsRoot] : undefined
  if (typeof frame !== 'object' || frame === null) {
    throw new GolemProtocolError(`an event frame for ${plan.eventsRoot} carried no ${plan.eventsRoot} object`)
  }
  const { version, type, id, entity } = frame as Record<string, unknown>
  if (typeof version !== 'string' || typeof type !== 'string' || !(typeof id === 'string' || typeof id === 'number' || (typeof id === 'object' && id !== null))) {
    throw new GolemProtocolError(`an event frame for ${plan.eventsRoot} lacks version, type or id`)
  }
  return { version, type, id: id as EventIdentity, entity: typeof entity === 'object' && entity !== null ? (entity as Record<string, unknown>) : null }
}

const SAME_STATUS = (left: LiveStatus, right: LiveStatus): boolean => left.state === right.state && left.error === right.error

export class LiveSync {
  private readonly client: QueryClient
  private readonly transport: LiveTransport
  private readonly patcher: Patcher
  private readonly manifest: ClientManifest
  private readonly clock: () => number
  private readonly closeGraceMs: number
  private readonly windowMs: number
  private readonly maxWaitMs: number
  private readonly random: () => number
  private readonly entries = new Map<string, Entry>()
  private statuses = new Map<string, LiveStatus>()
  private readonly listeners = new Set<() => void>()
  private unsubscribe: (() => void) | undefined
  private readonly stopInvalidations: () => void
  private readonly state: SessionState
  private get authGeneration(): object { return this.state.generation }
  private resetWork: Promise<void> | undefined
  private readonly reads = new WeakMap<object, ReadStamp>()
  private readonly queryRecoveries = new WeakMap<Query, QueryRecovery>()
  private readonly managedReads = new WeakMap<AbortSignal, ManagedRead>()
  private readonly readDelegates = new WeakMap<QueryPersister, QueryPersister | undefined>()

  private queryRecovery(query: Query): QueryRecovery {
    let recovery = this.queryRecoveries.get(query)
    if (recovery === undefined) { recovery = { generation: 0 }; this.queryRecoveries.set(query, recovery) }
    return recovery
  }

  // TanStack invokes structuralSharing immediately before its success dispatch.
  // This also fences the gap after retryer resolution, when cancel() can no
  // longer prevent a queued success. Untagged manual cache writes remain valid.
  readonly structuralSharing = <T>(previous: unknown, next: T): T => {
    this.assertCurrentRead(next, previous)
    const shared = replaceEqualDeep(previous, next)
    this.transferReadStamp(next, shared)
    return shared
  }

  private assertCurrentRead(value: unknown, previous: unknown): void {
    const accepted = new Set<unknown>([previous])
    if (typeof previous === 'object' && previous !== null && 'pages' in previous && Array.isArray(previous.pages) && 'pageParams' in previous && Array.isArray(previous.pageParams)) {
      for (const page of previous.pages) accepted.add(page)
    }
    const check = (candidate: unknown): boolean => {
      if (typeof candidate !== 'object' || candidate === null) return false
      const stamp = this.reads.get(candidate)
      if (stamp === undefined) return false
      // Row removal can fence a pending response while retaining accepted
      // neighbours. Only exact objects still in the cache may retain their
      // older recovery stamp; authentication is always checked.
      if (stamp.auth !== this.authGeneration || stamp.recovery !== undefined && stamp.generation !== stamp.recovery.generation && !accepted.has(candidate)) {
        throw new CancelledError({ silent: true })
      }
      return true
    }
    if (check(value) || typeof value !== 'object' || value === null) return
    // InfiniteQueryBehavior owns the outer container; our query function owns
    // each page. Inspect that single layer, never arbitrary DTO fields/cycles.
    if ('pages' in value && Array.isArray(value.pages) && 'pageParams' in value && Array.isArray(value.pageParams)) {
      for (const page of value.pages) check(page)
    }
  }

  private transferReadStamp(next: unknown, shared: unknown): void {
    const transfer = (source: unknown, target: unknown): void => {
      if (typeof source !== 'object' || source === null || typeof target !== 'object' || target === null) return
      const stamp = this.reads.get(source)
      if (stamp === undefined) {
        // An equal manual cache write has no coordinator provenance; it must
        // not inherit a stale stamp solely through structural sharing either.
        this.reads.delete(target)
        return
      }
      // replaceEqualDeep proves the returned value equals this validated input.
      // Reusing the old container must not reuse its old authorization stamp.
      this.reads.set(target, stamp)
    }
    transfer(next, shared)
    if (typeof next !== 'object' || next === null || typeof shared !== 'object' || shared === null) return
    if ('pages' in next && Array.isArray(next.pages) && 'pageParams' in next && Array.isArray(next.pageParams) && 'pages' in shared && Array.isArray(shared.pages)) {
      for (let index = 0; index < next.pages.length; index++) transfer(next.pages[index], shared.pages[index])
    }
  }

  private stampRead(value: unknown, recovery?: QueryRecovery): void {
    if (typeof value === 'object' && value !== null) {
      this.reads.set(value, { auth: this.authGeneration, recovery, generation: recovery?.generation })
    }
  }

  constructor(options: LiveSyncOptions) {
    this.client = options.queryClient
    this.transport = options.transport
    this.state = sessionState(options.transport, options.manifest)
    this.manifest = options.manifest
    this.patcher = new Patcher(options.manifest)
    this.clock = options.clock ?? (() => performance.now())
    this.closeGraceMs = options.closeGraceMs ?? CLOSE_GRACE_MS
    this.windowMs = options.windowMs ?? COALESCE_WINDOW_MS
    this.maxWaitMs = options.maxWaitMs ?? COALESCE_MAX_WAIT_MS
    this.random = options.random ?? Math.random
    // Read invalidation exists without live observation: static APIs and direct
    // Mutations must use the same recovery/commit fence even while detached.
    this.stopInvalidations = this.client.getQueryCache().subscribe((event) => {
      if (event.type !== 'updated' || readGolemMeta(event.query) === undefined) return
      if (event.action.type === 'invalidate') this.invalidateRead(event.query)
      if (event.action.type === 'success' && !event.action.manual) this.resumeContinuationRefresh(event.query)
    })
    this.state.onReset((adopting) => {
      this.resetWork = Promise.resolve()
      // Recovery is observable immediately, including the interval before
      // discovery completes and replacement subscriptions can be created.
      this.statuses = new Map(this.state.disposed ? [] : this.client.getQueryCache().getAll()
        .filter((query) => this.isGolemRead(query) && query.isActive() && readMeta(query)?.analysis.live)
        .map((query) => [query.queryHash, { state: 'RECOVERING' as const, error: undefined }]))
      const cancellations = this.clearReads(!adopting)
      for (const entry of [...this.entries.values()]) this.closeEntry(entry, true)
      this.transport.renew()
      this.resetWork = Promise.all(cancellations).then(() => undefined)
      this.notify()
    })
    this.state.onReady(() => { void this.resumeSession().catch(() => undefined) })
    this.state.onFailure((error) => {
      const generation = this.authGeneration
      this.resetWork = undefined
      for (const query of this.client.getQueryCache().getAll()) {
        if (generation !== this.authGeneration || this.state.disposed) return
        if (!this.isGolemRead(query) || !query.isActive()) continue
        query.setState({ error, errorUpdatedAt: Date.now(), status: 'error', fetchStatus: 'idle' })
        if (generation !== this.authGeneration || this.state.disposed) return
        if (readMeta(query)?.analysis.live) this.statuses.set(query.queryHash, { state: 'FAILED', error })
      }
      this.notify()
    })
  }

  get started(): boolean {
    return this.unsubscribe !== undefined
  }

  start(): () => void {
    this.state.capture()
    if (this.unsubscribe === undefined) {
      const cache = this.client.getQueryCache()
      this.unsubscribe = cache.subscribe((event) => this.onCacheEvent(event))
      for (const query of cache.getAll()) {
        this.reconcileHold(query)
      }
    }
    return () => this.stop()
  }

  stop(): void {
    this.unsubscribe?.()
    this.unsubscribe = undefined
    for (const entry of [...this.entries.values()]) {
      this.closeEntry(entry)
    }
  }

  dispose(): void {
    this.state.close()
    this.stop()
    this.stopInvalidations()
    this.clearReads()
  }

  // Every Golem read, including static pages, shares this session fence.
  async execute<T = unknown>(request: ExecuteRequest): Promise<T> {
    const owner = request.signal === undefined ? undefined : this.managedReads.get(request.signal)
    const entry = this.state.capture()
    const stamp = await this.state.read(entry)
    await this.resetWork
    if (!this.state.current(stamp)) throw new CancelledError({ silent: true })
    this.assertReadSignal(request.signal, owner)
    let data: T
    try {
      data = await this.transport.execute<T>(request)
    } catch (error) {
      if (!this.state.current(stamp)) throw new CancelledError({ silent: true })
      this.assertReadSignal(request.signal, owner)
      throw error
    }
    if (!this.state.current(stamp)) throw new CancelledError({ silent: true })
    this.assertReadSignal(request.signal, owner)
    if (typeof data !== 'object' || data === null || Array.isArray(data)) throw new GolemProtocolError('a Golem query must return a GraphQL result object')
    this.stampRead(data)
    return data
  }

  resetSession(): Promise<void> {
    this.state.capture()
    this.state.invalidate()
    return this.state.ready().then(() => this.resetWork)
  }

  private async resumeSession(): Promise<void> {
    const generation = this.authGeneration
    const work = this.resetWork
    await work
    if (generation !== this.authGeneration || this.state.disposed) return
    if (this.resetWork === work) this.resetWork = undefined
    if (this.started) {
      for (const query of this.client.getQueryCache().getAll()) {
        const meta = readMeta(query)
        if (query.isActive() && meta?.analysis.live) this.openEntry(query, meta, true)
      }
    }
    void this.client.refetchQueries({ type: 'active', predicate: (query) => this.isGolemRead(query) && readMeta(query) === undefined && query.state.fetchStatus !== 'fetching' }, { cancelRefetch: true, throwOnError: false })
  }

  private isGolemRead(query: Query): boolean {
    return query.queryKey[0] === 'golem'
  }

  private clearQuery(query: Query, cancel = true): Promise<void> {
    const generation = this.authGeneration
    const cancelled = cancel ? query.cancel({ silent: true, revert: false }) : Promise.resolve()
    if (generation !== this.authGeneration) return cancelled
    query.setState({ data: undefined, dataUpdatedAt: 0, dataUpdateCount: 0, error: null, errorUpdatedAt: 0, errorUpdateCount: 0, fetchFailureCount: 0, fetchFailureReason: null, isInvalidated: true, status: 'pending', ...(cancel ? { fetchStatus: 'idle' as const } : {}) })
    return cancelled
  }

  private clearReads(cancel = true): Promise<void>[] {
    const generation = this.authGeneration
    const cancellations: Promise<void>[] = []
    for (const query of this.client.getQueryCache().getAll()) {
      if (generation !== this.authGeneration) break
      if (this.isGolemRead(query)) cancellations.push(this.clearQuery(query, cancel))
    }
    return cancellations
  }

  private expireCredentials(): void {
    this.state.invalidate()
    void this.state.ready().catch(() => undefined)
  }

  private readonly observesCommit = (query: Query): boolean => {
    const entry = this.entries.get(query.queryHash)
    if (this.client.getQueryCache().find({ queryKey: query.queryKey, exact: true }) !== query) return false
    if (entry === undefined || entry.query !== query || !query.isActive() || entry.closed || entry.outage || !entry.everLive || entry.failure !== undefined || entry.notFound !== undefined) return false
    if (entry.streams.length === 0 || !entry.streams.every((stream) => stream.acked && stream.phase === 'live')) return false
    return !entry.meta.analysis.dependencies.opaque || entry.streams.every((stream) => stream.plan.kind === 'invalidation')
  }

  private readonly invalidateRead = (query: Query): void => {
    if (this.state.disposed || readGolemMeta(query) === undefined) return
    if (this.client.getQueryCache().find({ queryKey: query.queryKey, exact: true }) !== query) return
    const generation = this.authGeneration
    const entry = this.entries.get(query.queryHash)
    if (entry !== undefined) {
      this.advanceGeneration(entry)
      entry.coalescer.cancel()
    } else this.queryRecovery(query).generation++
    void query.cancel({ silent: true, revert: false })
    if (generation !== this.authGeneration) return
    query.setState({ isInvalidated: true, fetchStatus: 'idle' })
  }

  private currentContinuationPage(queryKey: readonly unknown[], page: unknown): boolean {
    const query = this.client.getQueryCache().find({ queryKey, exact: true })
    if (query === undefined) return true
    const recovery = this.queryRecovery(query)
    if (typeof page !== 'object' || page === null) return recovery.generation === 0
    const stamp = this.reads.get(page)
    if (stamp === undefined) return recovery.generation === 0
    return stamp.auth === this.authGeneration && stamp.recovery === recovery && stamp.generation === recovery.generation
  }

  private nextContinuationPage(queryKey: readonly unknown[], plan: ContinuationQueryPlan, lastPage: unknown, allPages: readonly unknown[], lastPageParam: ContinuationPageParam, allPageParams: readonly ContinuationPageParam[]): string | undefined {
    if (!this.currentContinuationPage(queryKey, lastPage)) return undefined
    return plan.getNextPageParam(lastPage, allPages, lastPageParam, allPageParams)
  }

  private async fetchContinuation(queryKey: readonly unknown[], parameter: ContinuationPageParam, read: () => Promise<unknown>): Promise<unknown> {
    try {
      return await read()
    } catch (error) {
      if (parameter === null || !(error instanceof GolemError) || error.code !== 'CURSOR_INVALID') throw error
      const query = this.client.getQueryCache().find({ queryKey, exact: true })
      if (query === undefined) throw error
      const stamp = this.state.capture()
      const recovery = this.queryRecovery(query)
      const generation = ++recovery.generation
      void this.clearQuery(query).then(() => {
        if (!this.state.current(stamp) || generation !== recovery.generation || this.client.getQueryCache().find({ queryKey, exact: true }) !== query) return
        void query.fetch(undefined, { cancelRefetch: false }).catch(() => undefined)
      })
      throw new CancelledError({ silent: true })
    }
  }

  private resumeContinuationRefresh(query: Query): void {
    if (this.state.disposed || !readGolemMeta(query)?.continuation || query.state.fetchMeta?.fetchMore === undefined) return
    const data = query.state.data as { pages?: unknown[] } | undefined
    if (data?.pages === undefined || data.pages.length === 0 || this.currentContinuationPage(query.queryKey, data.pages.at(-1))) return
    const stamp = this.state.capture()
    const recovery = this.queryRecovery(query)
    const generation = recovery.generation
    queueMicrotask(() => {
      if (!this.state.current(stamp) || recovery.generation !== generation || this.client.getQueryCache().find({ queryKey: query.queryKey, exact: true }) !== query) return
      void this.client.refetchQueries({ queryKey: query.queryKey, exact: true, type: 'all' }, { cancelRefetch: false, throwOnError: false })
    })
  }

  private handleReadFailure(owner: ManagedRead | undefined, error: unknown, signal: AbortSignal | undefined): void {
    if (owner === undefined) return
    this.assertManagedRead(owner, signal)
    const query = owner.query
    const entry = this.entries.get(query.queryHash)
    if (error instanceof Error && this.requiresReadClear(error)) {
      if (entry !== undefined) this.fail(entry, error, owner)
      else {
        owner.recovery.generation++
        owner.failure = { error, generation: owner.recovery.generation }
        void this.clearQuery(query, false)
      }
    } else if (entry !== undefined) this.clearNotFound(entry)
  }

  private async fetchStatic(queryKey: readonly unknown[], request: ExecuteRequest): Promise<unknown> {
    const query = this.client.getQueryCache().find({ queryKey, exact: true })
    const owner = this.readOwner(query, request.signal)
    if (owner !== undefined) this.assertManagedRead(owner, request.signal)
    const recovery = query === undefined ? undefined : this.queryRecovery(query)
    const generation = recovery?.generation
    try {
      const data = await this.execute(request)
      this.assertCurrentQueryRead(query, recovery, generation, request.signal, owner)
      if (owner !== undefined) this.assertManagedRead(owner, request.signal)
      this.stampRead(data, recovery)
      return data
    } catch (error) {
      this.assertCurrentQueryRead(query, recovery, generation, request.signal, owner)
      this.handleReadFailure(owner, error, request.signal)
      throw error
    }
  }

  private assertReadSignal(signal: AbortSignal | undefined, owner: ManagedRead | undefined): void {
    if (!signal?.aborted) return
    if (owner !== undefined) throw new CancelledError({ silent: true })
    throw signal.reason
  }

  private assertCurrentQueryRead(query: Query | undefined, recovery: QueryRecovery | undefined, generation: number | undefined, signal: AbortSignal | undefined, owner?: ManagedRead): void {
    if (this.state.disposed || generation !== recovery?.generation) throw new CancelledError({ silent: true })
    if (query !== undefined && this.client.getQueryCache().find({ queryKey: query.queryKey, exact: true }) !== query) throw new CancelledError({ silent: true })
    this.assertReadSignal(signal, owner)
  }

  private readOwner(query: Query | undefined, signal: AbortSignal | undefined): ManagedRead | undefined {
    const owner = signal === undefined ? undefined : this.managedReads.get(signal)
    return owner?.query === query ? owner : undefined
  }

  private assertManagedRead(owner: ManagedRead, signal: AbortSignal | undefined): void {
    if (!this.state.current(owner.session) || this.readOwner(owner.query, signal) !== owner) throw new CancelledError({ silent: true })
    this.assertCurrentQueryRead(owner.query, owner.recovery, owner.failure?.generation ?? owner.generation, signal, owner)
    if (owner.failure !== undefined) throw owner.failure.error
  }

  private stampManagedRead(owner: ManagedRead, data: unknown): void {
    this.assertCurrentRead(data, owner.query.state.data)
    this.stampRead(data, owner.recovery)
    if (typeof data === 'object' && data !== null && 'pages' in data && Array.isArray(data.pages) && 'pageParams' in data && Array.isArray(data.pageParams)) {
      for (const page of data.pages) {
        if (typeof page === 'object' && page !== null && !this.reads.has(page)) this.stampRead(page, owner.recovery)
      }
    }
  }

  private async admitManagedRead(owner: ManagedRead, signal: AbortSignal): Promise<void> {
    const entry = owner.live?.entry
    if (entry !== undefined) await this.gate(entry, signal)
    this.assertManagedRead(owner, signal)
    if (entry?.closed) throw new CancelledError({ silent: true })
    if (entry?.streams.some((stream) => stream.phase === 'forbidden')) throw new GolemError({ message: 'the live query is forbidden', extensions: { code: SubscriptionCode.Forbidden } }, false)
    if (entry?.failure !== undefined) throw entry.failure
  }

  private containsManagedResponse(owner: ManagedRead, data: unknown): boolean {
    const response = owner.live?.response
    if (response === undefined) return false
    if (data === response) return true
    return typeof data === 'object' && data !== null && 'pages' in data && Array.isArray(data.pages) && 'pageParams' in data && Array.isArray(data.pageParams) && data.pages.includes(response)
  }

  private retainedManagedResult(owner: ManagedRead, data: unknown): unknown {
    const retained = owner.query.state.data
    const samePages = typeof data === 'object' && data !== null && 'pages' in data && 'pageParams' in data
      && typeof retained === 'object' && retained !== null && 'pages' in retained && 'pageParams' in retained
      && Array.isArray(data.pages) && Array.isArray(data.pageParams)
      && data.pages === retained.pages && data.pageParams === retained.pageParams
    if (retained === undefined || data !== retained && !samePages) throw new GolemProtocolError('a live persister did not produce a current query result')
    this.assertCurrentRead(retained, retained)
    return retained
  }

  private async revalidateManagedResult(owner: ManagedRead, data: unknown, admitted: Promise<unknown> | undefined, queryFn: QueryFunction, context: QueryFunctionContext): Promise<unknown> {
    this.assertManagedRead(owner, context.signal)
    if (owner.live !== undefined) {
      data = await (admitted ?? queryFn(context))
      this.assertManagedRead(owner, context.signal)
      if (!this.containsManagedResponse(owner, data)) {
        return this.retainedManagedResult(owner, data)
      }
    }
    this.stampManagedRead(owner, data)
    return data
  }

  private recordManagedResponse(owner: ManagedRead | undefined, data: unknown): void {
    if (owner?.live === undefined) return
    owner.live.response = data
    if (owner.live.entry !== undefined) owner.live.entry.acceptedGeneration = owner.generation
  }

  private forwardManagedContext(owner: ManagedRead, nativeSignal: AbortSignal, context: QueryFunctionContext): { readonly context: QueryFunctionContext; readonly release?: () => void } {
    this.assertManagedRead(owner, nativeSignal)
    if (this.client.getQueryCache().find({ queryKey: context.queryKey, exact: true }) !== owner.query) {
      throw new GolemConfigurationError('a persister query must target its managed query')
    }
    if (context.signal === nativeSignal) return { context }
    const signal = AbortSignal.any([nativeSignal, context.signal])
    this.managedReads.set(signal, owner)
    const abort = () => {
      if (!nativeSignal.aborted && this.state.current(owner.session) && this.readOwner(owner.query, signal) === owner
        && this.client.getQueryCache().find({ queryKey: owner.query.queryKey, exact: true }) === owner.query) this.invalidateRead(owner.query)
    }
    context.signal.addEventListener('abort', abort, { once: true })
    if (context.signal.aborted) abort()
    return {
      context: { ...context, signal },
      release: () => {
        context.signal.removeEventListener('abort', abort)
        if (this.managedReads.get(signal) === owner) this.managedReads.delete(signal)
      },
    }
  }

  private borrowQueryFunction(owner: ManagedRead, nativeSignal: AbortSignal, queryFn: QueryFunction): BorrowedQueryFunction {
    let active = true
    let admitted: Promise<unknown> | undefined
    let releaseForwarded: (() => void) | undefined
    this.managedReads.set(nativeSignal, owner)
    return {
      queryFn: (context) => {
        if (!active || admitted !== undefined) return Promise.reject(new CancelledError())
        const forwarded = this.forwardManagedContext(owner, nativeSignal, context)
        releaseForwarded = forwarded.release
        admitted = forwarded.context.signal.aborted ? Promise.reject(new CancelledError({ silent: true }))
          : Promise.resolve(queryFn(forwarded.context))
        void admitted.catch(() => undefined)
        return admitted
      },
      retire: () => { active = false; return admitted },
      release: () => {
        active = false
        releaseForwarded?.()
        if (this.managedReads.get(nativeSignal) === owner) this.managedReads.delete(nativeSignal)
      },
    }
  }

  private readDelegate(persister: QueryPersister | undefined): QueryPersister | undefined {
    return persister !== undefined && this.readDelegates.has(persister) ? this.readDelegates.get(persister) : persister
  }

  private readPersister<TPageParam = never>(queryKey: QueryKey, execution: GolemReadExecutionOptions): GolemReadPersister<TPageParam> {
    const inherited = this.readDelegate(execution.persister ?? this.client.defaultQueryOptions({ queryKey }).persister)
    const managed = async <TQueryKey extends QueryKey>(queryFn: QueryFunction<unknown, TQueryKey, TPageParam>, context: QueryFunctionContext<TQueryKey>, query: Query): Promise<unknown> => {
      if (this.client.getQueryCache().find({ queryKey, exact: true }) !== query) throw new CancelledError({ silent: true })
      const session = await this.state.read(this.state.capture())
      await this.resetWork
      if (!this.state.current(session)) throw new CancelledError({ silent: true })
      const meta = readMeta(query)
      if (meta !== undefined && this.started) this.reconcileHold(query)
      const recovery = this.queryRecovery(query)
      const owner: ManagedRead = { query, session, recovery, generation: recovery.generation, live: meta === undefined ? undefined : { entry: this.entries.get(query.queryHash), response: undefined } }
      const signal = context.signal
      const fetch = queryFn as unknown as QueryFunction
      const borrowed = this.borrowQueryFunction(owner, signal, fetch)
      try {
        this.assertManagedRead(owner, signal)
        const delegated = this.readDelegate(execution.persister ?? this.client.defaultQueryOptions({ queryKey }).persister)
        const data = delegated === undefined ? await borrowed.queryFn(context) : await delegated(borrowed.queryFn, context, query)
        const admitted = borrowed.retire()
        return await this.revalidateManagedResult(owner, data, admitted, fetch, context)
      } catch (error) {
        this.assertManagedRead(owner, signal)
        this.handleReadFailure(owner, error, signal)
        this.assertManagedRead(owner, signal)
        throw error
      } finally {
        borrowed.release()
      }
    }
    this.readDelegates.set(managed, inherited)
    return managed
  }

  staticOptions(analysis: StaticDocumentAnalysis, variables: Readonly<Record<string, unknown>> = {}, execution: GolemReadExecutionOptions = {}) {
    const queryKey = ['golem', 'static', analysis.query, variables] as const
    const meta: GolemStaticQueryMeta = { mode: 'static', analysis, variables, invalidate: this.invalidateRead }
    return { queryKey, meta: { golem: meta }, structuralSharing: this.structuralSharing, persister: this.readPersister(queryKey, execution),
      queryFn: (context: Pick<QueryFunctionContext, 'signal'>) => this.fetchStatic(queryKey, { query: analysis.query, variables, signal: context.signal }) }
  }

  staticInfiniteOptions(analysis: DocumentAnalysis, variables: Readonly<Record<string, unknown>> = {}, execution: GolemReadExecutionOptions = {}) {
    const plan = golemInfiniteQuery(analysis, variables, this.manifest)
    const queryKey = ['golem', 'static', analysis.query, variables, 'infinite'] as const
    const meta: GolemStaticQueryMeta = { mode: 'static', analysis, variables, invalidate: this.invalidateRead }
    return { queryKey, meta: { golem: meta }, structuralSharing: this.structuralSharing, persister: this.readPersister<Cursor | null>(queryKey, execution),
      queryFn: (context: Pick<QueryFunctionContext<readonly unknown[], Cursor | null>, 'signal' | 'pageParam'>) => this.fetchStatic(queryKey, { ...plan.requestFor(context.pageParam), signal: context.signal }),
      initialPageParam: plan.initialPageParam, getNextPageParam: (lastPage: unknown) => plan.getNextPageParam(lastPage) }
  }

  staticContinuationOptions(analysis: StaticDocumentAnalysis, variables: Readonly<Record<string, unknown>> = {}, execution: GolemReadExecutionOptions = {}) {
    const plan = golemContinuationQuery(analysis, variables, this.manifest)
    const queryKey = ['golem', 'static', analysis.query, variables, 'continuation'] as const
    const meta: GolemStaticQueryMeta = { mode: 'static', analysis, variables, continuation: true, invalidate: this.invalidateRead }
    return { queryKey, meta: { golem: meta }, structuralSharing: this.structuralSharing, persister: this.readPersister<ContinuationPageParam>(queryKey, execution),
      queryFn: (context: Pick<QueryFunctionContext<readonly unknown[], ContinuationPageParam>, 'signal' | 'pageParam'>) => this.fetchContinuation(queryKey, context.pageParam, () => this.fetchStatic(queryKey, { ...plan.requestFor(context.pageParam), signal: context.signal })),
      initialPageParam: plan.initialPageParam,
      getNextPageParam: (lastPage: unknown, allPages: unknown[], lastPageParam: ContinuationPageParam, allPageParams: ContinuationPageParam[]) => this.nextContinuationPage(queryKey, plan, lastPage, allPages, lastPageParam, allPageParams) }
  }

  options(analysis: DocumentAnalysis, variables: Readonly<Record<string, unknown>> = {}, execution: GolemReadExecutionOptions = {}) {
    assertLive(analysis)
    const queryKey = ['golem', analysis.query, variables] as const
    const meta: GolemQueryMeta = { analysis, variables, invalidate: this.invalidateRead, observesCommit: this.observesCommit }
    return {
      queryKey,
      queryFn: (context: QueryFunctionContext) => this.fetch(context, meta),
      meta: { golem: meta },
      structuralSharing: this.structuralSharing,
      persister: this.readPersister(queryKey, execution),
    }
  }

  infiniteOptions(analysis: DocumentAnalysis, variables: Readonly<Record<string, unknown>> = {}, execution: GolemReadExecutionOptions = {}) {
    assertLive(analysis)
    const plan = golemInfiniteQuery(analysis, variables, this.manifest)
    const queryKey = ['golem', analysis.query, variables, 'infinite'] as const
    const meta: GolemQueryMeta = { analysis, variables, invalidate: this.invalidateRead, observesCommit: this.observesCommit, pagination: plan.spec }
    return {
      queryKey,
      queryFn: (context: QueryFunctionContext<readonly unknown[], Cursor | null>) => this.fetch(context, meta, plan.requestFor(context.pageParam)),
      initialPageParam: plan.initialPageParam,
      getNextPageParam: (lastPage: unknown) => plan.getNextPageParam(lastPage),
      meta: { golem: meta },
      structuralSharing: this.structuralSharing,
      persister: this.readPersister<Cursor | null>(queryKey, execution),
    }
  }

  continuationOptions(analysis: DocumentAnalysis, variables: Readonly<Record<string, unknown>> = {}, execution: GolemReadExecutionOptions = {}) {
    const plan = golemLiveContinuationQuery(analysis, variables, this.manifest)
    const queryKey = ['golem', analysis.query, variables, 'continuation'] as const
    const meta: GolemQueryMeta = { analysis, variables, invalidate: this.invalidateRead, observesCommit: this.observesCommit, continuation: true }
    return {
      queryKey,
      queryFn: (context: QueryFunctionContext<readonly unknown[], ContinuationPageParam>) => this.fetchContinuation(queryKey, context.pageParam, () => this.fetch(context, meta, plan.requestFor(context.pageParam))),
      initialPageParam: plan.initialPageParam,
      getNextPageParam: (lastPage: unknown, allPages: unknown[], lastPageParam: ContinuationPageParam, allPageParams: ContinuationPageParam[]) => this.nextContinuationPage(queryKey, plan, lastPage, allPages, lastPageParam, allPageParams),
      meta: { golem: meta },
      structuralSharing: this.structuralSharing,
      persister: this.readPersister<ContinuationPageParam>(queryKey, execution),
    }
  }

  statusOf(query: Query): LiveStatus | undefined {
    return this.statuses.get(query.queryHash)
  }

  private hasQueuedRefetch(query: Query): boolean {
    const entry = this.entries.get(query.queryHash)
    return entry !== undefined && (entry.coalescer.pending || entry.derivedStale)
  }

  subscribeStatus(listener: () => void): () => void {
    this.listeners.add(listener)
    return () => {
      this.listeners.delete(listener)
    }
  }

  private onCacheEvent(event: QueryCacheNotifyEvent): void {
    switch (event.type) {
      case 'observerAdded':
      case 'observerRemoved':
      case 'observerOptionsUpdated':
        this.reconcileHold(event.query)
        return
      case 'removed': {
        const entry = this.entries.get(event.query.queryHash)
        if (entry !== undefined && entry.query === event.query) {
          this.closeEntry(entry)
        }
        return
      }
      case 'updated': {
        const entry = this.entries.get(event.query.queryHash)
        if (entry !== undefined && entry.query === event.query && event.action.type === 'success' && !event.action.manual && entry.acceptedGeneration === entry.recovery.generation) {
          entry.acceptedGeneration = undefined
          if (entry.streams.every((stream) => stream.acked)) entry.outage = false
          this.publish(entry)
        }
        return
      }
      default:
    }
  }

  private reconcileHold(query: Query): void {
    if (this.client.getQueryCache().find({ queryKey: query.queryKey, exact: true }) !== query) return
    const meta = readMeta(query)
    if (this.resetWork !== undefined || meta === undefined || !meta.analysis.live) {
      return
    }
    const entry = this.entries.get(query.queryHash)
    if (query.isActive()) {
      if (entry === undefined) {
        this.openEntry(query, meta)
      } else if (entry.closeTimer !== undefined) {
        clearTimeout(entry.closeTimer)
        entry.closeTimer = undefined
      }
      return
    }
    if (entry !== undefined && entry.closeTimer === undefined) {
      entry.closeTimer = setTimeout(() => this.closeEntry(entry), this.closeGraceMs)
    }
  }

  private openEntry(query: Query, meta: GolemQueryMeta, recovering = false): void {
    if (this.state.disposed) return
    if (!this.state.initialized) { void this.state.ready().catch(() => undefined); return }
    // A new live page subscription cannot certify an old rank snapshot across
    // an unobserved gap. Clear before InfiniteQueryBehavior captures its pages.
    if (meta.continuation && query.state.data !== undefined) {
      this.queryRecovery(query).generation++
      void this.clearQuery(query)
      recovering = true
    }
    const entry: Entry = {
      query,
      meta,
      streams: meta.analysis.streams.map((plan) => ({ plan, phase: 'opening', acked: false, ackedAt: 0, attempt: 0, generation: 0, stop: undefined, timer: undefined })),
      coalescer: new Coalescer(() => this.refetch(entry), this.windowMs, this.maxWaitMs),
      waiters: new Set(),
      merge: EMPTY_MERGE_STATE,
      inFlight: 0,
      derivedStale: false,
      outage: recovering || query.state.isInvalidated || query.state.dataUpdatedAt !== 0,
      recovery: this.queryRecovery(query),
      acceptedGeneration: undefined,
      recoveryAt: 0,
      everLive: false,
      failure: undefined,
      notFound: undefined,
      closeTimer: undefined,
      closed: false,
    }
    this.entries.set(query.queryHash, entry)
    this.publish(entry)
    for (const stream of entry.streams) {
      this.openStream(entry, stream)
    }
  }

  private closeEntry(entry: Entry, preserveStatus = false): void {
    if (entry.closed) {
      return
    }
    entry.closed = true
    entry.recovery.generation++
    void entry.query.cancel({ silent: true, revert: false })
    entry.query.setState({ fetchStatus: 'idle' })
    if (entry.closeTimer !== undefined) {
      clearTimeout(entry.closeTimer)
    }
    entry.coalescer.cancel()
    this.entries.delete(entry.query.queryHash)
    if (!preserveStatus) this.statuses.delete(entry.query.queryHash)
    for (const stream of entry.streams) {
      this.stopStream(stream)
    }
    this.releaseWaiters(entry)
    this.notify()
    if (this.resetWork === undefined) this.retryLimited()
  }

  private stopStream(stream: StreamState): void {
    if (stream.timer !== undefined) {
      clearTimeout(stream.timer)
      stream.timer = undefined
    }
    stream.generation++
    stream.stop?.()
    stream.stop = undefined
    stream.phase = 'closed'
    stream.acked = false
  }

  private openStream(entry: Entry, stream: StreamState): void {
    if (entry.closed || stream.phase === 'closed') {
      return
    }
    stream.timer = undefined
    stream.phase = 'opening'
    stream.acked = false
    const generation = ++stream.generation
    const current = () => !entry.closed && stream.generation === generation
    stream.stop = this.transport.subscribe(streamRequest(stream.plan, entry.meta.variables), {
      onAck: () => {
        if (current()) {
          this.onAck(entry, stream)
        }
      },
      onEvent: (body) => {
        if (current()) {
          this.guarded(entry, () => {
            if (stream.plan.kind === 'invalidation') throw new GolemProtocolError('an operation invalidation stream emitted an unexpected data packet')
            this.onEvent(entry, stream, frameOf(stream.plan, body.data))
          })
        }
      },
      onInterrupted: () => {
        if (current()) {
          stream.acked = false
          this.resetEntry(entry)
        }
      },
      onEnd: (end) => {
        if (current()) {
          stream.stop = undefined
          this.onEnd(entry, stream, end)
        }
      },
    })
  }

  private guarded(entry: Entry, run: () => void): void {
    try {
      run()
    } catch (error) {
      this.fail(entry, error instanceof Error ? error : new GolemProtocolError(String(error)))
    }
  }

  private requiresReadClear(error: Error): boolean {
    const kind = classifyGolemError(error).kind
    return error instanceof GolemProtocolError || kind === 'unauthenticated' || kind === 'forbidden'
  }

  private fail(entry: Entry, error: Error, origin: 'stream' | ManagedRead = 'stream'): void {
    if (entry.closed) return
    const generation = this.authGeneration
    this.advanceGeneration(entry)
    if (origin !== 'stream') origin.failure = { error, generation: entry.recovery.generation }
    entry.outage = true
    entry.notFound = undefined
    entry.coalescer.cancel()
    if (this.requiresReadClear(error)) void this.clearQuery(entry.query, origin === 'stream')
    else if (origin === 'stream') void entry.query.cancel({ silent: true, revert: false })
    if (entry.closed || generation !== this.authGeneration) return
    entry.failure = error
    for (const stream of entry.streams) {
      this.stopStream(stream)
      stream.phase = 'failed'
    }
    if (entry.closed || generation !== this.authGeneration) return
    if (origin === 'stream') entry.query.setState({ error, errorUpdatedAt: Date.now(), errorUpdateCount: entry.query.state.errorUpdateCount + 1, status: 'error', fetchStatus: 'idle', fetchFailureCount: 1, fetchFailureReason: error })
    if (entry.closed || generation !== this.authGeneration) return
    this.publish(entry)
    this.releaseWaiters(entry)
    this.retryLimited()
  }

  private settled(entry: Entry): boolean {
    return entry.streams.every((stream) => stream.acked || stream.phase === 'limit' || stream.phase === 'forbidden' || stream.phase === 'failed')
  }

  private onAck(entry: Entry, stream: StreamState): void {
    stream.acked = true
    stream.ackedAt = this.clock()
    stream.phase = 'live'
    this.afterSettle(entry)
  }

  private afterSettle(entry: Entry): void {
    if (!this.settled(entry)) {
      this.publish(entry)
      return
    }
    if (entry.streams.every((stream) => stream.acked)) {
      entry.everLive = true
    }
    this.publish(entry)
    const covered = entry.waiters.size > 0
    this.releaseWaiters(entry)
    if (entry.outage && entry.streams.every((stream) => stream.acked)) {
      if (!covered) this.refetchNow(entry)
    }
  }

  private releaseWaiters(entry: Entry): void {
    for (const release of [...entry.waiters]) {
      release()
    }
  }

  private onEnd(entry: Entry, stream: StreamState, end: StreamEnd): void {
    switch (end.kind) {
      case 'reauthenticate':
        this.expireCredentials()
        return
      case 'fatal':
        this.fail(entry, end.error)
        return
      case 'complete':
        this.reopen(entry, stream, this.backoff(stream))
        return
      case 'error':
        this.onStreamError(entry, stream, end.errors)
    }
  }

  private onStreamError(entry: Entry, stream: StreamState, errors: ReadonlyArray<GolemError>): void {
    const first = errors[0]
    switch (first?.code) {
      case SubscriptionCode.Resync: {
        const dependencyChange = errors.length === 1 && first.extensions.reason === REASON_DEPENDENCY_CHANGED
        const retainSnapshot = dependencyChange && (stream.plan.kind === 'invalidation'
          || first.extensions.retainSnapshot === true && this.hasSharedRowAuthority(entry, stream.plan.model))
        this.reopen(entry, stream, 0, retainSnapshot ? 'refresh' : 'recovery')
        return
      }
      case SubscriptionCode.Overflow:
      case SubscriptionCode.SourceClosed:
      case SubscriptionCode.Cancelled:
        this.reopen(entry, stream, this.backoff(stream))
        return
      case SubscriptionCode.Revalidation:
        this.expireCredentials()
        return
      case SubscriptionCode.Forbidden:
        this.resetEntry(entry)
        this.endStream(entry, stream, 'forbidden')
        return
      case SubscriptionCode.Limit:
        this.endStream(entry, stream, 'limit')
        return
      default:
        this.fail(entry, first ?? new GolemProtocolError('a stream ended with an empty error list'))
    }
  }

  private hasSharedRowAuthority(entry: Entry, model: string): boolean {
    const analysis = entry.meta.analysis
    if (analysis.dependencies.opaque
      || entry.streams.some(({ plan }) => plan.kind === 'invalidation' || plan.model !== model || !plan.patchable)) return false
    let selectsRelationCount = false
    visit(analysis.document, {
      Field(field) {
        if (field.name.value !== '_count') return
        selectsRelationCount = true
        return BREAK
      },
    })
    return !selectsRelationCount
  }

  private endStream(entry: Entry, stream: StreamState, phase: 'limit' | 'forbidden'): void {
    this.stopStream(stream)
    stream.phase = phase
    this.afterSettle(entry)
    if (phase === 'forbidden') {
      for (const other of entry.streams) {
        if (other !== stream) {
          this.stopStream(other)
          other.phase = 'forbidden'
        }
      }
      this.releaseWaiters(entry)
      this.retryLimited()
    }
  }

  private backoff(stream: StreamState): number {
    if (this.clock() - stream.ackedAt > STABLE_STREAM_MS) {
      stream.attempt = 0
    }
    return backoffDelay(stream.attempt++, this.random)
  }

  private advanceGeneration(entry: Entry): void {
    entry.recovery.generation++
    entry.acceptedGeneration = undefined
    entry.inFlight = 0
    entry.merge = EMPTY_MERGE_STATE
    entry.derivedStale = false
  }

  private resetEntry(entry: Entry): void {
    this.advanceGeneration(entry)
    entry.outage = true
    entry.notFound = undefined
    entry.coalescer.cancel()
    void this.clearQuery(entry.query)
    this.publish(entry)
  }

  private reopen(entry: Entry, stream: StreamState, delay: number, cause: 'refresh' | 'recovery' = 'recovery'): void {
    this.stopStream(stream)
    stream.phase = 'opening'
    if (cause === 'refresh') {
      this.invalidateRead(entry.query)
      entry.outage = true
      this.publish(entry)
    } else this.resetEntry(entry)
    const now = this.clock()
    if (entry.recoveryAt <= now) {
      entry.recoveryAt = now + RECOVERY_COOLDOWN_MS + Math.floor(this.random() * RECOVERY_JITTER_MS)
    }
    stream.timer = setTimeout(() => this.openStream(entry, stream), Math.max(delay, entry.recoveryAt - now))
  }

  private retryLimited(): void {
    if (!this.started || this.resetWork !== undefined) return
    for (const entry of this.entries.values()) {
      for (const stream of entry.streams) {
        if (stream.phase === 'limit') {
          this.reopen(entry, stream, 0, 'refresh')
        }
      }
    }
  }

  private statusFor(entry: Entry): LiveStatus {
    if (entry.failure !== undefined) {
      return { state: 'FAILED', error: entry.failure }
    }
    if (entry.streams.some((stream) => stream.phase === 'forbidden')) {
      return { state: 'FORBIDDEN', error: undefined }
    }
    if (entry.streams.some((stream) => stream.phase === 'limit')) {
      return { state: 'LIMIT', error: undefined }
    }
    if (entry.notFound !== undefined) {
      return { state: 'NOT_FOUND', error: entry.notFound }
    }
    if (!entry.outage && entry.streams.every((stream) => stream.acked)) {
      return { state: 'LIVE', error: undefined }
    }
    return { state: entry.everLive || entry.outage ? 'RECOVERING' : 'CONNECTING', error: undefined }
  }

  private publish(entry: Entry): void {
    if (entry.closed) {
      return
    }
    const next = this.statusFor(entry)
    const known = this.statuses.get(entry.query.queryHash)
    if (known !== undefined && SAME_STATUS(known, next)) {
      return
    }
    this.statuses.set(entry.query.queryHash, next)
    this.notify()
  }

  private notify(): void {
    for (const listener of [...this.listeners]) {
      listener()
    }
  }

  private onEvent(entry: Entry, stream: StreamState, frame: EventFrame): void {
    const plan = stream.plan
    if (plan.kind === 'invalidation') throw new GolemProtocolError('operation invalidations do not carry row events')
    if (plan.derived) {
      if (entry.meta.continuation || frame.type === 'EXITED' || frame.type === 'DELETED') {
        // A derived result cannot prove which slots remain authorized. Hide
        // uncertain data immediately; these still-live streams need no reopen.
        this.resetEntry(entry)
      } else {
        entry.derivedStale = entry.inFlight > 0
      }
      entry.coalescer.request()
      return
    }
    const key = this.patcher.eventKey(plan.model, frame.id, frame.entity)
    const version = parseVersion(frame.version)
    const receivedAt = this.clock()
    const data = entry.query.state.data
    const within = entry.meta.pagination === undefined && !entry.meta.continuation ? plan.paths : plan.paths.map((path) => `pages.${path}`)
    const held = this.patcher.versions(data, frame.type === 'DELETED' ? undefined : within).get(key)
    const recording = entry.inFlight > 0
    switch (frame.type) {
      case 'CREATED':
        if (recording) {
          entry.merge = noteChange(entry.merge, key, receivedAt)
        }
        entry.coalescer.request()
        return
      case 'UPDATED': {
        if (recording) {
          entry.merge = noteChange(entry.merge, key, receivedAt)
        }
        const decision = decideUpdate(held, version)
        if (decision === 'invalidate' || (decision === 'patch' && !plan.patchable)) {
          entry.coalescer.request()
        } else if (decision === 'patch') {
          if (frame.entity === null) {
            throw new GolemProtocolError(`an UPDATED event for the held row ${key} carried no entity`)
          }
          this.write(entry, this.patcher.patch(data, key, frame.entity, within))
        }
        return
      }
      case 'DELETED':
      case 'EXITED': {
        const outcome = applyRemoval(entry.merge, { key, version, receivedAt }, held)
        if (recording) {
          entry.merge = outcome.state
        }
        const landing = !recording && entry.acceptedGeneration === entry.recovery.generation && entry.query.state.fetchStatus === 'fetching'
        if (landing && (outcome.remove || held === undefined)) {
          // A removal can land after reconcile() but before TanStack's success
          // dispatch. Fence that response without discarding unaffected rows or
          // putting an ordinary list event through stream recovery cooldown.
          this.advanceGeneration(entry)
          void entry.query.cancel({ silent: true, revert: false })
          entry.query.setState({ fetchStatus: 'idle' })
          entry.coalescer.request()
        }
        if (outcome.remove) {
          const removal = this.patcher.remove(data, new Set<RowKey>([key]), entry.meta.analysis.nullableRoots, frame.type === 'EXITED' ? within : undefined)
          this.write(entry, removal.data)
          if (removal.held.size > 0) {
            this.markNotFound(entry, removal.held)
            this.refetchNow(entry)
          } else if (removal.evicted) {
            entry.coalescer.request()
          }
        }
        return
      }
      default:
        throw new GolemProtocolError(`an event frame carried the unknown type ${JSON.stringify(frame.type)}`)
    }
  }

  private markNotFound(entry: Entry, keys: ReadonlySet<RowKey>): void {
    entry.notFound = new GolemNotFoundError([...keys])
    this.publish(entry)
  }

  private clearNotFound(entry: Entry): void {
    if (entry.notFound !== undefined) {
      entry.notFound = undefined
      this.publish(entry)
    }
  }

  private write(entry: Entry, next: unknown): void {
    if (entry.closed) return
    if (next !== entry.query.state.data) {
      this.client.setQueryData(entry.query.queryKey, next)
    }
  }

  private refetch(entry: Entry): void {
    if (entry.closed || entry.waiters.size > 0 || this.resetWork !== undefined || !this.settled(entry) || entry.failure !== undefined || entry.streams.some((stream) => stream.phase === 'forbidden')) {
      return
    }
    void this.client.refetchQueries({ queryKey: entry.query.queryKey, exact: true }, { cancelRefetch: true, throwOnError: false })
  }

  private refetchNow(entry: Entry): void {
    entry.coalescer.cancel()
    this.refetch(entry)
  }

  private async gate(entry: Entry, signal: AbortSignal): Promise<void> {
    if (signal.aborted) throw new CancelledError({ silent: true })
    if (this.settled(entry) || entry.closed) {
      return
    }
    await new Promise<void>((resolve, reject) => {
      const release = () => {
        entry.waiters.delete(release)
        signal.removeEventListener('abort', abort)
        resolve()
      }
      const abort = () => {
        entry.waiters.delete(release)
        reject(signal.reason)
      }
      entry.waiters.add(release)
      signal.addEventListener('abort', abort, { once: true })
    })
  }

  private async fetch(context: Pick<QueryFunctionContext, 'queryKey' | 'signal'>, meta: GolemQueryMeta, request: Pick<ExecuteRequest, 'query' | 'variables'> = { query: meta.analysis.query, variables: meta.variables }): Promise<unknown> {
    const query = this.client.getQueryCache().find({ queryKey: context.queryKey, exact: true })
    const owner = this.readOwner(query, context.signal)
    const stamp = await this.state.read(this.state.capture())
    await this.resetWork
    this.state.assert(stamp)
    if (owner !== undefined) this.assertManagedRead(owner, context.signal)
    if (owner !== undefined) await this.admitManagedRead(owner, context.signal)
    const entry = owner?.live?.entry
    this.state.assert(stamp)
    this.assertReadSignal(context.signal, owner)
    const live = entry
    const recovery = query === undefined ? undefined : this.queryRecovery(query)
    const generation = recovery?.generation
    const issuedAt = this.clock()
    if (live !== undefined) {
      live.inFlight++
      live.derivedStale = false
    }
    try {
      const data = await this.execute({ ...request, signal: context.signal })
      this.assertCurrentQueryRead(query, recovery, generation, context.signal, owner)
      if (owner !== undefined) this.assertManagedRead(owner, context.signal)
      const reconciled = live === undefined ? data : this.reconcile(live, issuedAt, data)
      this.stampRead(reconciled, recovery)
      this.recordManagedResponse(owner, reconciled)
      return reconciled
    } catch (error) {
      this.assertCurrentQueryRead(query, recovery, generation, context.signal, owner)
      this.handleReadFailure(owner, error, context.signal)
      throw error
    } finally {
      if (live !== undefined && generation === live.recovery.generation) {
        live.inFlight--
        if (live.inFlight === 0) {
          live.merge = EMPTY_MERGE_STATE
          if (live.derivedStale) {
            live.derivedStale = false
            live.coalescer.request()
          }
        }
      }
    }
  }

  private reconcile(entry: Entry, issuedAt: number, fresh: unknown): unknown {
    this.clearNotFound(entry)
    const cachedData = entry.query.state.data
    const resolution = resolveResponse(entry.merge, {
      issuedAt,
      rows: this.patcher.versions(fresh),
      cached: this.patcher.versions(cachedData),
    })
    entry.merge = resolution.state
    const dropped = new Set<RowKey>()
    let stale = false
    for (const [key, decision] of resolution.rows) {
      if (decision === 'drop') {
        dropped.add(key)
      } else if (decision === 'keep-cached') {
        stale = true
      }
    }
    if (stale) {
      entry.coalescer.request()
      if (entry.meta.pagination === undefined && !entry.meta.continuation) {
        return cachedData
      }
    }
    let next = fresh
    if (dropped.size > 0) {
      const removal = this.patcher.remove(next, dropped, entry.meta.analysis.nullableRoots)
      next = removal.data
      if (removal.held.size > 0) {
        this.markNotFound(entry, removal.held)
      }
      if (removal.evicted) {
        entry.coalescer.request()
      }
    }
    if (resolution.refetch) {
      entry.coalescer.request()
    }
    return next
  }
}
