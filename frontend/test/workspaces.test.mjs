import test from 'node:test';
import assert from 'node:assert/strict';
import { groupWorkspaces, toggleWorkspacePin } from '../../internal/web/static/workspaces.js';

const session = (id, cwd, input, event = input) => ({
  id, cwd, last_input_at: new Date(input).toISOString(), last_event_at: new Date(event).toISOString(),
});
const roots = [
  session('a', '/one/api', 40),
  session('b', '/two/api', 50),
  session('c', '/one/api', 10, 60),
  session('d', '/client', 30),
];
const order = pins => groupWorkspaces(roots, pins).map(([cwd]) => cwd);

test('workspace activity includes later replies and keeps session input order', () => {
  assert.deepEqual(order([]), ['/one/api', '/two/api', '/client']);
  assert.deepEqual(groupWorkspaces(roots, [])[0][1].current.map(s => s.id), ['a', 'c']);
});

test('newest pin wins, unpin restores activity order and absent pins do not create groups', () => {
  let pins = toggleWorkspacePin(['/missing'], '/client');
  pins = toggleWorkspacePin(pins, '/two/api');
  assert.deepEqual(order(pins), ['/two/api', '/client', '/one/api']);
  pins = toggleWorkspacePin(pins, '/two/api');
  assert.deepEqual(order(pins), ['/client', '/one/api', '/two/api']);
  assert.deepEqual(order(toggleWorkspacePin(pins, '/client')), order([]));
});
