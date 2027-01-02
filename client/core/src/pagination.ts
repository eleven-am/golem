import { Kind, OperationTypeNode, print, type DocumentNode, type FieldNode, type OperationDefinitionNode, type SelectionSetNode } from 'graphql'
import { nameNode, variableDefinition } from './ast.js'
import { assertLive, operationOf, type DocumentAnalysis, type StaticDocumentAnalysis } from './analysis.js'
import { GolemConfigurationError, GolemDocumentError, GolemProtocolError } from './errors.js'
import { assertClientManifest, type ClientManifest } from './manifest.js'

export type ContinuationPageParam = string | null

export const CONTINUATION_VARIABLE = 'golemAfter'
export const CONTINUATION_RESPONSE_KEY = '_golemNext'
export const CONTINUATION_TOKEN_MAX_BYTES = 8192

export interface ContinuationQueryPlan {
  readonly root: string
  readonly initialPageParam: ContinuationPageParam
  getNextPageParam(lastPage: unknown, allPages: ReadonlyArray<unknown>, lastPageParam: ContinuationPageParam, allPageParams: ReadonlyArray<ContinuationPageParam>): string | undefined
  requestFor(pageParam: ContinuationPageParam): { readonly query: string; readonly variables: Readonly<Record<string, unknown>> }
}

function continuationToken(value: unknown): value is string {
  return typeof value === 'string' && value.trim().length > 0 && value.length <= CONTINUATION_TOKEN_MAX_BYTES && new TextEncoder().encode(value).length <= CONTINUATION_TOKEN_MAX_BYTES
}

function validateContinuationSize(field: FieldNode, operation: OperationDefinitionNode, variables: Readonly<Record<string, unknown>>, sizeArgument: string): void {
  let value = field.arguments?.find((argument) => argument.name.value === sizeArgument)?.value
  if (value?.kind === Kind.VARIABLE) {
    const name = value.name.value
    const supplied = variables[name]
    if (supplied !== undefined) {
      if (supplied !== null && (typeof supplied !== 'number' || !Number.isInteger(supplied) || supplied < 1)) {
        throw new GolemConfigurationError(`a continuation query needs a positive integer ${sizeArgument} or null; got ${JSON.stringify(supplied)}`)
      }
      return
    }
    value = operation.variableDefinitions?.find((definition) => definition.variable.name.value === name)?.defaultValue
  }
  // Null and omission both select the declaration's default. Explicit null
  // must not fall back to a GraphQL variable's default value.
  if (value === undefined || value.kind === Kind.NULL) return
  if (value.kind !== Kind.INT) throw new GolemDocumentError(`${field.name.value} must give ${sizeArgument} an integer, null, or a variable`)
  const take = Number(value.value)
  if (!Number.isInteger(take) || take < 1) throw new GolemConfigurationError(`a continuation query needs a positive integer ${sizeArgument} or null; got ${value.value}`)
}

function assertPageAliasAvailable(set: SelectionSetNode, document: DocumentNode, visiting = new Set<string>()): void {
  for (const selection of set.selections) {
    if (selection.kind === Kind.FIELD) {
      if ((selection.alias ?? selection.name).value === CONTINUATION_RESPONSE_KEY) {
        throw new GolemDocumentError(`the response key ${CONTINUATION_RESPONSE_KEY} belongs to the continuation client`)
      }
    } else if (selection.kind === Kind.INLINE_FRAGMENT) {
      assertPageAliasAvailable(selection.selectionSet, document, visiting)
    } else {
      const name = selection.name.value
      if (visiting.has(name)) throw new GolemDocumentError(`fragment ${name} is recursive`)
      const fragment = document.definitions.find((definition) => definition.kind === Kind.FRAGMENT_DEFINITION && definition.name.value === name)
      if (fragment?.kind !== Kind.FRAGMENT_DEFINITION) throw new GolemDocumentError(`fragment ${name} is not defined`)
      assertPageAliasAvailable(fragment.selectionSet, document, new Set([...visiting, name]))
    }
  }
}

// Continuation pages use the next token returned by the server. Visible item
// count does not determine whether another page exists.
export function golemContinuationQuery(analysis: StaticDocumentAnalysis, variables: Readonly<Record<string, unknown>>, manifest: ClientManifest): ContinuationQueryPlan {
  if (analysis?.mode !== 'static') throw new GolemConfigurationError('a continuation query requires DocumentAnalyzer.analyzeStatic so model projections remain unchanged')
  return continuationQuery(analysis.document, variables, manifest)
}

export function golemLiveContinuationQuery(analysis: DocumentAnalysis, variables: Readonly<Record<string, unknown>>, manifest: ClientManifest): ContinuationQueryPlan {
  assertLive(analysis)
  const operation = operationOf(analysis.document, OperationTypeNode.QUERY)
  const pageable = operation.selectionSet.selections.filter((selection): selection is FieldNode => selection.kind === Kind.FIELD && manifest.roots[selection.name.value]?.pagination?.kind === 'continuation')
  const root = pageable.length === 1 ? manifest.roots[pageable[0]!.name.value] : undefined
  if (root === undefined || root.kind !== 'generated' && root.invalidation?.kind !== 'operation') {
    throw new GolemConfigurationError('live continuation pages require a generated list or a declared operation invalidation subscription')
  }
  return continuationQuery(analysis.document, variables, manifest)
}

function continuationQuery(document: DocumentNode, variables: Readonly<Record<string, unknown>>, manifest: ClientManifest): ContinuationQueryPlan {
  assertClientManifest(manifest)
  const operation = operationOf(document, OperationTypeNode.QUERY)
  if (operation.selectionSet.selections.some((selection) => selection.kind !== Kind.FIELD)) {
    throw new GolemDocumentError('a continuation query selects its root directly; root fragments are not supported')
  }
  const roots = operation.selectionSet.selections.filter((selection): selection is FieldNode => selection.kind === Kind.FIELD && manifest.roots[selection.name.value]?.pagination?.kind === 'continuation')
  const field = roots[0]
  if (roots.length !== 1 || field === undefined) throw new GolemDocumentError(`a continuation query needs exactly one direct pageable root; found ${roots.length}`)
  const metadata = manifest.roots[field.name.value]?.pagination
  if (metadata === undefined || field.selectionSet === undefined) throw new GolemDocumentError('the continuation root requires page metadata and a selection')
  if ((field.directives?.length ?? 0) > 0) throw new GolemDocumentError('a continuation root must be unconditional')
  if (field.arguments?.some((argument) => argument.name.value === metadata.afterArgument)) {
    throw new GolemDocumentError(`${field.name.value} sets after itself; continuation queries own that argument`)
  }
  if (operation.variableDefinitions?.some((definition) => definition.variable.name.value === CONTINUATION_VARIABLE)) {
    throw new GolemDocumentError(`the variable ${CONTINUATION_VARIABLE} belongs to the continuation client`)
  }
  if (CONTINUATION_VARIABLE in variables) throw new GolemConfigurationError(`the variable ${CONTINUATION_VARIABLE} belongs to the continuation client`)
  validateContinuationSize(field, operation, variables, metadata.sizeArgument)
  assertPageAliasAvailable(field.selectionSet, document)
  const selected: FieldNode = {
    ...field,
    selectionSet: {
      ...field.selectionSet,
      selections: [...field.selectionSet.selections, { kind: Kind.FIELD, name: nameNode(metadata.nextField), alias: nameNode(CONTINUATION_RESPONSE_KEY) }],
    },
  }
  const replace = (replacement: FieldNode, paged: boolean): string => {
    const nextOperation: OperationDefinitionNode = {
      ...operation,
      variableDefinitions: [
        ...(operation.variableDefinitions ?? []),
        ...(paged ? [variableDefinition(CONTINUATION_VARIABLE, 'String')] : []),
      ],
      selectionSet: { ...operation.selectionSet, selections: operation.selectionSet.selections.map((selection) => selection === field ? replacement : selection) },
    }
    return print({ ...document, definitions: document.definitions.map((definition) => definition === operation ? nextOperation : definition) })
  }
  const firstQuery = replace(selected, false)
  const nextQuery = replace({ ...selected, arguments: [...(selected.arguments ?? []), { kind: Kind.ARGUMENT, name: nameNode(metadata.afterArgument), value: { kind: Kind.VARIABLE, name: nameNode(CONTINUATION_VARIABLE) } }] }, true)
  const root = (field.alias ?? field.name).value
  return {
    root,
    initialPageParam: null,
    getNextPageParam(lastPage, _allPages, lastPageParam, allPageParams) {
      const page = typeof lastPage === 'object' && lastPage !== null && !Array.isArray(lastPage) ? (lastPage as Record<string, unknown>)[root] : undefined
      if (typeof page !== 'object' || page === null || Array.isArray(page) || !Object.hasOwn(page, CONTINUATION_RESPONSE_KEY)) throw new GolemProtocolError(`the page carried no ${root}.${CONTINUATION_RESPONSE_KEY} continuation`)
      const token = (page as Record<string, unknown>)[CONTINUATION_RESPONSE_KEY]
      if (token === null) return undefined
      if (!continuationToken(token)) throw new GolemProtocolError('the page continuation must be a nonempty string of at most 8192 bytes, or null')
      if (token === lastPageParam || allPageParams.includes(token)) throw new GolemProtocolError('the page repeated a continuation already used in this chain')
      return token
    },
    requestFor(pageParam) {
      if (pageParam === null) return { query: firstQuery, variables }
      if (!continuationToken(pageParam)) throw new GolemConfigurationError('a continuation page parameter must be a nonempty string of at most 8192 bytes, or null')
      return { query: nextQuery, variables: { ...variables, [CONTINUATION_VARIABLE]: pageParam } }
    },
  }
}
