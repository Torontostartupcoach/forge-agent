(() => {
  const live = document.querySelector('[data-live]');
  const status = document.querySelector('#connection');
  const refresh = document.querySelector('#reconnect');
  if (!live || !status || !refresh) return;
  let busy = false;
  const updateStatus = (message, disconnected = false) => {
    status.textContent = message;
    status.classList.toggle('disconnected', disconnected);
  };
  const update = async (manual = false) => {
    if (busy || (!manual && (document.hidden || live.contains(document.activeElement) || live.querySelector('details[open]')))) return;
    busy = true;
    try {
      const url = new URL(window.location.href);
      url.searchParams.set('partial', '1');
      const response = await fetch(url, { credentials: 'same-origin', cache: 'no-store', redirect: 'error', signal: AbortSignal.timeout(10000) });
      if (response.status === 401) { updateStatus('Session expired. Sign in again.', true); return; }
      if (!response.ok) throw Error('Update unavailable');
      const html = await response.text();
      if (manual || (!live.contains(document.activeElement) && !live.querySelector('details[open]'))) {
        if (live.innerHTML.trim() !== html.trim()) live.innerHTML = html;
      }
      updateStatus('Live · updated ' + new Date().toLocaleTimeString());
    } catch (_) {
      updateStatus('Disconnected · retry or refresh', true);
    } finally { busy = false; }
  };
  refresh.addEventListener('click', () => update(true));
  window.setInterval(() => update(), 5000);
})();
