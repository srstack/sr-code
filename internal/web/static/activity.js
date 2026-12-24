function duration(seconds) {
  const minutes = Math.floor(seconds / 60);
  const rest = seconds % 60;
  return minutes ? minutes + 'm' + (rest ? ' ' + rest + 's' : '') : rest + 's';
}

export function activityLabel(a, now = Date.now()) {
  const age = a?.updated ? Math.floor((now - a.updated) / 1000) : 0;
  const count = a?.background || 0;
  const extra = count > 1 ? ' · +' + (count - 1) : '';
  if (a?.phase === 'scheduled' && a.until > now) {
    return 'Scheduled · ' + duration(Math.ceil((a.until - now) / 1000)) + extra;
  }
  const silent = a?.phase === 'scheduled' && a.until ? Math.floor((now - a.until) / 1000) : age;
  if (silent >= 90) return 'No new activity for ' + duration(Math.floor(silent / 30) * 30);
  switch (a?.phase) {
    case 'scheduled': return 'Waiting for timer';
    case 'background': return 'Waiting for ' + count + ' background task' + (count === 1 ? '' : 's');
    case 'running': return count > 1 ? 'Running ' + count + ' tools' : 'Running' + (a.message ? ' · ' + a.message : '');
    case 'mcp': return 'MCP · ' + (a.message || 'In progress');
    case 'warning': return 'Warning · ' + a.message;
    case 'responding': return age < 12 ? 'Responding' : 'Waiting for agent';
    case 'thinking': return 'Thinking';
    case 'retrying': return 'Retrying';
    case 'compacting': return 'Compacting context';
    default: return 'Waiting for agent';
  }
}

// Count each text block once, even across a disconnect between a delta
// and the committed part, or when the transcript groups blocks differently.
export function missingAnswer(shown, committed, preview = '') {
  const full = (committed || []).join('') + preview;
  if (!full.startsWith(shown)) return null;
  const offset = full.length - preview.length;
  return {text: full.slice(shown.length, offset), preview: full.slice(Math.max(offset, shown.length))};
}
