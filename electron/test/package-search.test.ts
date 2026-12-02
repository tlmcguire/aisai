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
    expect(lookupPackage).not.toHaveBeenCalled();

    host.querySelector<HTMLButtonElement>('#load-package-versions')!.click();
    expect(lookupPackage).toHaveBeenCalledExactlyOnceWith('example/client', 'composer');
    await vi.waitFor(() => expect(host.querySelector('#version-input option[value="1.0"]')).not.toBeNull());
  } finally {
    picker.dispose();
    host.remove();
  }
});

it('pulls a pasted versioned package without looking up registry metadata first', async () => {
  const url = 'https://pypi.org/project/flask/2.0.0/';
  const resolveLink = vi.fn(async () => ({
    link: { kind: 'package', name: 'flask', ecosystem: 'pypi', version: '2.0.0' },
  }));
  const lookupPackage = vi.fn();
  const startAudit = vi.fn();
  const picker = createPackagePicker({ resolveLink, lookupPackage, startAudit } as unknown as AppController);
  const host = document.createElement('div');
  document.body.append(host);
  host.append(picker.element);
  try {
    const input = host.querySelector<HTMLInputElement>('#package-input')!;
    input.value = url;
    input.dispatchEvent(new Event('input'));

    await picker.submit();

    expect(resolveLink).toHaveBeenCalledExactlyOnceWith(url);
    expect(lookupPackage).not.toHaveBeenCalled();
    expect(startAudit).toHaveBeenCalledExactlyOnceWith('flask', '2.0.0', 'pypi');
  } finally {
    picker.dispose();
    host.remove();
  }
});
