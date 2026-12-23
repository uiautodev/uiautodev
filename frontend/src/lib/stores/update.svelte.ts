import { get } from "svelte/store";
import { t } from "svelte-i18n";
import { getLatestVersion, getUpdateInfo, getUpdateProgress, getUpdateReleases, quitServer, startUpdate } from "$lib/api/api";
import type { UpdateInfo, UpdateProgress, UpdateRelease } from "$lib/api/schemas";
import { serverRestartFinished } from "$lib/update-restart";

const PROGRESS_POLL_MS = 500;
const RESTART_PROBE_DELAY_MS = 3000;
const RESTART_PROBE_ATTEMPTS = 60;
// The supervisor has to download the release before it can listen again. The
// server binary is around 35MB, so a slow link can take minutes; a 90 second
// budget reported timeouts while the download was still running.
const SERVER_RESTART_PROBE_ATTEMPTS = 300;
const SERVER_PROBE_TIMEOUT_MS = 5000;
const RESTART_PROBE_INTERVAL_MS = 1000;
const AUTO_CHECK_TIMEOUT_MS = 8000;
const AUTO_CHECK_THROTTLE_MS = 30_000;

function errorMessage(e: unknown): string {
  return e instanceof Error ? e.message : String(e);
}

function delay(ms: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

class UpdateStore {
  latestVersion = $state("");
  available = $state(false);
  checking = $state(false);
  installing = $state(false);
  info = $state<UpdateInfo | null>(null);
  releases = $state<UpdateRelease[]>([]);
  loadingReleases = $state(false);
  progress = $state<UpdateProgress | null>(null);
  error = $state("");
  quitting = $state(false);
  quitRequested = $state(false);
  /** True while waiting for the supervisor to bring the server back. */
  restarting = $state(false);

  #progressTimer: ReturnType<typeof setInterval> | null = null;
  #lastAutoCheck = 0;

  get percent(): number {
    return Math.max(0, Math.min(100, this.progress?.percent ?? 0));
  }

  /** Cheap availability check backed by the cached version endpoint. */
  async checkVersion(): Promise<void> {
    if (this.checking) return;
    this.checking = true;
    try {
      const result = await getLatestVersion();
      this.latestVersion = result.latest_version;
      this.available = result.update_available;
    } catch {
      // Version check is best-effort; keep the previous state.
    } finally {
      this.checking = false;
    }
  }

  /** Silent, uncached check used on desktop launch and window focus. */
  async autoCheck(force = false): Promise<void> {
    if (this.checking || this.installing) return;
    const now = Date.now();
    // Focus can fire repeatedly while switching windows; only the launch
    // check is forced so those events cannot hammer the uncached endpoint.
    if (!force && now - this.#lastAutoCheck < AUTO_CHECK_THROTTLE_MS) return;
    this.#lastAutoCheck = now;

    this.checking = true;
    const controller = new AbortController();
    const timeout = setTimeout(() => controller.abort(), AUTO_CHECK_TIMEOUT_MS);
    let failed = false;
    try {
      const info = await getUpdateInfo(controller.signal);
      this.info = info;
      this.latestVersion = info.latest;
      this.available = info.available;
      this.error = "";
      if (info.available) {
        void this.loadReleases();
      } else {
        this.releases = [];
      }
    } catch {
      // Automatic checks are best-effort. Fall back to the cached endpoint so
      // a hanging uncached request cannot keep the UI in the checking state.
      failed = true;
    } finally {
      clearTimeout(timeout);
      this.checking = false;
    }
    if (failed) await this.checkVersion();
  }

  /** Load full update details (release notes, asset, desktop flag). */
  async check(): Promise<void> {
    if (this.checking || this.installing) return;
    this.checking = true;
    this.error = "";
    this.releases = [];
    try {
      const info = await getUpdateInfo();
      this.info = info;
      this.latestVersion = info.latest;
      this.available = info.available;
      if (info.available) void this.loadReleases();
    } catch (e) {
      this.info = null;
      this.error = errorMessage(e);
    } finally {
      this.checking = false;
    }
  }

  /**
   * Load release notes for every skipped version. Kept separate from check()
   * so a long history of versions never delays the update card.
   */
  async loadReleases(): Promise<void> {
    if (this.loadingReleases) return;
    this.loadingReleases = true;
    try {
      const result = await getUpdateReleases();
      this.releases = result.updates ?? [];
    } catch {
      // Release notes are best-effort; the card falls back to info.notes.
      this.releases = [];
    } finally {
      this.loadingReleases = false;
    }
  }

  /** Start the desktop installer and follow its progress. */
  async install(): Promise<void> {
    if (this.installing || !this.info?.available || !this.info.desktop) return;
    this.installing = true;
    this.error = "";
    this.progress = { active: true, percent: 0 };
    try {
      await startUpdate();
      this.#startProgressPolling();
    } catch (e) {
      this.installing = false;
      this.progress = null;
      this.error = errorMessage(e);
    }
  }

  /**
   * Ask the standalone server to quit. A supervisor restarts it, which picks
   * up the release the dashboard cannot install in place.
   */
  async quit(token: string): Promise<void> {
    if (this.quitting || this.quitRequested) return;
    this.quitting = true;
    this.error = "";
    const previousVersion = this.info?.current ?? "";
    try {
      await quitServer(token);
      this.quitRequested = true;
      this.restarting = true;
      // The supervisor restarts the server after the process exits; keep the
      // page on the waiting state until the release is actually running.
      void this.#waitForServerRestart(previousVersion);
    } catch (e) {
      this.error = errorMessage(e);
    } finally {
      this.quitting = false;
    }
  }

  /** Resume an update started elsewhere (e.g. the native menu). */
  async resume(): Promise<boolean> {
    try {
      const progress = await getUpdateProgress();
      const finished = !progress.active && progress.percent >= 100 && !progress.error;
      if (!progress.active && !finished) return false;
      this.installing = true;
      this.progress = progress;
      try {
        this.info = await getUpdateInfo();
      } catch {
        // The update may have already restarted the app.
      }
      if (progress.active) {
        this.#startProgressPolling();
      } else {
        await this.#waitForRestart();
      }
      return true;
    } catch {
      return false;
    }
  }

  #startProgressPolling(): void {
    this.#stopProgressPolling();
    this.#progressTimer = setInterval(async () => {
      try {
        const progress = await getUpdateProgress();
        this.progress = progress;
        if (progress.error) {
          this.error = progress.error;
          this.installing = false;
          this.#stopProgressPolling();
        } else if (!progress.active && progress.percent >= 100) {
          this.#stopProgressPolling();
          await this.#waitForRestart();
        }
      } catch {
        // The server may be restarting; waitForRestart handles recovery.
      }
    }, PROGRESS_POLL_MS);
  }

  #stopProgressPolling(): void {
    if (this.#progressTimer) {
      clearInterval(this.#progressTimer);
      this.#progressTimer = null;
    }
  }

  /**
   * Follow the supervisor restart after a server quit and reload once the new
   * process reports the release. A successful response alone is not enough:
   * the supervisor may still be installing the release the old process left.
   */
  async #waitForServerRestart(previousVersion: string): Promise<void> {
    // Let the old process exit and the supervisor start the replacement.
    await delay(RESTART_PROBE_DELAY_MS);
    for (let attempt = 0; attempt < SERVER_RESTART_PROBE_ATTEMPTS; attempt++) {
      const controller = new AbortController();
      const timeout = setTimeout(() => controller.abort(), SERVER_PROBE_TIMEOUT_MS);
      try {
        // The cached version endpoint is cheap enough to poll; the full update
        // info would hit the release manifest on every attempt.
        const info = await getLatestVersion(controller.signal);
        if (serverRestartFinished(info, previousVersion)) {
          location.reload();
          return;
        }
      } catch {
        // The replacement process may still be downloading or starting.
      } finally {
        clearTimeout(timeout);
      }
      await delay(RESTART_PROBE_INTERVAL_MS);
    }
    this.restarting = false;
    // Let the user retry once the supervisor is up: keep the quit button
    // enabled instead of leaving the card stuck in the requested state.
    this.quitRequested = false;
    this.error = get(t)("config.update.serverRestartTimeout");
  }

  async #waitForRestart(): Promise<void> {
    const previousVersion = this.info?.current;
    const targetVersion = this.info?.latest;
    const versionChanged = Boolean(previousVersion && targetVersion && previousVersion !== targetVersion);
    let sawFailure = false;

    // Give the old process time to quit and the relaunch helper to start the
    // new one before probing the API.
    await delay(RESTART_PROBE_DELAY_MS);
    for (let attempt = 0; attempt < RESTART_PROBE_ATTEMPTS; attempt++) {
      try {
        const info = await getUpdateInfo();
        const restarted = versionChanged
          ? info.current === targetVersion
          : previousVersion
            ? info.current !== previousVersion || sawFailure
            : sawFailure;
        if (restarted) {
          location.reload();
          return;
        }
      } catch {
        // The replacement process may not be listening yet.
        sawFailure = true;
      }
      await delay(RESTART_PROBE_INTERVAL_MS);
    }
    this.installing = false;
    this.error = get(t)("config.update.restartTimeout");
  }
}

export const updateStore = new UpdateStore();
