import { useCallback, useMemo, useSyncExternalStore } from 'react'
import {
  hashKey,
  useInfiniteQuery,
  MutationObserver,
  notifyManager,
  useQuery,
  type InfiniteData,
  type MutateOptions,
  type UseInfiniteQueryOptions,
  type UseInfiniteQueryResult,
  type UseMutateAsyncFunction,
  type UseMutateFunction,
  type UseMutationOptions,
  type UseMutationResult,
  type UseQueryOptions,
  type UseQueryResult,
} from '@tanstack/react-query'
import type { ContinuationPageParam, GolemReadExecutionOptions } from '@eleven-am/golem-client'
import { useGolemClient } from './context.js'
import type { GolemDocument, ResultFor, VariablesFor } from './types.js'

type Variables = Readonly<Record<string, unknown>>

function readExecution(persister: unknown): GolemReadExecutionOptions {
  return { persister: persister as GolemReadExecutionOptions['persister'] }
}

export type GolemQueryOptions<TData, TSelected = TData> = Omit<UseQueryOptions<TData, Error, TSelected, readonly unknown[]>, 'queryKey' | 'queryFn' | 'meta' | 'structuralSharing'>

type GolemPagedQueryOptions<TPage, TSelected, TPageParam> = Omit<
  Parameters<typeof useInfiniteQuery<TPage, Error, TSelected, readonly unknown[], TPageParam>>[0],
  'queryKey' | 'queryFn' | 'meta' | 'structuralSharing' | 'initialPageParam' | 'getNextPageParam'
>

export type GolemInfiniteQueryOptions<TPage, TSelected = InfiniteData<TPage, ContinuationPageParam>> = GolemPagedQueryOptions<TPage, TSelected, ContinuationPageParam>

export type GolemContinuationQueryOptions<TPage, TSelected = InfiniteData<TPage, ContinuationPageParam>> = GolemPagedQueryOptions<TPage, TSelected, ContinuationPageParam>

export type GolemMutationOptions<TData, TVariables, TContext = unknown> = Omit<UseMutationOptions<TData, Error, TVariables, TContext>, 'mutationFn'> & { readonly keepalive?: boolean }

export function useGolemQuery<TDocument extends GolemDocument, TSelected = ResultFor<TDocument>>(
  document: TDocument,
  variables?: VariablesFor<TDocument>,
  options?: GolemQueryOptions<ResultFor<TDocument>, TSelected>,
): UseQueryResult<TSelected, Error> {
  const client = useGolemClient()
  const variablesHash = hashKey([variables ?? {}])
  const persister = options?.persister
  const base = useMemo(() => client.queryOptions(document, (variables ?? {}) as Variables, readExecution(persister)), [client, document, variablesHash, persister])
  return useQuery({ ...options, ...base } as UseQueryOptions<ResultFor<TDocument>, Error, TSelected, readonly unknown[]>)
}

export function useGolemStaticQuery<TDocument extends GolemDocument, TSelected = ResultFor<TDocument>>(
  document: TDocument,
  variables?: VariablesFor<TDocument>,
  options?: GolemQueryOptions<ResultFor<TDocument>, TSelected>,
): UseQueryResult<TSelected, Error> {
  const client = useGolemClient()
  const variablesHash = hashKey([variables ?? {}])
  const persister = options?.persister
  const base = useMemo(() => client.staticQueryOptions(document, (variables ?? {}) as Variables, readExecution(persister)), [client, document, variablesHash, persister])
  return useQuery({ ...options, ...base } as UseQueryOptions<ResultFor<TDocument>, Error, TSelected, readonly unknown[]>)
}

export function useGolemInfiniteQuery<TDocument extends GolemDocument, TSelected = InfiniteData<ResultFor<TDocument>, ContinuationPageParam>>(
  document: TDocument,
  variables?: VariablesFor<TDocument>,
  options?: GolemInfiniteQueryOptions<ResultFor<TDocument>, TSelected>,
): UseInfiniteQueryResult<TSelected, Error> {
  const client = useGolemClient()
  const variablesHash = hashKey([variables ?? {}])
  const persister = options?.persister
  const base = useMemo(() => client.infiniteQueryOptions(document, (variables ?? {}) as Variables, readExecution(persister)), [client, document, variablesHash, persister])
  return useInfiniteQuery({ ...options, ...base } as unknown as UseInfiniteQueryOptions<ResultFor<TDocument>, Error, TSelected, readonly unknown[], ContinuationPageParam>)
}

export function useGolemStaticInfiniteQuery<TDocument extends GolemDocument, TSelected = InfiniteData<ResultFor<TDocument>, ContinuationPageParam>>(
  document: TDocument,
  variables?: VariablesFor<TDocument>,
  options?: GolemInfiniteQueryOptions<ResultFor<TDocument>, TSelected>,
): UseInfiniteQueryResult<TSelected, Error> {
  const client = useGolemClient()
  const variablesHash = hashKey([variables ?? {}])
  const persister = options?.persister
  const base = useMemo(() => client.staticInfiniteQueryOptions(document, (variables ?? {}) as Variables, readExecution(persister)), [client, document, variablesHash, persister])
  return useInfiniteQuery({ ...options, ...base } as unknown as UseInfiniteQueryOptions<ResultFor<TDocument>, Error, TSelected, readonly unknown[], ContinuationPageParam>)
}

export function useGolemContinuationQuery<TDocument extends GolemDocument, TSelected = InfiniteData<ResultFor<TDocument>, ContinuationPageParam>>(
  document: TDocument,
  variables?: VariablesFor<TDocument>,
  options?: GolemContinuationQueryOptions<ResultFor<TDocument>, TSelected>,
): UseInfiniteQueryResult<TSelected, Error> {
  const client = useGolemClient()
  const variablesHash = hashKey([variables ?? {}])
  const persister = options?.persister
  const base = useMemo(() => client.continuationQueryOptions(document, (variables ?? {}) as Variables, readExecution(persister)), [client, document, variablesHash, persister])
  return useInfiniteQuery({ ...options, ...base } as unknown as UseInfiniteQueryOptions<ResultFor<TDocument>, Error, TSelected, readonly unknown[], ContinuationPageParam>)
}

export function useGolemStaticContinuationQuery<TDocument extends GolemDocument, TSelected = InfiniteData<ResultFor<TDocument>, ContinuationPageParam>>(
  document: TDocument,
  variables?: VariablesFor<TDocument>,
  options?: GolemContinuationQueryOptions<ResultFor<TDocument>, TSelected>,
): UseInfiniteQueryResult<TSelected, Error> {
  const client = useGolemClient()
  const variablesHash = hashKey([variables ?? {}])
  const persister = options?.persister
  const base = useMemo(() => client.staticContinuationQueryOptions(document, (variables ?? {}) as Variables, readExecution(persister)), [client, document, variablesHash, persister])
  return useInfiniteQuery({ ...options, ...base } as unknown as UseInfiniteQueryOptions<ResultFor<TDocument>, Error, TSelected, readonly unknown[], ContinuationPageParam>)
}

export function useGolemMutation<TDocument extends GolemDocument, TContext = unknown>(
  document: TDocument,
  options?: GolemMutationOptions<ResultFor<TDocument>, VariablesFor<TDocument>, TContext>,
): UseMutationResult<ResultFor<TDocument>, Error, VariablesFor<TDocument>, TContext> {
  const client = useGolemClient()
  type Data = ResultFor<TDocument>
  type Vars = VariablesFor<TDocument>
  type Observer = MutationObserver<Data, Error, Vars, TContext>
  const { keepalive, ...supplied } = options ?? {}
  // Default before forcing retry:false: application defaults cannot replay a
  // mutation whose commit may already have happened.
  const mutation = client.queryClient.defaultMutationOptions(supplied)
  const binding = useMemo(() => {
    let observer: Observer = new MutationObserver<Data, Error, Vars, TContext>(client.queryClient, { retry: false })
    let stop: (() => void) | undefined
    let stopReset: (() => void) | undefined
    const listeners = new Set<() => void>()
    const notify = () => { for (const listener of listeners) listener() }
    return {
      current: () => observer,
      snapshot: () => observer.getCurrentResult(),
      subscribe(listener: () => void) {
        listeners.add(listener)
        if (stop === undefined) stop = observer.subscribe(notifyManager.batchCalls(notify))
        if (stopReset === undefined) stopReset = client.onSessionReset(() => { observer.reset(); notify() })
        return () => {
          listeners.delete(listener)
          if (listeners.size === 0) { stop?.(); stop = undefined; stopReset?.(); stopReset = undefined }
        }
      },
      invoke(next: Observer, variables: Vars, callbacks?: MutateOptions<Data, Error, Vars, TContext>) {
        stop?.()
        observer = next
        stop = listeners.size === 0 ? undefined : observer.subscribe(notifyManager.batchCalls(notify))
        const pending = observer.mutate(variables, callbacks)
        notify()
        return pending
      },
    }
  }, [client])
  const observer = binding.current()
  observer.setOptions({ ...mutation, meta: { ...mutation.meta, golem: { kind: 'mutation' } }, mutationFn: observer.options.mutationFn, retry: false })
  const result = useSyncExternalStore(binding.subscribe, binding.snapshot, binding.snapshot)
  const mutateAsync = useCallback<UseMutateAsyncFunction<Data, Error, Vars, TContext>>((...args: Parameters<UseMutateAsyncFunction<Data, Error, Vars, TContext>>) => {
    // TanStack makes the first tuple entry optional exactly when undefined is
    // an allowed variable value. Keep that public tuple, including zero args.
    const variables = args[0] as Vars
    const callbacks = args[1]
    let execute: () => Promise<Data>
    try {
      execute = client.mutations.prepare<Data>(document, variables as Variables, keepalive === undefined ? undefined : { keepalive })
    } catch (error) {
      execute = () => Promise.reject(error)
    }
    // Each TanStack mutation owns its prepared closure. Variables, including
    // undefined, stay untouched for cache callbacks, user callbacks and state.
    // An async onMutate or a same-scope queue cannot rebind another intent.
    const observer = new MutationObserver<Data, Error, Vars, TContext>(client.queryClient, {
      ...mutation, meta: { ...mutation.meta, golem: { kind: 'mutation' } }, mutationFn: execute, retry: false,
    })
    return binding.invoke(observer, variables, callbacks)
  }, [binding, client, document, keepalive, mutation])
  const mutate = useCallback<UseMutateFunction<Data, Error, Vars, TContext>>((...args: Parameters<UseMutateFunction<Data, Error, Vars, TContext>>) => {
    void mutateAsync(...args).catch(() => undefined)
  }, [mutateAsync])
  const throwOnError = mutation.throwOnError
  if (result.error !== null && (typeof throwOnError === 'function' ? throwOnError(result.error) : throwOnError === true)) throw result.error
  return { ...result, mutate, mutateAsync }
}
