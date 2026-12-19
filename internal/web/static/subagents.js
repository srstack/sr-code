// Build a forest from explicit parent links. A fork can have a parent ID
// without being a subagent. Keep it independent, including Pi branches.
export function subagentTree(sessions) {
  const byId = new Map(sessions.map(s => [s.id, s]));
  const parent = new Map();
  const children = new Map();
  // Only independent sessions start sidebar rows. Keep unmatched children
  // in byId for direct links and attach them when their parent appears.
  const roots = [];
  for (const s of sessions) {
    if (!s.is_subagent) {
      roots.push(s);
      continue;
    }
    const owner = byId.get(s.parent_id);
    if (!owner || owner.backend !== s.backend || owner.id === s.id) continue;
    // Break a malformed cycle at its final edge.
    let ancestor = owner;
    while (ancestor && ancestor !== s) ancestor = parent.get(ancestor.id);
    if (ancestor) continue;
    parent.set(s.id, owner);
    if (!children.has(owner.id)) children.set(owner.id, []);
    children.get(owner.id).push(s);
  }
  return { byId, parent, children, roots };
}

export function shortAgentID(id) {
  return id.split('::').at(-1).replace(/^(agent-|session-|sess_|ses_)/, '').slice(0, 8);
}
