// @vitest-environment jsdom

import { expect, it, vi } from 'vitest';

import type { AppController } from '../src/app';
import { createPackagePicker } from '../src/views/packagePicker';

it('searches a supported registry only on request and lets the keyboard select a package', async () => {
  const searchPackages = vi.fn(async () => ['example/client']);
  const lookupPackage = vi.fn(async () => ({ name: 'example/client', latest: '1.0', versions: ['1.0'] }));
  const picker = createPackagePicker({ searchPackages, lookupPackage } as unknown as AppController);
  const host = document.createElement('div');
  document.body.append(host);
  host.append(picker.element);
  try {
    const source = host.querySelector<HTMLSelectElement>('#ecosystem-input')!;
    const input = host.querySelector<HTMLInputElement>('#package-input')!;
    const button = host.querySelector<HTMLButtonElement>('.picker-search')!;
    expect(button.hidden).toBe(true);
    source.value = 'composer';
    source.dispatchEvent(new Event('change'));
    expect(button.hidden).toBe(false);
    input.value = 'http client';
    input.dispatchEvent(new Event('input'));
    expect(searchPackages).not.toHaveBeenCalled();

    button.click();
    await vi.waitFor(() => expect(input.getAttribute('aria-expanded')).toBe('true'));
    expect(searchPackages).toHaveBeenCalledExactlyOnceWith('http client', 'composer');
    expect(host.querySelector('[role=option].picker-option')?.textContent).toBe('example/client');
    input.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown' }));
    input.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter' }));
    expect(input.value).toBe('example/client');
    expect(lookupPackage).toHaveBeenCalledExactlyOnceWith('example/client', 'composer');
  } finally {
    picker.dispose();
    host.remove();
  }
});
