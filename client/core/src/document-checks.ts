import type { DocumentNode } from 'graphql'
import { analyzeMutation, assertLive, DocumentAnalyzer, streamRequest, type DocumentAnalysis } from './analysis.js'
import { GolemConfigurationError } from './errors.js'
import type { ClientManifest } from './manifest.js'
import { golemContinuationQuery, golemInfiniteQuery, golemLiveContinuationQuery, type Cursor } from './pagination.js'

export const DOCUMENT_CHECK_FORMAT_VERSION = 1

interface DocumentCheckInputBase {
  readonly name: string
  readonly document: DocumentNode | string
  readonly variables?: Readonly<Record<string, unknown>>
}

export type DocumentCheckInput = DocumentCheckInputBase & (
  | { readonly mode?: 'live' | 'static' | 'mutation' }
  | { readonly mode: 'infinite' | 'staticInfinite'; readonly pageParams: ReadonlyArray<Cursor> }
  | { readonly mode: 'continuation' | 'staticContinuation'; readonly pageParams: ReadonlyArray<string> }
)

export interface DocumentCheckRequest {
  readonly name: string
  readonly query: string
  readonly variables: Readonly<Record<string, unknown>>
}

export interface DocumentCheckBatch {
  readonly formatVersion: typeof DOCUMENT_CHECK_FORMAT_VERSION
  readonly contract: string
  readonly cases: ReadonlyArray<DocumentCheckRequest>
}

export function prepareDocumentChecks(manifest: ClientManifest, inputs: ReadonlyArray<DocumentCheckInput>): DocumentCheckBatch {
  if (inputs.length === 0) throw new GolemConfigurationError('document checks require named concrete request cases')
  const names = new Set<string>()
  for (const input of inputs) {
    if (input.name.trim() === '' || names.has(input.name)) throw new GolemConfigurationError('document check names must be nonempty and unique')
    names.add(input.name)
  }
  const analyzer = new DocumentAnalyzer(manifest)
  const cases: DocumentCheckRequest[] = []
  for (const input of inputs) cases.push(...prepareDocumentCase(manifest, analyzer, input))
  if (cases.length > 1000) throw new GolemConfigurationError('document checks support at most 1000 prepared requests per batch')
  return { formatVersion: DOCUMENT_CHECK_FORMAT_VERSION, contract: manifest.contract, cases }
}

function prepareDocumentCase(manifest: ClientManifest, analyzer: DocumentAnalyzer, input: DocumentCheckInput): DocumentCheckRequest[] {
  const variables = documentCheckVariables(input.variables ?? {})
  const readName = `${input.name}/read`
  switch (input.mode) {
    case 'mutation':
      return [{ name: `${input.name}/mutation`, query: analyzeMutation(input.document, manifest).query, variables }]
    case 'static':
      return [{ name: readName, query: analyzer.analyzeStatic(input.document).query, variables }]
    case 'staticContinuation': {
      const plan = golemContinuationQuery(analyzer.analyzeStatic(input.document), variables, manifest)
      return documentCheckPages(input.name, input.pageParams, plan)
    }
    case 'infinite':
    case 'staticInfinite': {
      const analysis = analyzer.analyze(input.document)
      if (input.mode === 'infinite') assertLive(analysis)
      const plan = golemInfiniteQuery(analysis, variables, manifest)
      return [
        ...documentCheckPages(input.name, input.pageParams, plan),
        ...(input.mode === 'infinite' ? documentCheckStreams(input.name, analysis, variables) : []),
      ]
    }
    case 'continuation': {
      const analysis = analyzer.analyze(input.document)
      const plan = golemLiveContinuationQuery(analysis, variables, manifest)
      return [
        ...documentCheckPages(input.name, input.pageParams, plan),
        ...documentCheckStreams(input.name, analysis, variables),
      ]
    }
    case undefined:
    case 'live': {
      const analysis = analyzer.analyze(input.document)
      assertLive(analysis)
      return [{ name: readName, query: analysis.query, variables }, ...documentCheckStreams(input.name, analysis, variables)]
    }
    default:
      throw new GolemConfigurationError('document check mode is unsupported')
  }
}

function documentCheckStreams(name: string, analysis: DocumentAnalysis, variables: Readonly<Record<string, unknown>>): DocumentCheckRequest[] {
  return analysis.streams.map((stream, index) => {
    const request = streamRequest(stream, variables)
    return { name: `${name}/stream/${index}`, query: request.query, variables: request.variables ?? {} }
  })
}

function documentCheckPages<Page>(name: string, pages: ReadonlyArray<Page>, plan: {
  readonly initialPageParam: Page | null
  requestFor(page: Page | null): { readonly query: string; readonly variables: Readonly<Record<string, unknown>> }
}): DocumentCheckRequest[] {
  if (!Array.isArray(pages) || pages.length === 0 || pages.some((page) => page === null || page === undefined)) {
    throw new GolemConfigurationError('paginated document checks require representative noninitial page parameters')
  }
  return [
    { name: `${name}/read`, ...plan.requestFor(plan.initialPageParam) },
    ...pages.map((page, index) => {
      const request = plan.requestFor(page)
      return { name: `${name}/page/${index}`, query: request.query, variables: documentCheckVariables(request.variables) }
    }),
  ]
}

function documentCheckVariables(variables: Readonly<Record<string, unknown>>): Readonly<Record<string, unknown>> {
  try {
    const snapshot: unknown = JSON.parse(JSON.stringify(variables))
    if (typeof snapshot === 'object' && snapshot !== null && !Array.isArray(snapshot)) return snapshot as Record<string, unknown>
  } catch {
    throw new GolemConfigurationError('document check variables must be a JSON object')
  }
  throw new GolemConfigurationError('document check variables must be a JSON object')
}
