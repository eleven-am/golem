import { spawnSync } from 'node:child_process'
import { copyFileSync, mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import type { TestProject } from 'vitest/node'
import { startSocialProcess } from './process.js'

declare module 'vitest' {
  export interface ProvidedContext {
    socialUrl: string
    socialBinary: string
    socialRoot: string
    socialTemplateDatabase: string
  }
}

const here = dirname(fileURLToPath(import.meta.url))
const repoRoot = resolve(here, '../../../..')
const goRoot = join(repoRoot, 'go')
const cliRoot = join(goRoot, 'cmd', 'golem')
const socialRoot = join(goRoot, 'examples', 'social')

function run(command: string, args: string[], cwd: string, env: NodeJS.ProcessEnv): void {
  const result = spawnSync(command, args, { cwd, env, encoding: 'utf8' })
  if (result.status !== 0) {
    throw new Error(`${command} ${args.join(' ')} failed in ${cwd}\n${result.stdout}\n${result.stderr}`)
  }
}

export default async function setup(project: TestProject): Promise<() => Promise<void>> {
  const work = mkdtempSync(join(tmpdir(), 'golem-client-social-'))
  const workFile = join(repoRoot, 'go.work')
  const baseEnv = { ...process.env, GOFLAGS: [process.env.GOFLAGS, '-p=1'].filter(Boolean).join(' '), GOWORK: workFile }
  const go = process.env.GOLEM_GO_EXECUTABLE ?? process.env.GO ?? 'go'
  const cli = join(work, 'golem')
  const binary = join(work, 'social')
  let social: Awaited<ReturnType<typeof startSocialProcess>> | undefined
  const cleanup = async (): Promise<void> => {
    try {
      await social?.stop()
    } finally {
      rmSync(work, { recursive: true, force: true })
    }
  }
  try {
    run(go, ['build', '-o', cli, '.'], cliRoot, baseEnv)
    run(go, ['build', '-o', binary, './cmd/social'], socialRoot, baseEnv)
    const dsn = `file:${join(work, 'social.sqlite')}`
    run(cli, ['migration', 'apply', '--provider', 'sqlite', '--dsn', dsn, '--migrations', 'migrations'], socialRoot, { ...baseEnv, GOWORK: 'off' })

    const template = join(work, 'template.sqlite')
    copyFileSync(join(work, 'social.sqlite'), template)
    social = await startSocialProcess({ binary, cwd: socialRoot, dsn })
    project.provide('socialUrl', social.url)
    project.provide('socialBinary', binary)
    project.provide('socialRoot', socialRoot)
    project.provide('socialTemplateDatabase', template)
  } catch (error) {
    await cleanup()
    throw error
  }
  return cleanup
}
