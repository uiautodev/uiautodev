import type { HandleClientError } from "@sveltejs/kit";

const RELOAD_AT_KEY = "uiautodev-last-reload-at";
const RELOAD_WINDOW_MS = 10_000;

export const handleError: HandleClientError = ({ status }) => {
  // A 4xx (an unknown route, for example) is a page the user can navigate away
  // from; reloading cannot fix it and used to trap the browser in a reload loop.
  if (status >= 400 && status < 500) return;

  // Reload once to recover from stale modules after a rebuild, but not again
  // within the window, so an error that survives the reload cannot loop.
  try {
    const lastReloadAt = Number(sessionStorage.getItem(RELOAD_AT_KEY) ?? 0);
    if (Date.now() - lastReloadAt < RELOAD_WINDOW_MS) return;
    sessionStorage.setItem(RELOAD_AT_KEY, String(Date.now()));
  } catch {
    return;
  }

  window.location.reload();
};
