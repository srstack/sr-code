import test from 'node:test';
import assert from 'node:assert/strict';
import { shortAgentID, subagentTree } from '../../internal/web/static/subagents.js';

const child = (id, parent_id, backend = 'codex') => ({ id, parent_id, backend, is_subagent: true });

test('nested children can arrive before the parent and only attach once', () => {
  const root = { id: 'main', backend: 'codex' };
  const a = child('a', 'main'), b = child('b', 'a');
  const pending = subagentTree([b, a]);
  assert.deepEqual(pending.roots, []);
  assert.equal(pending.byId.get('a'), a);
  const tree = subagentTree([b, a, root]);
  assert.deepEqual(tree.children.get('main'), [a]);
  assert.deepEqual(tree.children.get('a'), [b]);
  assert.equal(tree.parent.get('b'), a);
  assert.deepEqual(tree.roots, [root]);
  assert.equal(shortAgentID('root::agent-12345678'), '12345678');
});

test('missing parents, foreign backends and cycles never absorb an independent fork', () => {
  const fork = { id: 'pi', parent_id: 'main', backend: 'pi' };
  const tree = subagentTree([fork, child('a', 'pi'), child('b', 'absent'), child('c', 'd'), child('d', 'c')]);
  assert.equal(tree.parent.has('pi'), false);
  assert.deepEqual(tree.roots, [fork]);
  assert.equal(tree.children.has('pi'), false);
  assert.equal(tree.parent.has('b'), false);
  assert.equal(tree.parent.has('d'), false);
  assert.equal(tree.parent.get('c').id, 'd');
});
