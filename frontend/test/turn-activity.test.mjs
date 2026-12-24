import test from 'node:test';
import assert from 'node:assert/strict';
import { activityLabel, missingAnswer } from '../../internal/web/static/activity.js';

test('a scheduled wait stays active and silence starts at the deadline', () => {
  const timer = {phase:'scheduled', updated:1000, until:301000, background:2};
  assert.equal(activityLabel(timer, 240500), 'Scheduled · 1m 1s · +1');
  assert.equal(activityLabel(timer, 301000), 'Waiting for timer');
  assert.equal(activityLabel(timer, 391000), 'No new activity for 1m 30s');
  const response = {phase:'responding', updated:1000};
  assert.equal(activityLabel(response, 12999), 'Responding');
  assert.equal(activityLabel(response, 13000), 'Waiting for agent');
  assert.equal(activityLabel({...response, phase:'mcp', message:'42%'}, 5000), 'MCP · 42%');
});

test('recovery appends only unseen text across different block boundaries', () => {
  assert.deepEqual(missingAnswer('abc', ['ab','cd'], 'ef'), {text:'d',preview:'ef'});
  assert.deepEqual(missingAnswer('abcde', ['ab','cd'], 'ef'), {text:'',preview:'f'});
  assert.deepEqual(missingAnswer('abcdef', ['abcdef']), {text:'',preview:''});
  assert.equal(missingAnswer('different', ['ab','cd'], 'ef'), null);
});
