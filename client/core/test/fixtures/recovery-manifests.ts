import { DocumentAnalyzer, type ClientManifest } from '../../src/index.js'

export const manifest = {
  formatVersion: 3, contract: 'recovery',
  models: {
    Post: { primaryKey: ['id'], cursorSelector: 'ID', uniqueInput: 'PostWhereUniqueInput', events: 'postEvents', relations: { comments: { target: 'Comment', inverse: null, list: true, nullable: false } }, computed: {} },
    Comment: { primaryKey: ['id'], cursorSelector: 'ID', uniqueInput: 'CommentWhereUniqueInput', events: 'commentEvents', relations: {}, computed: {} },
    User: { primaryKey: ['id'], cursorSelector: 'ID', uniqueInput: 'UserWhereUniqueInput', events: 'userEvents', relations: {}, computed: {} },
  },
  roots: {
    post: { kind: 'generated', shape: 'row', nullable: false, models: ['Post'] },
    posts: { kind: 'generated', shape: 'rows', nullable: false, models: ['Post'] },
    searchPosts: { kind: 'opaque', shape: 'rows', nullable: false, models: ['Post'] },
    users: { kind: 'generated', shape: 'rows', nullable: false, models: ['User'] },
    feed: { kind: 'opaque', shape: 'object', nullable: false, models: [], result: { kind: 'object', name: 'Feed', nullable: false }, pagination: { kind: 'continuation', sizeArgument: 'take', afterArgument: 'after', itemsField: 'items', nextField: 'next' } },
  },
  types: { Feed: { kind: 'object', fields: {
    items: { kind: 'list', nullable: false, maxItems: 25, element: { kind: 'model', name: 'Post', nullable: false } },
    next: { kind: 'scalar', name: 'String', nullable: true },
  } } },
} as const satisfies ClientManifest
export const recoveryPageManifest = {
  ...manifest,
  roots: { ...manifest.roots, posts: {
    ...manifest.roots.posts, shape: 'object', result: { kind: 'object', name: 'PostListPage', nullable: false },
    pagination: { kind: 'continuation', sizeArgument: 'first', afterArgument: 'after', itemsField: 'items', nextField: 'next' },
  } },
  types: { ...manifest.types, PostListPage: { kind: 'object', fields: {
    items: { kind: 'list', nullable: false, maxItems: 10, element: { kind: 'model', name: 'Post', nullable: false } },
    next: { kind: 'scalar', name: 'String', nullable: true },
  } } },
} as const satisfies ClientManifest
export const recoveryPageAnalyzer = new DocumentAnalyzer(recoveryPageManifest)
export const analyzer = new DocumentAnalyzer(manifest)
