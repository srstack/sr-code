import test from 'node:test';
import assert from 'node:assert/strict';
import { groupWorkspaces, splitSessionRoots, toggleWorkspacePin } from '../../internal/web/static/workspaces.js';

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

test('workspace and session activity both include later replies', () => {
  assert.deepEqual(order([]), ['/one/api', '/two/api', '/client']);
  assert.deepEqual(groupWorkspaces(roots, [])[0][1].current.map(s => s.id), ['c', 'a']);
});

test('newest pin wins, unpin restores activity order and absent pins do not create groups', () => {
  let pins = toggleWorkspacePin(['/missing'], '/client');
  pins = toggleWorkspacePin(pins, '/two/api');
  assert.deepEqual(order(pins), ['/two/api', '/client', '/one/api']);
  pins = toggleWorkspacePin(pins, '/two/api');
  assert.deepEqual(order(pins), ['/client', '/one/api', '/two/api']);
  assert.deepEqual(order(toggleWorkspacePin(pins, '/client')), order([]));
});

test('agents mix by activity even with no input clock or an offset timestamp', () => {
  const sessions = [
    { id: 'old', backend: 'codex', last_input_at: '2026-12-20T20:19:50Z' },
    { id: 'recent', backend: 'dsh', last_input_at: '0001-01-01T00:00:00Z', last_event_at: '2026-12-21T11:12:43.332669771+08:00' },
    { id: 'fresh', backend: 'kiro', started_at: '2026-12-21T03:11:00Z' },
    { id: 'reply', backend: 'kimi', last_input_at: '2026-12-18T12:00:00Z', last_event_at: '2026-12-21T03:10:00Z' },
  ];
  assert.deepEqual(groupWorkspaces(sessions, [])[0][1].current.map(s => s.id), ['recent', 'fresh', 'reply', 'old']);
});

test('automations neither create new workspaces nor bump existing ones', () => {
  const run = { ...session('watch', '/tmp/watch', 80), is_automation: true };
  const shared = { ...session('daily', '/client', 90), is_automation: true };
  const { sessions, automations } = splitSessionRoots([run, ...roots, shared]);
  assert.deepEqual(automations, [shared, run]);
  assert.deepEqual(sessions, roots);
  assert.deepEqual(groupWorkspaces(sessions, []).map(([cwd]) => cwd), order([]));
});
