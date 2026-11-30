import type { AisaiBridge } from '../api/bridge';
import type { useUiStore } from '../state/ui';

const STARTUP_DELAY = 15_000;
const CHECK_INTERVAL = 6 * 60 * 60 * 1000;

/** Schedule background checks only while the user has opted in and the host is online. */
export function scheduleUpdateChecks(
  bridge: Pick<AisaiBridge, 'getStatus' | 'onBackendStatus' | 'checkForUpdates'>,
  settings: Pick<typeof useUiStore, 'getState' | 'subscribe'>,
): () => void {
  let timer: ReturnType<typeof setTimeout> | undefined;
  const allowed = (): boolean => {
    const status = bridge.getStatus();
    return status.state === 'ready' && !status.offline && settings.getState().automaticUpdateChecks;
  };
  const run = (): void => {
    timer = undefined;
    if (!allowed()) return;
    void bridge.checkForUpdates().catch(console.error);
    timer = setTimeout(run, CHECK_INTERVAL);
  };
  const sync = (): void => {
    if (!allowed()) {
      clearTimeout(timer);
      timer = undefined;
    } else if (timer === undefined) {
      timer = setTimeout(run, STARTUP_DELAY);
    }
  };
  const unsubscribeStatus = bridge.onBackendStatus(sync);
  const unsubscribeSettings = settings.subscribe((state, previous) => {
    if (state.automaticUpdateChecks !== previous.automaticUpdateChecks) sync();
  });
  sync();
  return () => {
    unsubscribeSettings();
    unsubscribeStatus();
    clearTimeout(timer);
  };
}
