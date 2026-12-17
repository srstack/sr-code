// Production builds include the component bundle. Go-only builds keep the
// plain JS views available without loading anything from outside this origin.
let configRequest;
let componentRequest;

export function loadConfig() {
  configRequest ??= fetch('/api/config')
    .then(response => response.ok ? response.json() : null)
    .catch(() => null);
  return configRequest;
}

export function loadComponentUI() {
  componentRequest ??= loadConfig().then(async config => {
    if (!config?.component_ui) return null;
    const module = await import('./components/workspace.js');
    await new Promise((resolve, reject) => {
      const link = document.createElement('link');
      link.rel = 'stylesheet';
      link.href = '/components/workspace.css';
      link.onload = resolve;
      link.onerror = () => {
        link.remove();
        reject(new Error('Could not load the component stylesheet'));
      };
      document.head.insertBefore(link, document.querySelector('link[href="/theme.css"]'));
    });
    return module;
  }).catch(err => {
    console.warn('Component UI unavailable:', err);
    return null;
  });
  return componentRequest;
}
