// The CLI names the planner in the display name. In particular, Carbon
// uses the bare orchestrator ID, so never construct a model ID from a label.
// In a running session the empty ID means "keep the current model".
export function groupModelOptions(backend, options) {
  const rows = [];
  const planners = [];
  for (const opt of options) {
    const match = backend === 'agy' && /^Orchestrator \((.+)\)$/i.exec(opt.label);
    if (!match) {
      rows.push(opt);
      continue;
    }
    if (!planners.length) rows.push({id: opt.id, label: 'Orchestrator'});
    planners.push({id: opt.id, label: match[1]});
  }
  return {rows, planners};
}
