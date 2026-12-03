// @vitest-environment jsdom
import { expect, it, vi } from 'vitest';

import { createMCPActivityPanel, type MCPToolActivity } from '../src/views/mcpActivity';

it('shows redacted incoming MCP calls and refreshes on demand', async () => {
  const load = vi.fn<() => Promise<{ entries: MCPToolActivity[] }>>()
    .mockResolvedValueOnce({ entries: [] })
    .mockResolvedValueOnce({ entries: [
      { at: '2026-11-28T14:00:00Z', tool: 'ask_codebase', ok: true, resultBytes: 425 },
      { at: '2026-11-28T13:59:00Z', tool: 'get_source', ok: false, resultBytes: 32 },
    ] })
    .mockRejectedValueOnce(new Error('internal database detail'));
  const panel = createMCPActivityPanel(load);
  await panel.refresh();
  const status = panel.element.querySelector('[role="status"]');
  expect(status?.textContent).toContain('No MCP tool calls');

  const button = panel.element.querySelector<HTMLButtonElement>('button')!;
  button.click();
  expect(button.disabled).toBe(true);
  await vi.waitFor(() => expect(button.disabled).toBe(false));
  const rows = panel.element.querySelectorAll('li');
  expect(rows).toHaveLength(2);
  expect(rows[0].textContent).toContain('ask_codebase');
  expect(rows[0].textContent).toContain('Succeeded');
  expect(rows[0].textContent).toContain('425 bytes');
  expect(rows[0].querySelector('time')?.dateTime).toBe('2026-11-28T14:00:00Z');
  expect(rows[1].textContent).toContain('get_source');
  expect(rows[1].textContent).toContain('Failed');

  await panel.refresh();
  expect(status?.textContent).toBe('MCP activity is unavailable.');
  expect(panel.element.textContent).not.toContain('internal database detail');
});
