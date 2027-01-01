export type PathSegment = string | number

export interface GolemHttpContext {
  readonly status: number
  readonly retryAfterMs?: number
}

export type GolemFailureKind = 'unauthenticated' | 'forbidden' | 'notFound' | 'rateLimited' | 'input' | 'limit' | 'contractMismatch' | 'protocolMismatch' | 'network' | 'server' | 'unknown'

export interface GolemFailure {
  readonly kind: GolemFailureKind
  readonly message: string
  readonly code?: string
  readonly reason?: string
  readonly retryAfterMs?: number
  readonly cost?: number
  readonly limit?: string
  readonly max?: number
}

export interface GraphQLErrorShape {
  readonly message: string
  readonly path?: ReadonlyArray<PathSegment>
  readonly locations?: ReadonlyArray<{ readonly line: number; readonly column: number }>
  readonly extensions?: Readonly<Record<string, unknown>>
}

export type CommitState = 'PARTIAL' | 'UNKNOWN'

export const CODE_PROTOCOL_MISMATCH = 'GOLEM_PROTOCOL_MISMATCH'
export const CODE_CONTRACT_MISMATCH = 'GOLEM_CONTRACT_MISMATCH'
export const CODE_DEADLINE_REQUIRED = 'GOLEM_PRINCIPAL_DEADLINE_REQUIRED'
export const CODE_UNCODED = 'GOLEM_UNCODED'

export class GolemError extends Error {
  readonly code: string
  readonly path: ReadonlyArray<PathSegment> | undefined
  readonly extensions: Readonly<Record<string, unknown>>
  readonly retryable: boolean
  readonly http: GolemHttpContext | undefined

  constructor(shape: GraphQLErrorShape, retryable = true, http?: GolemHttpContext) {
    super(shape.message)
    this.name = new.target.name
    const extensions = shape.extensions ?? {}
    this.code = typeof extensions.code === 'string' ? extensions.code : CODE_UNCODED
    this.path = shape.path
    this.extensions = extensions
    this.retryable = retryable
    this.http = http === undefined ? undefined : { ...http }
  }
}

export class GolemProtocolMismatchError extends GolemError {
  constructor(shape: GraphQLErrorShape, http?: GolemHttpContext) {
    super(shape, false, http)
  }
}

export class GolemContractMismatchError extends GolemError {
  constructor(shape: GraphQLErrorShape, http?: GolemHttpContext) {
    super(shape, false, http)
  }
}

export class GolemDeadlineRequiredError extends GolemError {
  constructor(shape: GraphQLErrorShape, http?: GolemHttpContext) {
    super(shape, false, http)
  }
}

export class GolemUnauthenticatedError extends GolemError {
  constructor(message: string) {
    super({ message, extensions: { code: 'GOLEM_UNAUTHENTICATED' } }, false)
  }
}

export class GolemSessionError extends GolemError {
  readonly dispatched: boolean
  readonly reason: 'not-ready' | 'changed' | 'disposed'
  constructor(reason: 'not-ready' | 'changed' | 'disposed', dispatched: boolean) {
    super({ message: reason === 'not-ready' ? 'await client.ready() before sending a mutation' : 'the client session changed or was disposed', extensions: { code: reason === 'not-ready' ? 'GOLEM_CLIENT_NOT_READY' : reason === 'disposed' ? 'GOLEM_CLIENT_DISPOSED' : 'GOLEM_SESSION_CHANGED' } }, false)
    this.reason = reason
    this.dispatched = dispatched
  }
}

export class GolemHttpError extends GolemError {
  get status(): number { return this.http!.status }

  constructor(status: number, message: string, retryAfterMs?: number) {
    super({ message, extensions: { code: `GOLEM_HTTP_${status}` } }, true, { status, retryAfterMs })
  }
}

export class GolemNetworkError extends GolemError {
  constructor(cause: unknown, http?: GolemHttpContext) {
    super({ message: 'The request could not reach the server.', extensions: { code: 'GOLEM_NETWORK' } }, true, http)
    this.cause = cause
  }
}

export abstract class GolemCommitError extends GolemError {
  readonly errors: ReadonlyArray<GolemError>
  readonly data: unknown

  constructor(first: GolemError, errors: ReadonlyArray<GolemError>, data: unknown) {
    super({ message: first.message, path: first.path, extensions: first.extensions }, false, first.http)
    this.errors = errors
    this.data = data
  }
}

export class GolemPartialCommitError extends GolemCommitError {}

export class GolemCommitUnknownError extends GolemCommitError {}

export class GolemProtocolError extends Error {
  readonly http: GolemHttpContext | undefined

  constructor(message: string, http?: GolemHttpContext) {
    super(message)
    this.name = 'GolemProtocolError'
    this.http = http === undefined ? undefined : { ...http }
  }
}

export class GolemConfigurationError extends Error {
  constructor(message: string) {
    super(message)
    this.name = 'GolemConfigurationError'
  }
}

export const KEEPALIVE_BODY_LIMIT = 65536

export class GolemKeepaliveTooLargeError extends Error {
  readonly bytes: number
  readonly limit: number

  constructor(bytes: number) {
    super(`a keepalive request body is ${bytes} bytes; browsers allow at most ${KEEPALIVE_BODY_LIMIT}`)
    this.name = 'GolemKeepaliveTooLargeError'
    this.bytes = bytes
    this.limit = KEEPALIVE_BODY_LIMIT
  }
}

export type NotLiveReason = 'model-without-events' | 'opaque-root-without-models' | 'hidden-inverse' | 'non-row-root'

export class GolemNotLiveError extends Error {
  readonly reason: NotLiveReason
  readonly subject: string

  constructor(reason: NotLiveReason, subject: string, message: string) {
    super(message)
    this.name = 'GolemNotLiveError'
    this.reason = reason
    this.subject = subject
  }
}

export class GolemNotFoundError extends Error {
  readonly subjects: ReadonlyArray<string>

  constructor(subjects: ReadonlyArray<string>) {
    super(`a row held in a single result slot left the result: ${subjects.join(', ')}`)
    this.name = 'GolemNotFoundError'
    this.subjects = subjects
  }
}

export class GolemDocumentError extends Error {
  constructor(message: string) {
    super(message)
    this.name = 'GolemDocumentError'
  }
}

export class GolemMultipleOperationsError extends GolemDocumentError {
  readonly operations: number

  constructor(operations: number) {
    super(`the document holds ${operations} operations; golem takes exactly one operation per document`)
    this.name = 'GolemMultipleOperationsError'
    this.operations = operations
  }
}

export function toGolemError(shape: GraphQLErrorShape, http?: GolemHttpContext): GolemError {
  switch (shape.extensions?.code) {
    case CODE_PROTOCOL_MISMATCH:
      return new GolemProtocolMismatchError(shape, http)
    case CODE_CONTRACT_MISMATCH:
      return new GolemContractMismatchError(shape, http)
    case CODE_DEADLINE_REQUIRED:
      return new GolemDeadlineRequiredError(shape, http)
    default:
      return new GolemError(shape, true, http)
  }
}

export interface GraphQLResponseBody {
  readonly data?: unknown
  readonly errors?: ReadonlyArray<GraphQLErrorShape>
  readonly extensions?: { readonly golem?: { readonly commit?: unknown; readonly live?: unknown; readonly dataIncarnation?: unknown; readonly discover?: unknown; readonly protocol?: unknown; readonly contract?: unknown; readonly manifestVersion?: unknown; readonly capabilities?: unknown } }
}

export function commitState(body: GraphQLResponseBody, http?: GolemHttpContext): CommitState | undefined {
  const commit = body.extensions?.golem?.commit
  if (commit === undefined) {
    return undefined
  }
  if (commit === 'PARTIAL' || commit === 'UNKNOWN') {
    return commit
  }
  throw new GolemProtocolError(`unrecognised extensions.golem.commit value ${JSON.stringify(commit)}`, http)
}

export function errorsOf(body: GraphQLResponseBody, http?: GolemHttpContext): GolemError[] {
  return (body.errors ?? []).map((shape) => toGolemError(shape, http))
}

export function failureOf(body: GraphQLResponseBody, http?: GolemHttpContext): GolemError | undefined {
  const errors = errorsOf(body, http)
  const first = errors[0]
  if (first === undefined) {
    return undefined
  }
  switch (commitState(body, http)) {
    case 'PARTIAL':
      return new GolemPartialCommitError(first, errors, body.data)
    case 'UNKNOWN':
      return new GolemCommitUnknownError(first, errors, body.data)
    default:
      return first
  }
}

function httpContextOf(error: unknown): GolemHttpContext | undefined {
  return error instanceof GolemError || error instanceof GolemProtocolError ? error.http : undefined
}

function failureKind(error: unknown): GolemFailureKind {
  const http = httpContextOf(error)
  switch (http?.status) {
    case 401: return 'unauthenticated'
    case 403: return 'forbidden'
    case 404: return 'notFound'
    case 429: return 'rateLimited'
  }
  if (http !== undefined && http.status >= 500 && http.status <= 599) return 'server'
  if (error instanceof GolemNotFoundError) return 'notFound'
  if (!(error instanceof GolemError)) return 'unknown'
  if (error instanceof GolemNetworkError) return 'network'
  switch (error.code) {
    case 'UNAUTHENTICATED':
    case 'GOLEM_UNAUTHENTICATED': return 'unauthenticated'
    case 'FORBIDDEN':
    case 'GOLEM_SUBSCRIPTION_FORBIDDEN': return 'forbidden'
    case 'NOT_FOUND': return 'notFound'
    case 'CURSOR_INVALID':
    case 'BAD_USER_INPUT': return 'input'
    case 'QUERY_LIMIT_EXCEEDED':
    case 'INPUT_LIMIT_EXCEEDED':
    case 'LIMIT_EXCEEDED':
    case 'GOLEM_SUBSCRIPTION_LIMIT': return 'limit'
    case CODE_CONTRACT_MISMATCH: return 'contractMismatch'
    case CODE_PROTOCOL_MISMATCH: return 'protocolMismatch'
    case 'INTERNAL':
    case 'INTERNAL_SERVER_ERROR': return 'server'
    default: return 'unknown'
  }
}

const failureMessages: Readonly<Record<GolemFailureKind, string>> = {
  unauthenticated: 'Authentication is required.',
  forbidden: 'This operation is not permitted.',
  notFound: 'The requested resource was not found.',
  rateLimited: 'Too many requests. Try again later.',
  input: 'The request input is invalid.',
  limit: 'The request exceeds a server limit.',
  contractMismatch: 'The client and server contracts do not match.',
  protocolMismatch: 'The client and server protocols do not match.',
  network: 'The request could not reach the server.',
  server: 'The server could not complete the request.',
  unknown: 'The request could not be completed.',
}

export function classifyGolemError(error: unknown): GolemFailure {
  const kind = failureKind(error)
  const failure = error instanceof GolemError ? error : undefined
  const extensions = failure?.extensions
  const http = httpContextOf(error)
  return {
    kind,
    message: (kind === 'input' || kind === 'limit') && failure !== undefined ? failure.message : failureMessages[kind],
    ...(failure === undefined ? {} : { code: failure.code }),
    ...(kind === 'input' && typeof extensions?.reason === 'string' ? { reason: extensions.reason } : {}),
    ...(kind === 'rateLimited' && http?.retryAfterMs !== undefined ? { retryAfterMs: http.retryAfterMs } : {}),
    ...(kind === 'limit' && typeof extensions?.cost === 'number' && Number.isFinite(extensions.cost) ? { cost: extensions.cost } : {}),
    ...(kind === 'limit' && typeof extensions?.limit === 'string' ? { limit: extensions.limit } : {}),
    ...(kind === 'limit' && typeof extensions?.max === 'number' && Number.isFinite(extensions.max) ? { max: extensions.max } : {}),
  }
}
