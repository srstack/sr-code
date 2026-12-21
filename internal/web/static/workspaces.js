// All agents share one activity clock, including sessions with no input timestamp.
export const activityTime = s => Math.max(0, Date.parse(s.last_input_at) || 0,
  Date.parse(s.last_event_at) || 0, Date.parse(s.started_at) || 0);
export const byRecent = (a, b) => activityTime(b) - activityTime(a) || a.id.localeCompare(b.id);

// Automatic runs have their own disclosure, independent of the checkout
// where the command ran. Pending approvals still surface in Needs attention.
export function splitSessionRoots(roots) {
  const sessions = [], automations = [];
  for (const s of roots) (s.is_automation ? automations : sessions).push(s);
  return { sessions, automations: automations.sort(byRecent) };
}

export function toggleWorkspacePin(pins, cwd) {
  return pins.includes(cwd) ? pins.filter(path => path !== cwd) : [cwd, ...pins];
}

export function groupWorkspaces(roots, workspacePins) {
  const groups = new Map();
  for (const session of [...roots].sort(byRecent)) {
    const cwd = session.cwd || '';
    if (!groups.has(cwd)) groups.set(cwd, {current: [], archived: [], activity: 0});
    const group = groups.get(cwd);
    (session.archived ? group.archived : group.current).push(session);
    group.activity = Math.max(group.activity, activityTime(session));
  }
  const pins = new Map(workspacePins.map((cwd, index) => [cwd, index]));
  return [...groups].sort(([a, first], [b, second]) =>
    (pins.get(a) ?? pins.size) - (pins.get(b) ?? pins.size) ||
    second.activity - first.activity || a.localeCompare(b));
}
