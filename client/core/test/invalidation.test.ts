import { CancelledError, InfiniteQueryObserver, QueryCache, QueryClient, QueryObserver, type InfiniteData, type Query, type QueryPersister } from '@tanstack/query-core'
import { buildSchema, Kind, parse, print, validate } from 'graphql'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  DocumentAnalyzer, GolemClient, GolemCommitUnknownError, GolemConfigurationError, GolemContractMismatchError, GolemError, GolemNotLiveError, GolemPartialCommitError, GolemProtocolMismatchError, readGolemMeta,
  GolemProtocolError, LiveSync, Mutations, OPERATION_INVALIDATION_CAPABILITY,
  Transport, golemBlock, streamRequest,
  type ClientManifest, type ContinuationPageParam, type ExecuteRequest, type LiveTransport, type StreamHandlers, type SubscriptionRequest,
} from '../src/index.js'
import { continuationManifest } from './fixtures/continuation.js'

const manifest = {
  ...continuationManifest, requiredCapabilities: [OPERATION_INVALIDATION_CAPABILITY],
  models: { Movie: { primaryKey: ['id'], cursorSelector: 'ID', uniqueInput: 'MovieWhereUniqueInput', events: null, relations: {}, computed: {} } },
  roots: {
    homeFeed: { ...continuationManifest.roots.homeFeed, invalidation: { kind: 'operation', subscriptionField: 'homeFeedChanges' } },
    state: { kind: 'opaque', shape: 'object', models: [], nullable: false, result: { kind: 'object', name: 'HomeSegment', nullable: false }, invalidation: { kind: 'operation', subscriptionField: 'stateChanges' } },
    staticFeed: continuationManifest.roots.homeFeed,
    movies: { kind: 'generated', shape: 'rows', models: ['Movie'], nullable: false },
    updateMovie: { kind: 'generated', shape: 'row', models: ['Movie'], nullable: false, mutationScope: { kind: 'models', models: ['Movie'] } },
    changeState: { kind: 'opaque', shape: 'value', models: [], nullable: false },
    legacyMovies: { kind: 'opaque', shape: 'rows', models: ['Movie'], nullable: false },
  },
  types: { ...continuationManifest.types, HomeFeedPage: { kind: 'object', fields: {
    items: { kind: 'list', nullable: false, maxItems: 100, element: { kind: 'model', name: 'Movie', nullable: false } },
    next: { kind: 'scalar', name: 'String', nullable: true },
  } } },
} as const satisfies ClientManifest
const schema = buildSchema(`
 type Query { homeFeed(seed:Int!,take:Int,after:String):HomeFeedPage! staticFeed(seed:Int!,take:Int,after:String):HomeFeedPage! state(seed:Int!,take:Int,after:String):HomeSegment! movies:[Movie!]! legacyMovies:[Movie!]! }
 type Mutation { changeState:Boolean! updateMovie:Movie! }
 type Subscription { homeFeedChanges(seed:Int!):Boolean! stateChanges(seed:Int!,take:Int,after:String):Boolean! movieEvents:MovieFrame! }
 type MovieFrame {version:String! type:String! id:ID! entity:Movie}
 type HomeFeedPage {items:[Movie!]!,next:String}
 type HomeSegment {kind:String!,index:Int!}
 type Movie {id:ID!,title:String!,_version:String!}
`)
const analyzer = new DocumentAnalyzer(manifest)
const STATE = 'query State($seed:Int!){ state(seed:$seed){index} }'
const PAGE = 'query Feed($seed:Int!){ homeFeed(seed:$seed,take:1){items{title}} }'
const terminated = () => ({ kind: 'error' as const, errors: [new GolemError({ message: 'invalidate', extensions: { code: 'GOLEM_SUBSCRIPTION_RESYNC', reason: 'DEPENDENCY_CHANGED' } })] })
const deferred = <T>() => { let resolve!: (value:T)=>void; let reject!: (error:unknown)=>void; const promise = new Promise<T>((done,fail)=>{resolve=done;reject=fail}); return {promise,resolve,reject} }
class OperationTransport implements LiveTransport {
  streams: Array<{handlers:StreamHandlers;request:SubscriptionRequest;stopped:boolean}> = []
  calls: ExecuteRequest[] = []
  pending: Array<ReturnType<typeof deferred<unknown>>> = []
  revision = 0
  hold = false
  failure: Error | undefined
  readFailure: Error | undefined
  response(request:ExecuteRequest): unknown {
    if (request.query.includes('mutation')) return request.query.includes('updateMovie') ? {updateMovie:{title:`revision-${this.revision}`}} : {changeState:true}
    if (request.query.includes('legacyMovies')) return {state:{index:this.revision},legacyMovies:[{id:'m',title:`revision-${this.revision}`,__typename:'Movie',_version:String(this.revision+1)}]}
    if (!request.query.includes('homeFeed')) return {state:{index:this.revision}}
    const token = request.variables?.golemAfter
    const index = typeof token === 'string' ? Number(token.split(':')[1]) : 0
    return {homeFeed:{items:index===1?[]:[{title:`revision-${this.revision}-${index}`}],_golemNext:index<3?`${this.revision}:${index+1}`:null}}
  }
  async execute<T>(request:ExecuteRequest):Promise<T> {
    this.calls.push(request)
    if (request.query.includes('mutation') && this.failure !== undefined) throw this.failure
    if (!request.query.includes('mutation') && this.readFailure !== undefined) throw this.readFailure
    if (!this.hold) return this.response(request) as T
    const pending=deferred<unknown>();this.pending.push(pending);return await pending.promise as T
  }
  subscribe(request:SubscriptionRequest,handlers:StreamHandlers):()=>void {
    const stream={request,handlers,stopped:false};this.streams.push(stream);return ()=>{stream.stopped=true}
  }
  renew():void {}
}
const cleanup:Array<()=>void>=[]
beforeEach(()=>{vi.useFakeTimers()})
afterEach(()=>{for(const close of cleanup.splice(0).reverse())close();vi.useRealTimers()})
const flush=()=>vi.advanceTimersByTimeAsync(0)
function setup(described: ClientManifest = manifest, onError?: (error: unknown) => void){
  const queryClient=new QueryClient({queryCache:new QueryCache({onError}),defaultOptions:{queries:{retry:false,staleTime:Infinity,gcTime:Infinity}}})
  const transport=new OperationTransport()
  const live=new LiveSync({queryClient,transport,manifest:described,clock:()=>Date.now(),random:()=>0})
  live.start();cleanup.push(()=>queryClient.clear(),()=>live.dispose())
  return {queryClient,transport,live}
}
function pages(limits: { maxPages?: number } = {}, mode: 'live' | 'static' = 'live', onError?: (error: unknown) => void){
  const base=setup(manifest,onError);const options=mode === 'live' ? base.live.continuationOptions(analyzer.analyze(PAGE),{seed:7}) : base.live.staticContinuationOptions(analyzer.analyzeStatic(PAGE),{seed:7})
  const observer=new InfiniteQueryObserver<unknown,Error,InfiniteData<unknown,ContinuationPageParam>,readonly unknown[],ContinuationPageParam>(base.queryClient,{ ...options, ...limits })
  const stop=observer.subscribe(()=>undefined);cleanup.push(stop)
  const query=base.queryClient.getQueryCache().find({queryKey:options.queryKey,exact:true})!
  return {...base,options,observer,stop,query}
}
async function threePages(view:ReturnType<typeof pages>){view.transport.streams[0]!.handlers.onAck();await flush();await view.observer.fetchNextPage();await view.observer.fetchNextPage();expect(view.observer.getCurrentResult().data?.pages).toHaveLength(3)}

function independentPage(view: ReturnType<typeof pages>) {
  return view.options.queryFn({ client: view.queryClient, queryKey: view.options.queryKey, meta: view.options.meta, direction: 'forward', signal: new AbortController().signal, pageParam: null })
}

describe('declared operation invalidation plans and capability negotiation',()=>{
  it('globally refuses unknown/missing requirements before a row-stream fallback',()=>{
    expect(()=>new DocumentAnalyzer({...manifest,requiredCapabilities:['future-capability']})).toThrow(GolemConfigurationError)
    expect(()=>new DocumentAnalyzer({...manifest,requiredCapabilities:undefined})).toThrow(GolemConfigurationError)
    expect(()=>new DocumentAnalyzer({...manifest,formatVersion:2})).toThrow(GolemConfigurationError)
    expect(()=>new Transport({url:'http://unused.test/graphql',manifest:{contract:'future',formatVersion:3,requiredCapabilities:['future-capability']}})).toThrow(GolemConfigurationError)
    expect(golemBlock({contract:'old'})).toEqual({protocol:1,contract:'old'})
    expect(golemBlock({contract:'dto',formatVersion:2})).toEqual({protocol:1,contract:'dto',manifestVersion:2})
    expect(golemBlock({contract:'page',formatVersion:3})).toEqual({protocol:1,contract:'page',manifestVersion:3})
    expect(golemBlock(manifest)).toEqual({protocol:1,contract:manifest.contract,manifestVersion:3,capabilities:[OPERATION_INVALIDATION_CAPABILITY]})
  })
  it('observes the operation independently of returned models, preserving fragments/directives and private projections',()=>{
    const document='query Feed($seed:Int!,$show:Boolean!,$take:Int){ f:homeFeed(seed:$seed,take:$take){...Page} } fragment Page on HomeFeedPage {items {...MovieFields}} fragment MovieFields on Movie {title @include(if:$show)}'
    const analysis=analyzer.analyze(document)
    expect(analysis.live).toBe(true)
    expect(analysis.query).toBe(print(parse(document)))
    expect(analysis.streams).toHaveLength(1)
    const plan=analysis.streams[0]!
    expect(plan.kind).toBe('invalidation');expect('model' in plan).toBe(false)
    const request=streamRequest(plan,{seed:7,show:true,take:25})
    expect(validate(schema,parse(request.query))).toEqual([])
    expect(request.variables).toEqual({seed:7})
    expect(request.query).toContain('homeFeedChanges(seed: $seed)')
    for(const field of ['id','_version','__typename'])expect(analysis.query).not.toContain(field)
    const authored='{ homeFeed(seed:7){items{title id _version __typename}} }'
    expect(analyzer.analyze(authored).query).toBe(print(parse(authored)))
    const ordinary=analyzer.analyze('query($seed:Int!,$take:Int,$after:String){state(seed:$seed,take:$take,after:$after){index}}')
    expect(streamRequest(ordinary.streams[0]!,{seed:7,take:2,after:'ordinary'}).variables).toEqual({seed:7,take:2,after:'ordinary'})
    expect(ordinary.streams[0]!.query).toContain('after: $after')
  })
  it('keeps a shared authored fragment private while ordinary row roots retain their enriched clone',()=>{
    const mixed=new DocumentAnalyzer({...manifest,models:{Movie:{...manifest.models.Movie,events:'movieEvents'}}})
    const analysis=mixed.analyze('{ homeFeed(seed:7){items{...MovieFields}} movies{...MovieFields} } fragment MovieFields on Movie {title}')
    expect(validate(schema,parse(analysis.query))).toEqual([])
    const document=parse(analysis.query)
    const original=document.definitions.find((definition)=>definition.kind===Kind.FRAGMENT_DEFINITION&&definition.name.value==='MovieFields')
    expect(original?.kind).toBe(Kind.FRAGMENT_DEFINITION)
    if(original?.kind!==Kind.FRAGMENT_DEFINITION)throw new Error('missing authored fragment')
    expect(print(original.selectionSet)).toBe('{\n  title\n}')
    expect(analysis.query).toContain('golemLiveFragment')
    expect(analysis.streams.map((plan)=>plan.kind??'rows')).toEqual(['invalidation','rows'])
    expect(analysis.query).toContain('_version')
  })
  it('omits the schema handshake for static HTTP and opens no stream',async()=>{
    const queryClient=new QueryClient();const socket=vi.fn(()=>{throw new Error('static operation opened a socket')})
    const fetch=vi.fn<typeof globalThis.fetch>(async(_url,init)=>{
      expect(JSON.parse(String(init?.body)).extensions).toBeUndefined()
      return new Response(JSON.stringify({data:{state:{index:1}}}))
    })
    const client=new GolemClient({queryClient,url:'http://static.test/graphql',manifest,fetch,createSocket:socket})
    cleanup.push(()=>queryClient.clear(),()=>client.dispose())
    await client.staticQueryOptions(STATE,{seed:7}).queryFn({signal:new AbortController().signal})
    expect(socket).not.toHaveBeenCalled()
    expect(()=>client.continuationQueryOptions('{staticFeed(seed:7){items{title}}}')).toThrow(GolemNotLiveError)
  })
})

describe('terminal-only invalidation lifecycle',()=>{
  it('keeps three displayed pages during an ordinary refetch and follows replacement tokens', async () => {
    const view = pages(); await threePages(view)
    const displayed = view.query.state.data
    view.transport.revision = 1
    view.transport.hold = true
    const refreshing = view.queryClient.invalidateQueries({ queryKey: view.query.queryKey, exact: true })
    await flush()
    expect(view.query.state.data).toBe(displayed)
    expect(view.query.state.status).toBe('success')
    expect(view.live.statusOf(view.query)?.state).toBe('LIVE')
    expect(view.transport.pending).toHaveLength(1)
    view.transport.hold = false
    view.transport.pending[0]!.resolve(view.transport.response(view.transport.calls.at(-1)!))
    await refreshing
    expect(view.observer.getCurrentResult().data?.pages).toHaveLength(3)
    expect(view.observer.getCurrentResult().data?.pageParams).toEqual([null, '1:1', '1:2'])
    expect(JSON.stringify(view.query.state.data)).toContain('revision-1-2')
  })

  it('leaves a fully observed feed to its stream after an unscoped commit while refreshing static reads', async () => {
    const view = pages(); await threePages(view)
    const options = view.live.staticOptions(analyzer.analyzeStatic(STATE), { seed: 7 })
    const observer = new QueryObserver(view.queryClient, options)
    cleanup.push(observer.subscribe(() => undefined))
    await observer.refetch()
    const displayed = view.query.state.data
    const reads = view.transport.calls.filter((request) => request.query.includes('homeFeed')).length
    const mutations = new Mutations({ queryClient: view.queryClient, transport: view.transport, manifest })
    view.transport.revision = 1
    await mutations.execute('mutation{changeState}'); await flush()
    expect(view.query.state.data).toBe(displayed)
    expect(view.live.statusOf(view.query)?.state).toBe('LIVE')
    expect(view.transport.calls.filter((request) => request.query.includes('homeFeed'))).toHaveLength(reads)
    expect(observer.getCurrentResult().data).toEqual({ state: { index: 1 } })
  })

  it('retains the loaded chain while an ordinary dependency change resubscribes and refreshes', async () => {
    const view = pages(); await threePages(view)
    const displayed = view.query.state.data
    view.transport.revision = 1
    view.transport.streams[0]!.handlers.onEnd(terminated())
    expect(view.query.state.data).toBe(displayed)
    expect(view.query.state.status).toBe('success')
    await vi.advanceTimersByTimeAsync(250)
    view.transport.streams[1]!.handlers.onAck(); await flush()
    expect(view.observer.getCurrentResult().data?.pageParams).toEqual([null, '1:1', '1:2'])
    expect(view.observer.getCurrentResult().data?.pages).toHaveLength(3)
  })

  it('prevents an append from the old population while a replacement acknowledgement is pending', async () => {
    const view = pages(); await threePages(view)
    view.transport.revision = 1
    view.transport.streams[0]!.handlers.onEnd(terminated())
    const before = view.transport.calls.length
    await view.observer.fetchNextPage(); await flush()
    expect(view.transport.calls).toHaveLength(before)
    expect(view.observer.getCurrentResult().data?.pages).toHaveLength(3)
    await vi.advanceTimersByTimeAsync(250)
    view.transport.streams[1]!.handlers.onAck(); await flush()
    expect(view.observer.getCurrentResult().data?.pageParams).toEqual([null, '1:1', '1:2'])
    expect(view.transport.calls.slice(before).map((request) => request.variables?.golemAfter)).toEqual([undefined, '1:1', '1:2'])
  })

  it('resumes a held replacement refetch if load more cancels it without appending an old token', async () => {
    const view = pages(); await threePages(view)
    view.transport.revision = 1
    view.transport.hold = true
    const refreshing = view.queryClient.invalidateQueries({ queryKey: view.query.queryKey, exact: true })
    await flush()
    await view.observer.fetchNextPage(); await flush()
    expect(view.transport.pending).toHaveLength(2)
    expect(view.transport.calls.slice(3).map((request) => request.variables?.golemAfter)).toEqual([undefined, undefined])
    view.transport.pending[0]!.resolve({homeFeed:{items:[{title:'obsolete-rebuild'}],_golemNext:'old'}})
    view.transport.hold = false
    view.transport.pending[1]!.resolve(view.transport.response(view.transport.calls.at(-1)!))
    await refreshing; await flush()
    expect(view.observer.getCurrentResult().data?.pageParams).toEqual([null, '1:1', '1:2'])
    expect(JSON.stringify(view.query.state.data)).not.toContain('obsolete-rebuild')
  })

  it('preserves a maxPages window from its retained anchor and rebuilds the following token', async () => {
    const view = pages({ maxPages: 2 })
    view.transport.streams[0]!.handlers.onAck(); await flush()
    await view.observer.fetchNextPage(); await view.observer.fetchNextPage()
    expect(view.observer.getCurrentResult().data?.pageParams).toEqual(['0:1', '0:2'])
    const displayed = view.query.state.data
    view.transport.revision = 1
    const refreshing = view.queryClient.invalidateQueries({ queryKey: view.query.queryKey, exact: true })
    expect(view.query.state.data).toBe(displayed)
    await refreshing
    expect(view.observer.getCurrentResult().data?.pages).toHaveLength(2)
    expect(view.observer.getCurrentResult().data?.pageParams).toEqual(['0:1', '1:2'])
  })

  it('retains valid page provenance when structural sharing reuses unchanged data', async () => {
    const view = pages(); await threePages(view)
    const displayed = view.query.state.data
    await view.queryClient.invalidateQueries({ queryKey: view.query.queryKey, exact: true })
    expect(view.query.state.data).toBe(displayed)
    expect(view.observer.getCurrentResult().hasNextPage).toBe(true)
    await view.observer.fetchNextPage()
    expect(view.observer.getCurrentResult().data?.pages).toHaveLength(4)
  })

  it.each(['PARTIAL', 'UNKNOWN'] as const)('conservatively refreshes an observed feed for a %s commit', async (outcome) => {
    const view = pages(); await threePages(view)
    const cause = new GolemError({ message: 'commit evidence' })
    view.transport.failure = outcome === 'PARTIAL' ? new GolemPartialCommitError(cause, [cause], undefined) : new GolemCommitUnknownError(cause, [cause], undefined)
    const mutations = new Mutations({ queryClient:view.queryClient, transport:view.transport, manifest })
    view.transport.revision = 1
    await expect(mutations.execute('mutation{changeState}')).rejects.toBe(view.transport.failure)
    await flush()
    expect(view.observer.getCurrentResult().data?.pageParams).toEqual([null, '1:1', '1:2'])
  })

  it('refreshes an opaque inferred root even when the same document also has declared invalidation', async () => {
    const described = { ...manifest, models: { Movie: { ...manifest.models.Movie, events: 'movieEvents' } } }
    const view = setup(described)
    const options = view.live.options(new DocumentAnalyzer(described).analyze('{state(seed:7){index}legacyMovies{title}}'))
    const observer = new QueryObserver(view.queryClient, options)
    cleanup.push(observer.subscribe(() => undefined))
    expect(view.transport.streams).toHaveLength(2)
    for (const stream of view.transport.streams) stream.handlers.onAck()
    await flush()
    view.transport.revision = 1
    const mutations = new Mutations({ queryClient:view.queryClient, transport:view.transport, manifest:described })
    await mutations.execute('mutation{changeState}'); await flush()
    expect(observer.getCurrentResult().data).toMatchObject({state:{index:1},legacyMovies:[{title:'revision-1'}]})
  })

  it('clears retained pages immediately if replacement authorization is refused', async () => {
    const view = pages(); await threePages(view)
    view.transport.streams[0]!.handlers.onEnd(terminated())
    expect(view.query.state.data).toBeDefined()
    await vi.advanceTimersByTimeAsync(250)
    view.transport.streams[1]!.handlers.onEnd({kind:'error',errors:[new GolemError({message:'refused',extensions:{code:'GOLEM_SUBSCRIPTION_FORBIDDEN'}})]})
    expect(view.query.state.data).toBeUndefined()
    expect(view.live.statusOf(view.query)?.state).toBe('FORBIDDEN')
  })

  const refusals = [
    {label:'forbidden',clear:true,error:new GolemError({message:'refused',extensions:{code:'FORBIDDEN'}})},
    {label:'unauthenticated',clear:true,error:new GolemError({message:'expired',extensions:{code:'UNAUTHENTICATED'}})},
    {label:'protocol mismatch',clear:false,error:new GolemProtocolMismatchError({message:'protocol changed',extensions:{code:'GOLEM_PROTOCOL_MISMATCH'}})},
    {label:'contract mismatch',clear:false,error:new GolemContractMismatchError({message:'contract changed',extensions:{code:'GOLEM_CONTRACT_MISMATCH'}})},
    {label:'malformed protocol',clear:true,error:new GolemProtocolError('invalid result')},
  ]

  it('owns an ordinary live persister request with a derived signal and honors either cancellation source', async () => {
    const failures: unknown[] = []
    const base = setup(manifest, (error) => failures.push(error))
    const initial = base.live.options(analyzer.analyze(STATE), { seed: 7 })
    const observer = new QueryObserver(base.queryClient, initial)
    cleanup.push(observer.subscribe(() => undefined))
    base.transport.streams[0]!.handlers.onAck()
    await flush()
    let derived = new AbortController()
    const persister: QueryPersister = (queryFn, context) => queryFn({ ...context, signal: AbortSignal.any([context.signal, derived.signal]) })
    observer.setOptions(base.live.options(analyzer.analyze(STATE), { seed: 7 }, { persister }))
    const query = base.queryClient.getQueryCache().find({ queryKey: initial.queryKey, exact: true })!
    base.transport.revision = 1

    const first = await observer.refetch({ throwOnError: true }).catch((error: unknown) => error)

    expect(first).not.toBeInstanceOf(Error)
    expect(query.state.data).toEqual({ state: { index: 1 } })
    expect(failures).toEqual([])
    for (const source of ['derived', 'native'] as const) {
      derived = new AbortController()
      base.transport.hold = true
      const index = base.transport.pending.length
      const current = observer.refetch({ throwOnError: true }).catch((error: unknown) => error)
      await flush()
      expect(base.transport.pending).toHaveLength(index + 1)
      const signal = base.transport.calls.at(-1)!.signal
      if (source === 'derived') derived.abort()
      else await base.queryClient.cancelQueries({ queryKey: query.queryKey, exact: true })
      base.transport.pending[index]!.resolve({ state: { index: 999 } })
      await current
      await flush()

      expect(signal?.aborted).toBe(true)
      expect(query.state.data).toEqual({ state: { index: 1 } })
      expect(query.state.error).toBeNull()
      expect(query.state.fetchStatus).toBe('idle')
      expect(failures).toEqual([])
      base.transport.hold = false
    }
  })

  it('clears an ordinary static derived-signal refusal before a persister can restore cached data', async () => {
    const failures: unknown[] = []
    const base = setup(manifest, (error) => failures.push(error))
    const initial = base.live.staticOptions(analyzer.analyzeStatic(STATE), { seed: 7 })
    const observer = new QueryObserver(base.queryClient, initial)
    cleanup.push(observer.subscribe(() => undefined))
    await flush()
    const query = base.queryClient.getQueryCache().find({ queryKey: initial.queryKey, exact: true })!
    const displayed = query.state.data
    const refused = new GolemError({ message: 'derived refused', extensions: { code: 'FORBIDDEN' } })
    const timeout = new AbortController()
    let dataAfterRefusal: unknown = displayed
    let intercepted: unknown
    const persister: QueryPersister = async (queryFn, context) => {
      try { return await queryFn({ ...context, signal: AbortSignal.any([context.signal, timeout.signal]) }) }
      catch (error) {
        intercepted = error
        dataAfterRefusal = query.state.data
        return displayed
      }
    }
    observer.setOptions(base.live.staticOptions(analyzer.analyzeStatic(STATE), { seed: 7 }, { persister }))
    base.transport.readFailure = refused

    const outcome = await observer.refetch({ throwOnError: true }).catch((error: unknown) => error)

    expect(outcome).toBe(refused)
    expect(intercepted).toBe(refused)
    expect(dataAfterRefusal).toBeUndefined()
    expect(query.state.data).toBeUndefined()
    expect(query.state.error).toBe(refused)
    expect(query.state.status).toBe('error')
    expect(failures).toEqual([refused])
  })

  it('revalidates cached-only live persister data after acknowledgement before its first commit', async () => {
    const base = setup()
    const cached = { state: { index: -1 } }
    const persister = vi.fn<QueryPersister>(() => cached)
    const options = base.live.options(analyzer.analyze(STATE), { seed: 7 }, { persister })
    const observer = new QueryObserver(base.queryClient, options)
    cleanup.push(observer.subscribe(() => undefined))
    const query = base.queryClient.getQueryCache().find({ queryKey: options.queryKey, exact: true })!
    await flush()
    const beforeAck = { data: query.state.data, calls: base.transport.calls.length }

    base.transport.streams[0]!.handlers.onAck()
    await flush()

    expect(beforeAck).toEqual({ data: undefined, calls: 0 })
    expect(query.state.data).toEqual({ state: { index: 0 } })
    expect(base.transport.calls).toHaveLength(1)
    expect(persister).toHaveBeenCalledTimes(1)
    expect(base.live.statusOf(query)?.state).toBe('LIVE')
  })

  it('revalidates a cached-only continuation persister after replacement acknowledgement and returns to LIVE', async () => {
    const view = pages()
    view.transport.streams[0]!.handlers.onAck()
    await flush()
    const displayed = view.query.state.data
    const persister = vi.fn<QueryPersister>(() => displayed)
    const options = view.live.continuationOptions(analyzer.analyze(PAGE), { seed: 7 }, { persister })
    view.observer.setOptions(options)
    view.transport.revision = 1
    view.transport.streams[0]!.handlers.onEnd(terminated())
    await vi.advanceTimersByTimeAsync(250)
    const calls = view.transport.calls.length
    const refreshed = view.observer.refetch({ throwOnError: true }).catch((error: unknown) => error)
    await flush()
    const beforeAck = { data: view.query.state.data, calls: view.transport.calls.length, status: view.live.statusOf(view.query)?.state }

    view.transport.streams[1]!.handlers.onAck()
    await refreshed
    await flush()

    expect(beforeAck).toEqual({ data: displayed, calls, status: 'RECOVERING' })
    expect(view.query.state.data).toEqual({ pages: [{ homeFeed: { items: [{ title: 'revision-1-0' }], _golemNext: '1:1' } }], pageParams: [null] })
    expect(view.transport.calls).toHaveLength(calls + 1)
    expect(view.live.statusOf(view.query)?.state).toBe('LIVE')
  })

  it('does not duplicate HTTP when a live persister awaits its supplied query function', async () => {
    const base = setup()
    const persister = vi.fn<QueryPersister>((queryFn, context) => queryFn(context))
    const options = base.live.options(analyzer.analyze(STATE), { seed: 7 }, { persister })
    const observer = new QueryObserver(base.queryClient, options)
    cleanup.push(observer.subscribe(() => undefined))
    base.transport.streams[0]!.handlers.onAck()
    await flush()
    base.transport.revision = 1

    await observer.refetch({ throwOnError: true })

    expect(observer.getCurrentResult().data).toEqual({ state: { index: 1 } })
    expect(base.transport.calls).toHaveLength(2)
    expect(persister).toHaveBeenCalledTimes(2)
  })

  it('uses the admitted current live result when a persister returns its cached result', async () => {
    const failures: unknown[] = []
    const view = pages({}, 'live', (error) => failures.push(error))
    view.transport.streams[0]!.handlers.onAck()
    await flush()
    const displayed = view.query.state.data
    const persister: QueryPersister = async (queryFn, context) => {
      await queryFn(context)
      return displayed
    }
    view.observer.setOptions(view.live.continuationOptions(analyzer.analyze(PAGE), { seed: 7 }, { persister }))
    view.transport.revision = 1
    const calls = view.transport.calls.length

    await view.observer.refetch({ throwOnError: true })

    expect(view.transport.calls).toHaveLength(calls + 1)
    expect(view.query.state.data).toMatchObject({ pages: [{ homeFeed: { items: [{ title: 'revision-1-0' }] } }] })
    expect(view.query.state.error).toBeNull()
    expect(failures).toEqual([])
  })

  it.each(['cached-only', 'already-running'] as const)('retires a %s live delegate before current validation completes', async (kind) => {
    const failures: unknown[] = []
    const view = pages({}, 'live', (error) => failures.push(error))
    view.transport.streams[0]!.handlers.onAck()
    await flush()
    const displayed = view.query.state.data
    const calls = view.transport.calls.length
    let supplied: Parameters<QueryPersister> | undefined
    let admitted: Promise<unknown> | undefined
    const persister: QueryPersister = (...args) => {
      supplied = args
      if (kind === 'already-running') admitted = Promise.resolve(args[0](args[1])).catch((error: unknown) => error)
      return displayed
    }
    view.observer.setOptions(view.live.continuationOptions(analyzer.analyze(PAGE), { seed: 7 }, { persister }))
    view.transport.hold = true
    const refreshed = view.observer.refetch({ throwOnError: true }).catch((error: unknown) => error)
    await flush()
    const pending = view.transport.pending.length
    const refused = new GolemError({ message: 'late delegate refused', extensions: { code: 'FORBIDDEN' } })
    view.transport.readFailure = refused
    const late = await Promise.resolve(supplied![0](supplied![1])).catch((error: unknown) => error)
    const afterLate = { data: view.query.state.data, error: view.query.state.error }
    view.transport.readFailure = undefined
    view.transport.hold = false
    view.transport.revision = 1
    for (const request of view.transport.pending) request.resolve(view.transport.response(view.transport.calls[0]!))
    await refreshed
    await admitted
    await flush()

    expect(pending).toBe(1)
    expect(late).toBeInstanceOf(CancelledError)
    expect(afterLate).toEqual({ data: displayed, error: null })
    expect(view.transport.calls).toHaveLength(calls + 1)
    expect(view.query.state.data).toMatchObject({ pages: [{ homeFeed: { items: [{ title: 'revision-1-0' }] } }] })
    expect(failures).toEqual([])
  })

  it('refuses concurrent and repeated borrowed Native calls without repeating a stateful page function', async () => {
    const view = pages()
    view.transport.streams[0]!.handlers.onAck()
    await flush()
    const calls = view.transport.calls.length
    const refusals: unknown[] = []
    const persister: QueryPersister = async (queryFn, context) => {
      const current = Promise.resolve(queryFn(context))
      refusals.push(await Promise.resolve(queryFn(context)).catch((error: unknown) => error))
      const result = await current
      refusals.push(await Promise.resolve(queryFn(context)).catch((error: unknown) => error))
      return result
    }
    view.observer.setOptions(view.live.continuationOptions(analyzer.analyze(PAGE), { seed: 7 }, { persister }))
    view.transport.hold = true
    const refreshed = view.observer.refetch({ throwOnError: true }).catch((error: unknown) => error)
    await flush()
    const pending = view.transport.pending.length
    view.transport.hold = false
    for (const request of view.transport.pending) request.resolve(view.transport.response(view.transport.calls[0]!))
    await refreshed
    await flush()

    expect(pending).toBe(1)
    expect(refusals).toHaveLength(2)
    expect(refusals.every((error) => error instanceof CancelledError)).toBe(true)
    expect(view.transport.calls).toHaveLength(calls + 1)
    expect(view.observer.getCurrentResult().isSuccess).toBe(true)
  })

  it.each(['passthrough', 'cached'] as const)('retains the current exhausted live page chain with a %s persister', async (kind) => {
    const failures: unknown[] = []
    const view = pages({}, 'live', (error) => failures.push(error))
    await threePages(view)
    await view.observer.fetchNextPage()
    expect(view.observer.getCurrentResult().hasNextPage).toBe(false)
    const displayed = view.query.state.data
    const calls = view.transport.calls.length
    const persister: QueryPersister = (queryFn, context) => kind === 'cached' ? displayed : queryFn(context)
    view.observer.setOptions(view.live.continuationOptions(analyzer.analyze(PAGE), { seed: 7 }, { persister }))

    const result = await view.observer.fetchNextPage({ throwOnError: true }).catch((error: unknown) => error)
    await flush()

    expect(result).not.toBeInstanceOf(Error)
    expect(view.query.state.data).toBe(displayed)
    expect(view.transport.calls).toHaveLength(calls)
    expect(failures).toEqual([])
    expect(view.live.statusOf(view.query)?.state).toBe('LIVE')
  })

  it('refreshes an exhausted invalidated continuation chain without certifying a no-op as fresh', async () => {
    const view = pages()
    await threePages(view)
    await view.observer.fetchNextPage()
    const displayed = view.query.state.data
    const calls = view.transport.calls.length
    const persister: QueryPersister = () => displayed
    view.observer.setOptions(view.live.continuationOptions(analyzer.analyze(PAGE), { seed: 7 }, { persister }))
    await view.queryClient.invalidateQueries({ queryKey: view.query.queryKey, exact: true, refetchType: 'none' })
    view.transport.revision = 1

    await view.observer.fetchNextPage()
    await flush()

    expect(view.query.state.data).toMatchObject({ pages: [
      { homeFeed: { items: [{ title: 'revision-1-0' }] } },
      { homeFeed: { items: [] } },
      { homeFeed: { items: [{ title: 'revision-1-2' }] } },
      { homeFeed: { items: [{ title: 'revision-1-3' }] } },
    ] })
    expect(view.transport.calls).toHaveLength(calls + 4)
    expect(view.live.statusOf(view.query)?.state).toBe('LIVE')
  })

  for (const mode of ['live','static'] as const) {
    for (const custom of [false, true]) {
      it.each(['same', 'distinct'] as const)(`supports %s ${mode} Golem option defaults with ${custom ? 'a captured custom' : 'no custom'} persister`, async (wrapper) => {
        const base = setup()
        const persister = vi.fn<QueryPersister>((queryFn, context) => queryFn(context))
        const registered = mode === 'live'
          ? base.live.options(analyzer.analyze(STATE), { seed: 7 }, custom ? { persister } : {})
          : base.live.staticOptions(analyzer.analyzeStatic(STATE), { seed: 7 }, custom ? { persister } : {})
        const defaults = { ...registered }
        let resolutions = 0
        Object.defineProperty(defaults, 'persister', { enumerable: true, get: () => {
          if (++resolutions > 12) throw new Error('recursive Golem default persister delegation')
          return registered.persister
        } })
        base.queryClient.setQueryDefaults(registered.queryKey, defaults)
        const options = wrapper === 'same' ? registered : mode === 'live'
          ? base.live.options(analyzer.analyze(STATE), { seed: 7 })
          : base.live.staticOptions(analyzer.analyzeStatic(STATE), { seed: 7 })
        const observer = new QueryObserver(base.queryClient, options)
        cleanup.push(observer.subscribe(() => undefined))
        if (mode === 'live') base.transport.streams[0]!.handlers.onAck()
        await flush()

        expect(observer.getCurrentResult().isSuccess).toBe(true)
        expect(observer.getCurrentResult().data).toEqual({ state: { index: 0 } })
        expect(persister).toHaveBeenCalledTimes(custom ? 1 : 0)
      })
    }

    it(`does not let a ${mode} persister restore cached data after intercepting an unsafe HTTP refusal`, async () => {
      const failures: unknown[] = []
      const view = pages({}, mode, (failure) => failures.push(failure))
      if (mode === 'live') view.transport.streams[0]!.handlers.onAck()
      await flush()
      const displayed = view.query.state.data
      const error = new GolemError({ message: 'refused', extensions: { code: 'FORBIDDEN' } })
      let dataAfterRefusal: unknown = displayed
      let intercepted: unknown
      const persister: QueryPersister = async (queryFn, context) => {
        try { return await queryFn(context) }
        catch (failure) {
          intercepted = failure
          dataAfterRefusal = view.query.state.data
          return displayed
        }
      }
      const options = mode === 'live'
        ? view.live.continuationOptions(analyzer.analyze(PAGE), { seed: 7 }, { persister })
        : view.live.staticContinuationOptions(analyzer.analyzeStatic(PAGE), { seed: 7 }, { persister })
      view.observer.setOptions(options)
      view.transport.readFailure = error

      await expect(view.observer.refetch({ throwOnError: true })).rejects.toBe(error)
      await flush()

      expect(intercepted).toBe(error)
      expect(dataAfterRefusal).toBeUndefined()
      expect(view.query.state.data).toBeUndefined()
      expect(view.query.state.error).toBe(error)
      expect(view.query.state.status).toBe('error')
      expect(failures).toEqual([error])
      expect(view.observer.getCurrentResult().errorUpdateCount).toBe(1)
    })

    it.each(['invalidate', 'reset'] as const)(`fences an obsolete ${mode} persister rejection after %s`, async (boundary) => {
      const failures: unknown[] = []
      const view = pages({}, mode, (failure) => failures.push(failure))
      if (mode === 'live') view.transport.streams[0]!.handlers.onAck()
      await flush()
      const displayed = view.query.state.data
      const held = deferred<unknown>()
      const successor = deferred<unknown>()
      let first = true
      const persister: QueryPersister = () => {
        if (!first) return successor.promise
        first = false
        return held.promise
      }
      const options = mode === 'live'
        ? view.live.continuationOptions(analyzer.analyze(PAGE), { seed: 7 }, { persister })
        : view.live.staticContinuationOptions(analyzer.analyzeStatic(PAGE), { seed: 7 }, { persister })
      view.observer.setOptions(options)
      const refreshed = view.observer.refetch({ throwOnError: true }).catch((error: unknown) => error)
      await flush()
      if (boundary === 'reset') await view.live.resetSession()
      else await view.queryClient.invalidateQueries({ queryKey: view.query.queryKey, exact: true, refetchType: 'none' })
      held.reject(new GolemError({ message: 'obsolete refused', extensions: { code: 'FORBIDDEN' } }))
      await refreshed
      await flush()

      expect(view.query.state.data).toBe(boundary === 'reset' ? undefined : displayed)
      expect(view.query.state.error).toBeNull()
      expect(failures).toEqual([])
    })

    it.each(['global', 'caller'] as const)(`clears retained ${mode} data before a %s persister refusal reaches observers`, async (scope) => {
      for (const { error, clear } of refusals) {
        const failures: unknown[] = []
        const view = pages({}, mode, (failure) => failures.push(failure))
        if (mode === 'live') view.transport.streams[0]!.handlers.onAck()
        await flush()
        const displayed = view.query.state.data
        const calls = view.transport.calls.length
        const persister: QueryPersister = async () => { throw error }
        if (scope === 'global') view.queryClient.setDefaultOptions({ queries: { ...view.queryClient.getDefaultOptions().queries, persister } })
        else {
          const options = mode === 'live'
            ? view.live.continuationOptions(analyzer.analyze(PAGE), { seed: 7 }, { persister })
            : view.live.staticContinuationOptions(analyzer.analyzeStatic(PAGE), { seed: 7 }, { persister })
          view.observer.setOptions(options)
        }
        const observed: Array<{ data: unknown; error: unknown }> = []
        cleanup.push(view.observer.subscribe((result) => observed.push({ data: result.data, error: result.error })))

        await expect(view.observer.refetch({ throwOnError: true })).rejects.toBe(error)
        await flush()

        expect(view.transport.calls).toHaveLength(calls)
        expect(view.query.state.data).toBe(clear ? undefined : displayed)
        expect(view.query.state.error).toBe(error)
        expect(view.query.state.status).toBe('error')
        expect(failures).toEqual([error])
        expect(view.observer.getCurrentResult().errorUpdateCount).toBe(1)
        expect(observed.some((result) => result.error === error)).toBe(true)
        if (clear) expect(observed.filter((result) => result.error === error).every((result) => result.data === undefined)).toBe(true)
      }
    })

    it.each(['settled', 'overlapping'] as const)(`cancels a retired ${mode} persister delegate after its cached return during %s work`, async (phase) => {
      const failures: unknown[] = []
      const view = pages({}, mode, (failure) => failures.push(failure))
      if (mode === 'live') view.transport.streams[0]!.handlers.onAck()
      await flush()
      const displayed = view.query.state.data
      let retained: Parameters<QueryPersister> | undefined
      let restore = true
      const persister: QueryPersister = async (...args) => {
        retained ??= args
        return restore ? displayed : args[0](args[1])
      }
      const options = mode === 'live'
        ? view.live.continuationOptions(analyzer.analyze(PAGE), { seed: 7 }, { persister })
        : view.live.staticContinuationOptions(analyzer.analyzeStatic(PAGE), { seed: 7 }, { persister })
      view.observer.setOptions(options)
      await view.observer.refetch({ throwOnError: true })
      expect(retained).toBeDefined()
      let refreshed: Promise<unknown> | undefined
      if (phase === 'overlapping') {
        restore = false
        view.transport.hold = true
        refreshed = view.observer.refetch({ throwOnError: true }).catch((error: unknown) => error)
        await flush()
        expect(view.transport.pending).toHaveLength(1)
      }
      const refused = new GolemError({ message: 'background refused', extensions: { code: 'FORBIDDEN' } })
      view.transport.readFailure = refused
      await expect(retained![0](retained![1])).rejects.toBeInstanceOf(CancelledError)
      const afterRefusal = { data: view.query.state.data, error: view.query.state.error, status: view.query.state.status }
      view.transport.readFailure = undefined
      view.transport.hold = false
      if (phase === 'overlapping') view.transport.pending[0]!.resolve(view.transport.response(view.transport.calls[0]!))
      await refreshed
      await flush()

      expect(afterRefusal).toEqual({ data: displayed, error: null, status: 'success' })
      expect(failures).toEqual([])
      if (mode === 'live') expect(view.live.statusOf(view.query)?.state).toBe('LIVE')
    })

    it.each(['invalidate', 'reset'] as const)(`fences a restored ${mode} persister result across the settlement %s boundary`, async (boundary) => {
      const view = pages({}, mode)
      if (mode === 'live') view.transport.streams[0]!.handlers.onAck()
      await flush()
      const displayed = view.query.state.data
      const restored = { pages: [{ homeFeed: { items: [{ title: 'obsolete-restored' }], _golemNext: null } }], pageParams: [null] }
      const hold = deferred<unknown>()
      let first = true
      const persister: QueryPersister = async () => {
        if (!first) return hold.promise
        first = false
        return restored
      }
      const options = mode === 'live'
        ? view.live.continuationOptions(analyzer.analyze(PAGE), { seed: 7 }, { persister })
        : view.live.staticContinuationOptions(analyzer.analyzeStatic(PAGE), { seed: 7 }, { persister })
      view.observer.setOptions(options)
      let intercept = true
      let reset: Promise<void> | undefined
      const seen: unknown[] = []
      cleanup.push(view.observer.subscribe((result) => seen.push(result.data)))
      view.query.setOptions({ ...view.query.options, structuralSharing: (previous, next) => {
        if (intercept) {
          intercept = false
          if (boundary === 'reset') reset = view.live.resetSession()
          else void view.queryClient.invalidateQueries({ queryKey: view.query.queryKey, exact: true, refetchType: 'none' })
        }
        return view.live.structuralSharing(previous, next)
      } })

      await view.queryClient.refetchQueries({ queryKey: view.query.queryKey, exact: true })
      await reset
      await flush()

      expect(view.query.state.data).toBe(boundary === 'reset' ? undefined : displayed)
      expect(JSON.stringify(seen)).not.toContain('obsolete-restored')
    })

    it.each(['global', 'query', 'caller'] as const)(`preserves the %s persister and releases managed ${mode} read ownership`, async (scope) => {
      const failures: unknown[] = []
      const base = setup(manifest, (error) => failures.push(error))
      const observed: Array<{ query: Query; signal: AbortSignal }> = []
      const delegate: QueryPersister = async (queryFn, context, query) => {
        observed.push({ query, signal: context.signal })
        expect(context.client).toBe(base.queryClient)
        expect(base.queryClient.getQueryCache().find({ queryKey: context.queryKey, exact: true })).toBe(query)
        return queryFn(context)
      }
      const globalPersister = vi.fn(delegate)
      const queryPersister = vi.fn(delegate)
      const callerPersister = vi.fn(delegate)
      base.queryClient.setDefaultOptions({ queries: { ...base.queryClient.getDefaultOptions().queries, persister: globalPersister } })
      if (scope !== 'global') base.queryClient.setQueryDefaults(['golem'], { persister: queryPersister })
      const execution = scope === 'caller' ? { persister: callerPersister } : {}
      const options = mode === 'live'
        ? base.live.continuationOptions(analyzer.analyze(PAGE), { seed: 7 }, execution)
        : base.live.staticContinuationOptions(analyzer.analyzeStatic(PAGE), { seed: 7 }, execution)
      const observer = new InfiniteQueryObserver<unknown, Error, InfiniteData<unknown, ContinuationPageParam>, readonly unknown[], ContinuationPageParam>(base.queryClient, options)
      const stop = observer.subscribe(() => undefined)
      cleanup.push(stop)
      const query = base.queryClient.getQueryCache().find({ queryKey: options.queryKey, exact: true })!
      if (mode === 'live') base.transport.streams[0]!.handlers.onAck()
      await flush()
      expect(observer.getCurrentResult().isSuccess).toBe(true)
      expect(observed).toHaveLength(1)
      const selected = scope === 'global' ? globalPersister : scope === 'query' ? queryPersister : callerPersister
      expect(selected).toHaveBeenCalledTimes(1)
      expect([globalPersister, queryPersister, callerPersister].filter((persister) => persister !== selected).every((persister) => persister.mock.calls.length === 0)).toBe(true)
      const displayed = query.state.data
      const refused = new GolemError({ message: 'refused', extensions: { code: 'FORBIDDEN' } })
      base.transport.readFailure = refused

      await expect(options.queryFn({ client: base.queryClient, queryKey: options.queryKey, meta: options.meta, direction: 'forward', signal: observed[0]!.signal, pageParam: null })).rejects.toBe(refused)
      expect(query.state.data).toBe(displayed)
      expect(query.state.status).toBe('success')
      await expect(observer.refetch({ throwOnError: true })).rejects.toBe(refused)
      await flush()

      expect(selected).toHaveBeenCalledTimes(2)
      expect(query.state.data).toBeUndefined()
      expect(query.state.error).toBe(refused)
      expect(query.state.status).toBe('error')
      expect(failures).toEqual([refused])
    })

    it.each(refusals)(`handles retained ${mode} pages and reports $label from a replacement read`, async ({error,clear}) => {
      const failures: unknown[] = []
      const view = pages({}, mode, (failure) => failures.push(failure))
      if (mode === 'live') view.transport.streams[0]!.handlers.onAck()
      await flush(); await view.observer.refetch()
      await view.observer.fetchNextPage(); await view.observer.fetchNextPage()
      const displayed = view.query.state.data
      expect(displayed).toBeDefined()
      const observed: Array<{ data: unknown; error: unknown }> = []
      cleanup.push(view.observer.subscribe((result) => observed.push({ data: result.data, error: result.error })))
      view.transport.readFailure = error
      await expect(view.observer.refetch({throwOnError:true})).rejects.toBe(error)
      await flush()
      expect(view.query.state.data).toBe(clear ? undefined : displayed)
      expect(view.query.state.status).toBe('error')
      expect(failures).toEqual([error])
      expect(view.observer.getCurrentResult().failureCount).toBe(1)
      expect(view.observer.getCurrentResult().errorUpdateCount).toBe(1)
      expect(view.observer.getCurrentResult().isFetched).toBe(true)
      expect(observed.some((result) => result.error === error)).toBe(true)
      if (clear) expect(observed.filter((result) => result.error === error).every((result) => result.data === undefined)).toBe(true)
    })

    it(`keeps a managed ${mode} read intact when an independent same-key read is forbidden`, async () => {
      const failures: unknown[] = []
      const view = pages({}, mode, (failure) => failures.push(failure))
      if (mode === 'live') view.transport.streams[0]!.handlers.onAck()
      await flush(); await view.observer.fetchNextPage()
      const displayed = view.query.state.data
      const error = new GolemError({ message: 'independent read refused', extensions: { code: 'FORBIDDEN' } })
      view.transport.readFailure = error

      await expect(independentPage(view)).rejects.toBe(error)
      await flush()

      expect(view.query.state.data).toBe(displayed)
      expect(view.observer.getCurrentResult().isSuccess).toBe(true)
      expect(view.observer.getCurrentResult().error).toBeNull()
      expect(failures).toEqual([])
      if (mode === 'live') {
        expect(view.live.statusOf(view.query)?.state).toBe('LIVE')
        expect(view.transport.streams.every((stream) => !stream.stopped)).toBe(true)
      }
    })

    it(`does not retire a concurrent managed ${mode} refetch after an independent refusal`, async () => {
      const failures: unknown[] = []
      const view = pages({}, mode, (failure) => failures.push(failure))
      if (mode === 'live') view.transport.streams[0]!.handlers.onAck()
      await flush()
      const displayed = view.query.state.data
      view.transport.hold = true
      const refreshed = view.observer.refetch({ throwOnError: true }).then((result) => ({ result, error: undefined }), (error: unknown) => ({ result: undefined, error }))
      await flush()
      expect(view.transport.pending).toHaveLength(1)
      const error = new GolemError({ message: 'independent read refused', extensions: { code: 'FORBIDDEN' } })
      view.transport.readFailure = error
      await expect(independentPage(view)).rejects.toBe(error)
      const afterRefusal = { data: view.query.state.data, error: view.query.state.error }
      view.transport.readFailure = undefined
      view.transport.hold = false
      view.transport.revision = 1
      view.transport.pending[0]!.resolve(view.transport.response(view.transport.calls[0]!))
      const outcome = await refreshed
      await flush()

      expect(afterRefusal).toEqual({ data: displayed, error: null })
      expect(outcome.error).toBeUndefined()
      expect(outcome.result?.data?.pages).toEqual([{ homeFeed: { items: [{ title: 'revision-1-0' }], _golemNext: '1:1' } }])
      expect(failures).toEqual([])
    })

    it.each(['success', 'failure'] as const)(`fences an obsolete independent ${mode} page %s after invalidation`, async (settlement) => {
      const failures: unknown[] = []
      const view = pages({}, mode, (failure) => failures.push(failure))
      if (mode === 'live') view.transport.streams[0]!.handlers.onAck()
      await flush()
      const displayed = view.query.state.data
      view.transport.hold = true
      const obsolete = expect(independentPage(view)).rejects.toBeInstanceOf(CancelledError)
      await flush()
      expect(view.transport.pending).toHaveLength(1)
      await view.queryClient.invalidateQueries({ queryKey: view.query.queryKey, exact: true, refetchType: 'none' })
      if (settlement === 'success') view.transport.pending[0]!.resolve({ homeFeed: { items: [{ title: 'obsolete' }], _golemNext: null } })
      else view.transport.pending[0]!.reject(new Error('obsolete network failure'))
      await obsolete
      await flush()

      expect(view.query.state.data).toBe(displayed)
      expect(view.observer.getCurrentResult().isSuccess).toBe(true)
      expect(view.observer.getCurrentResult().error).toBeNull()
      expect(failures).toEqual([])
    })
  }

  it('ignores a retired invalidation callback after a same-key successor has loaded', async () => {
    const view = pages(); await threePages(view)
    const retired = view.query
    const callback = readGolemMeta(retired)!.invalidate
    view.stop()
    view.queryClient.removeQueries({queryKey:retired.queryKey,exact:true})
    const successor = new InfiniteQueryObserver<unknown, Error, InfiniteData<unknown, ContinuationPageParam>, readonly unknown[], ContinuationPageParam>(view.queryClient, view.options)
    cleanup.push(successor.subscribe(() => undefined))
    view.transport.streams[1]!.handlers.onAck(); await flush()
    await successor.fetchNextPage(); await successor.fetchNextPage()
    callback(retired)
    await successor.fetchNextPage(); await flush()
    expect(successor.getCurrentResult().data?.pages).toHaveLength(4)
    expect(view.transport.streams).toHaveLength(2)
  })

  it('waits for ack, then refetches a scalar-only result on terminal invalidation without row packets',async()=>{
    const view=setup();const options=view.live.options(analyzer.analyze(STATE),{seed:7})
    const observer=new QueryObserver(view.queryClient,options);cleanup.push(observer.subscribe(()=>undefined))
    const query=view.queryClient.getQueryCache().find({queryKey:options.queryKey,exact:true})!
    expect(view.transport.calls).toHaveLength(0);expect(view.transport.streams).toHaveLength(1)
    view.transport.streams[0]!.handlers.onAck();await flush();expect(query.state.data).toEqual({state:{index:0}})
    view.transport.revision=1;view.transport.streams[0]!.handlers.onEnd(terminated())
    expect(query.state.data).toEqual({state:{index:0}});expect(view.live.statusOf(query)?.state).toBe('RECOVERING')
    await vi.advanceTimersByTimeAsync(250);expect(view.transport.calls).toHaveLength(1)
    view.transport.streams[1]!.handlers.onAck();await flush()
    expect(query.state.data).toEqual({state:{index:1}});expect(view.transport.calls).toHaveLength(2)
  })
  it('rejects any data packet before row parsing or patching',async()=>{
    const view=setup();const options=view.live.options(analyzer.analyze(STATE),{seed:7})
    const observer=new QueryObserver(view.queryClient,options);cleanup.push(observer.subscribe(()=>undefined))
    const query=view.queryClient.getQueryCache().find({queryKey:options.queryKey,exact:true})!
    view.transport.streams[0]!.handlers.onAck();await flush()
    view.transport.streams[0]!.handlers.onEvent({data:{stateChanges:true}})
    expect(query.state.data).toBeUndefined();expect(view.live.statusOf(query)?.state).toBe('FAILED')
    expect(view.live.statusOf(query)?.error).toBeInstanceOf(GolemProtocolError)
    expect(view.live.statusOf(query)?.error?.message).toContain('unexpected data packet')
  })
  it('refreshes a live continuation chain and prevents an old in-flight page from appending',async()=>{
    const view=pages();await threePages(view)
    view.transport.hold=true;void view.observer.fetchNextPage();await flush()
    expect(view.transport.pending).toHaveLength(1)
    const displayed=view.query.state.data
    view.transport.streams[0]!.handlers.onEnd(terminated());expect(view.query.state.data).toBe(displayed)
    view.transport.revision=1;view.transport.hold=false
    await vi.advanceTimersByTimeAsync(250);view.transport.streams[1]!.handlers.onAck();await flush()
    expect(view.observer.getCurrentResult().data?.pageParams).toEqual([null,'1:1','1:2'])
    expect(view.transport.calls.at(-1)!.variables).toEqual({seed:7,golemAfter:'1:2'})
    view.transport.pending[0]!.resolve({homeFeed:{items:[{title:'stale-page'}],_golemNext:null}});await flush()
    expect(view.observer.getCurrentResult().data?.pages).toHaveLength(3)
    expect(JSON.stringify(view.query.state.data)).not.toContain('stale-page')
  })
  it('honors refetchType:none while retaining pages and fencing an old append', async () => {
    const view=pages();await threePages(view)
    const displayed=view.query.state.data
    view.transport.hold=true;void view.observer.fetchNextPage();await flush()
    const before=view.transport.calls.length
    await view.queryClient.invalidateQueries({queryKey:view.query.queryKey,exact:true,refetchType:'none'})
    expect(view.query.state.data).toBe(displayed);expect(view.live.statusOf(view.query)?.state).toBe('LIVE')
    await vi.advanceTimersByTimeAsync(1000);expect(view.transport.calls).toHaveLength(before)
    view.transport.hold=false;view.transport.revision=1;await view.observer.refetch()
    expect(view.observer.getCurrentResult().data?.pageParams).toEqual([null,'1:1','1:2'])
    view.transport.pending[0]!.resolve({homeFeed:{items:[{title:'obsolete'}],_golemNext:null}});await flush()
    expect(JSON.stringify(view.query.state.data)).not.toContain('obsolete')
    view.transport.revision=2;await view.queryClient.invalidateQueries({queryKey:view.query.queryKey,exact:true})
    expect(view.observer.getCurrentResult().data?.pageParams).toEqual([null,'2:1','2:2'])
  })
  it('conservatively refreshes an opaque live page after an own scoped model write', async () => {
    const view = pages(); await threePages(view)
    const mutations = new Mutations({ queryClient: view.queryClient, transport: view.transport, manifest })
    view.transport.revision = 1
    await mutations.execute('mutation{updateMovie{title}}'); await flush()
    expect(view.observer.getCurrentResult().data?.pageParams).toEqual([null,'1:1','1:2'])
    expect(view.observer.getCurrentResult().data?.pages).toHaveLength(3)
    expect(view.transport.calls.at(-1)!.variables).toEqual({ seed: 7, golemAfter:'1:2' })
  })
  it('fences an inactive cached continuation invalidate and starts a new population after a subscription gap',async()=>{
    const view=pages();await threePages(view)
    const displayed=view.query.state.data
    view.stop();await vi.advanceTimersByTimeAsync(1000)
    expect(view.live.statusOf(view.query)).toBeUndefined()
    view.transport.hold=true
    void view.queryClient.refetchQueries({queryKey:view.query.queryKey,exact:true,type:'all'});await flush()
    expect(view.transport.pending).toHaveLength(1)
    await view.queryClient.invalidateQueries({queryKey:view.query.queryKey,exact:true,refetchType:'none'})
    expect(view.query.state.data).toBe(displayed)
    view.transport.pending[0]!.resolve({homeFeed:{items:[{title:'inactive-obsolete'}],_golemNext:null}});await flush()
    expect(view.query.state.data).toBe(displayed)
    view.transport.hold=false;view.transport.revision=1
    cleanup.push(view.observer.subscribe(()=>undefined))
    expect(view.transport.streams).toHaveLength(2)
    view.transport.streams[1]!.handlers.onAck();await flush()
    expect(view.observer.getCurrentResult().data?.pageParams).toEqual([null])
    expect(view.transport.calls.at(-1)!.variables).toEqual({seed:7})
  })
  it('fences an inactive full-refetch result after retryer resolution but before cache commit', async () => {
    const view = pages()
    await threePages(view)
    const displayed=view.query.state.data
    view.stop()
    await vi.advanceTimersByTimeAsync(1000)
    expect(view.live.statusOf(view.query)).toBeUndefined()
    let invalidating: Promise<void> | undefined
    let cancellationWasTooLate = false
    view.query.setOptions({ ...view.query.options, structuralSharing: (previous, next) => {
      if (invalidating === undefined) {
        // This callback is inside real Query.setData after retryer settlement.
        // There is no active Entry; cancel alone can no longer stop the commit.
        invalidating = view.queryClient.invalidateQueries({ queryKey: view.query.queryKey, exact: true, refetchType: 'none' })
        cancellationWasTooLate = view.transport.calls.at(-1)!.signal?.aborted === false
      }
      return view.live.structuralSharing(previous, next)
    } })
    view.transport.revision = 1
    await view.queryClient.refetchQueries({ queryKey: view.query.queryKey, exact: true, type: 'all' })
    await invalidating
    expect(cancellationWasTooLate).toBe(true)
    expect(view.transport.calls).toHaveLength(6)
    expect(view.query.state.data).toBe(displayed)
    expect(view.query.state.fetchStatus).toBe('idle')
    expect(view.live.statusOf(view.query)).toBeUndefined()
    expect(view.transport.streams).toHaveLength(1)
  })

  it('retains a quick remount chain but discards cached pages when reopening after close grace',async()=>{
    const view=pages();await threePages(view)
    const cached=view.query.state.data
    view.stop();await vi.advanceTimersByTimeAsync(100)
    const quickStop=view.observer.subscribe(()=>undefined);cleanup.push(quickStop)
    expect(view.query.state.data).toBe(cached);expect(view.transport.streams).toHaveLength(1)
    quickStop();await vi.advanceTimersByTimeAsync(1000)
    view.transport.revision=1
    cleanup.push(view.observer.subscribe(()=>undefined))
    expect(view.query.state.data).toBeUndefined()
    expect(view.transport.streams).toHaveLength(2)
    view.transport.streams[1]!.handlers.onAck();await flush()
    expect(view.observer.getCurrentResult().data?.pageParams).toEqual([null])
    expect(view.transport.calls.at(-1)!.variables).toEqual({seed:7})
  })
})
