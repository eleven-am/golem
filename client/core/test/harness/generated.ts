import { readFileSync } from 'node:fs'
import { flattenDiagnosticMessageText, parseConfigFileTextToJson } from 'typescript'
import { assertClientManifest, type ClientManifest } from '../../src/manifest.js'
import type { Credentials } from '../../src/session.js'

export const generatedURL = process.env.GOLEM_GENERATED_HTTP_URL
export const generatedFixture = process.env.GOLEM_GENERATED_CLIENT_FIXTURE

export function generatedSocket(url: string, protocols: string | string[], credentials: Credentials): WebSocket {
  const Socket = WebSocket as unknown as new (url: string, options: { protocols: string | string[]; headers: Record<string, string> }) => WebSocket
  return new Socket(url, { protocols, headers: { ...credentials.headers } })
}

// Read the owner-emitted manifest literal with its generated JSDoc.
export function generatedManifest(): ClientManifest {
  const path = process.env.GOLEM_GENERATED_HTTP_MANIFEST
  if (path === undefined) throw new Error('generated client manifest path is required')
  const source = readFileSync(path, 'utf8')
  const literal = /^export const golemClientManifest = (\{[\s\S]*?^\}) as const;$/m.exec(source)?.[1]
  if (literal === undefined) throw new Error('generated client manifest is missing')
  const { config, error } = parseConfigFileTextToJson(path, literal)
  if (error !== undefined) throw new Error(flattenDiagnosticMessageText(error.messageText, '\n'))
  const manifest = config as ClientManifest
  assertClientManifest(manifest)
  return manifest
}
