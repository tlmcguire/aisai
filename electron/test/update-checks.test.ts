// @vitest-environment jsdom
import { expect, it, vi } from 'vitest';

import type { AisaiBridge, BackendStatus } from '../src/api/bridge';
import { scheduleUpdateChecks } from '../src/lib/updateChecks';
import { useUiStore } from '../src/state/ui';

it('checks only after consent and pauses while offline or after consent is withdrawn', () => {
  vi.useFakeTimers();
  let status: BackendStatus = { state: 'starting', mode: 'live', message: '' };
  let notify: (status: BackendStatus) => void = () => {};
  const checkForUpdates = vi.fn(async () => {});
  const bridge: Pick<AisaiBridge, 'getStatus' | 'onBackendStatus' | 'checkForUpdates'> = {
    getStatus: () => status,
    onBackendStatus(listener) {
      notify = listener;
      return () => {};
    },
    checkForUpdates,
  };
  const { setAutomaticUpdateChecks } = useUiStore.getState();
  const stop = scheduleUpdateChecks(bridge, useUiStore);
  try {
    expect(useUiStore.getState().automaticUpdateChecks).toBe(false);
    status = { ...status, state: 'ready' };
    notify(status);
    vi.advanceTimersByTime(15_000);
    expect(checkForUpdates).not.toHaveBeenCalled();

    setAutomaticUpdateChecks(true);
    vi.advanceTimersByTime(15_000);
    vi.advanceTimersByTime(6 * 60 * 60 * 1000);
    expect(checkForUpdates).toHaveBeenCalledTimes(2);

    status = { ...status, offline: true };
    notify(status);
    vi.advanceTimersByTime(6 * 60 * 60 * 1000);
    expect(checkForUpdates).toHaveBeenCalledTimes(2);

    status = { ...status, offline: false };
    notify(status);
    setAutomaticUpdateChecks(false);
    vi.advanceTimersByTime(15_000);
    expect(checkForUpdates).toHaveBeenCalledTimes(2);
  } finally {
    stop();
    setAutomaticUpdateChecks(false);
    vi.useRealTimers();
  }
});
