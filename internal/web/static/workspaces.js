// Discovery sorts by last user input and falls back to the last event when
// the input timestamp is missing, including transcripts with Go's zero time.
const recencyKey = s => {
  const input = Date.parse(s.last_input_at);
  return input > 0 ? input : (Date.parse(s.last_event_at) || 0);
};
export const byRecent = (a, b) => recencyKey(b) - recencyKey(a) || a.id.localeCompare(b.id);

export function toggleWorkspacePin(pins, cwd) {
  return pins.includes(cwd) ? pins.filter(path => path !== cwd) : [cwd, ...pins];
}

// A later agent event can promote the entire workspace without reordering
// the sessions inside it. Only explicitly pinned directories have a rank.
export function groupWorkspaces(roots, workspacePins) {
  const groups = new Map();
  for (const session of [...roots].sort(byRecent)) {
    const cwd = session.cwd || '';
    if (!groups.has(cwd)) groups.set(cwd, {current: [], archived: [], activity: 0});
    const group = groups.get(cwd);
    (session.archived ? group.archived : group.current).push(session);
    group.activity = Math.max(group.activity, recencyKey(session), Date.parse(session.last_event_at) || 0);
  }
  const pins = new Map(workspacePins.map((cwd, index) => [cwd, index]));
  return [...groups].sort(([a, first], [b, second]) =>
    (pins.get(a) ?? pins.size) - (pins.get(b) ?? pins.size) ||
    second.activity - first.activity || a.localeCompare(b));
}
