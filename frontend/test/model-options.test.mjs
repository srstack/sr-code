import test from 'node:test';
import assert from 'node:assert/strict';
import { groupModelOptions } from '../../internal/web/static/model-options.js';

const neon = {id: 'gemini-pro-orchestrator-neon', label: 'Orchestrator (Neon)'};
const carbon = {id: 'gemini-pro-orchestrator', label: 'Orchestrator (Carbon)'};
const ordinary = {id: 'gemini-4-neon', label: 'Gemini Neon'};

test('only the planners offered by the account appear, with their native IDs', () => {
  const {rows, planners} = groupModelOptions('agy', [ordinary, neon, carbon]);
  assert.deepEqual(rows, [ordinary, {id: neon.id, label: 'Orchestrator'}]);
  assert.deepEqual(planners, [{id: neon.id, label: 'Neon'}, {id: carbon.id, label: 'Carbon'}]);
  assert.deepEqual(groupModelOptions('agy', [carbon]).planners, [{id: carbon.id, label: 'Carbon'}]);
});

test('a resumed planner can be the current model and unrelated backends keep their labels', () => {
  const options = [{...carbon, id: ''}, ordinary, neon];
  const {rows, planners} = groupModelOptions('agy', options);
  assert.deepEqual(rows, [{id: '', label: 'Orchestrator'}, ordinary]);
  assert.deepEqual(planners, [{id: '', label: 'Carbon'}, {id: neon.id, label: 'Neon'}]);
  assert.deepEqual(groupModelOptions('opencode2', options), {rows: options, planners: []});
});
