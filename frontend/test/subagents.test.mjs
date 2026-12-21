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

test('worktree children follow their parent while independent exec sessions keep their directory', () => {
  const main = {id: 'main', backend: 'codex', cwd: '/repo'};
  const worker = {...child('worker', 'main'), cwd: '/tmp/checkout'};
  const exec = {id: 'exec', backend: 'codex', cwd: worker.cwd};
  const tree = subagentTree([worker, main, exec]);
  assert.deepEqual(tree.roots, [main, exec]);
  assert.deepEqual(tree.children.get(main.id), [worker]);
  assert.equal(tree.parent.get(worker.id), main);
  assert.equal(worker.cwd, '/tmp/checkout');
});

test('automations and subagents have independent branches under the same owner', () => {
  const main = { id: 'root', backend: 'codex', cwd: '/repo' };
  const run = { id: 'watch', backend: 'codex', parent_id: main.id, is_automation: true, cwd: '/tmp/job' };
  const agent = child('assistant', main.id), worker = child('worker', run.id);
  const tree = subagentTree([worker, run, agent, main]);
  assert.deepEqual(tree.roots, [main]);
  assert.deepEqual(tree.automations.get(main.id), [run]);
  assert.deepEqual(tree.children.get(main.id), [agent]);
  assert.deepEqual(tree.children.get(run.id), [worker]);
  assert.equal(tree.parent.get(run.id), main);
  assert.equal(tree.parent.get(worker.id), run);
  for (const owner of [null, { ...main, archived: true }, { ...main, backend: 'kimi' },
    { ...main, is_subagent: true }, { ...main, is_automation: true, parent_id: run.id }]) {
    const fallback = subagentTree([run, owner].filter(Boolean));
    assert.ok(fallback.roots.includes(run));
    assert.equal(fallback.parent.has(run.id), false);
    assert.equal(fallback.automations.size, 0);
  }
});

test('explicit automation links work for every session source', () => {
  for (const backend of ['claude', 'codex', 'kimi', 'dsh', 'opencode2', 'agy', 'kiro', 'kiro-legacy', 'pi']) {
    const main = { id: 'root', backend, cwd: '/project' };
    const run = { id: 'watch', backend, cwd: '/tmp/job', is_automation: true, parent_id: main.id };
    const tree = subagentTree([run, main]);
    assert.deepEqual(tree.roots, [main], backend);
    assert.deepEqual(tree.automations.get(main.id), [run], backend);
    assert.equal(tree.children.has(main.id), false, backend);
  }
});
