import { describe, expect, it } from 'vitest'
import { actor, transport } from './harness/social.js'

describe('http round trip against the real social server', () => {
  it('creates and reads a user without ordinary schema handshakes', async () => {
    const alice = actor()
    const requests: Array<Record<string, unknown>> = []
    const client = transport({ credentials: alice.credentials, fetch: async (input, init) => {
      requests.push(JSON.parse(String(init?.body)) as Record<string, unknown>)
      return fetch(input, init)
    } })
    const created = await client.execute<{ createUser: { id: string; handle: string } }>({
      query: 'mutation($data: UserCreateInput!) { createUser(data: $data) { id handle } }',
      variables: { data: { id: alice.id, handle: `h-${alice.id}`, email: `${alice.id}@example.test` } },
    })
    expect(created.createUser.id).toBe(alice.id)
    const read = await client.execute<{ user: { handle: string } }>({
      query: 'query($id: UUID!) { user(where: { ID: $id }) { handle } }',
      variables: { id: alice.id },
    })
    expect(read.user.handle).toBe(`h-${alice.id}`)
    expect(requests).toHaveLength(2)
    expect(requests.every((request) => request.extensions === undefined)).toBe(true)
    client.dispose()
  })
})
