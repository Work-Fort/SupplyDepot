// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import pkg from '../package.json';
import css from '../src/app.css?raw';
import { manifest, mount, unmount } from '../src/index';

const NOW = Date.parse('2026-12-27T12:00:00Z');
const MINUTE = 60_000;

const pool = (account: string, more: object = {}) => ({
  id: `claude:${account}`,
  provider: 'claude',
  account,
  headroom: 62.4,
  tightest: 'weekly',
  updatedAt: NOW - 5 * MINUTE,
  ageSeconds: 300,
  fresh: true,
  stale: false,
  limited: false,
  limitedAt: null,
  retryAt: null,
  windows: [{ window: 'weekly', percent: 37.6, resetsAt: NOW + 120 * MINUTE, at: NOW, label: 'Weekly', tokens: null, estimated: false }],
  ...more,
});
const pools = (...list: object[]) => ({ at: NOW, freshForSeconds: 600, recommended: null, pools: list });

const report = (more: object = {}) => ({
  rows: [
    { key: { flow_team_id: 'tm_1' }, metrics: { input: '900', cached_input: '1800', output: '350', total: '3050', response_count: '2', turn_count: '3', error_turn_count: '1', costs: [] } },
    { key: { unattributed: true }, metrics: { total: '0', response_count: '1', costs: [] } },
  ],
  totals: { total: '3050', response_count: '3', costs: [{ micros: '1500000', currency: 'USD' }, { micros: '2000000', currency: 'EUR' }] },
  next_page_token: '',
  generated_at: '2026-12-27T12:00:00Z',
  last_successful_ingest_at: '2026-12-27T02:00:00Z',
  freshness: 'USAGE_FRESHNESS_STALE',
  ...more,
});

let el: HTMLElement;
const fetched = vi.fn<(url: string) => unknown>();
const settle = () => vi.advanceTimersByTimeAsync(50);
const text = () => el.textContent!.replace(/\s+/g, ' ');
const asked = () => new URL(String(fetched.mock.lastCall![0]), 'http://x');

/** Mounts the UI at a route. `answer` gives a body, or [status, body], or throws. */
async function open(route: string, answer: (url: string) => unknown) {
  fetched.mockImplementation(answer);
  mount(el, { fort: 'home', apiBase: '/forts/home/api/supply-depot/', connected: true, route });
  await settle();
}

beforeEach(() => {
  vi.useFakeTimers({ now: NOW });
  el = document.body.appendChild(document.createElement('div'));
  vi.stubGlobal('fetch', async (url: string) => {
    const answer = fetched(url);
    const [status, body] = Array.isArray(answer) ? answer : [200, answer];
    return new Response(JSON.stringify(body), { status });
  });
});

afterEach(() => {
  unmount(el);
  el.remove();
  fetched.mockReset();
  vi.unstubAllGlobals();
  vi.useRealTimers();
  window.history.replaceState(null, '', '/');
});

describe('the packages', () => {
  it('pins exact Voidable 0.82.1 packages', () => {
    expect(pkg.dependencies['@voidable/ui']).toBe('0.82.1');
    expect(pkg.dependencies['@voidable/theme']).toBe('0.82.1');
    expect(pkg.devDependencies['@voidable/cli']).toBe('0.82.1');
  });
});

describe('the module', () => {
  it('says the same as /ui/health', () => {
    expect(manifest).toEqual({ name: 'supply-depot', label: 'Supply Depot', route: '/quotas', display: 'nav' });
  });

  it('stops asking once it is unmounted', async () => {
    await open('/forts/home/quotas', () => pools(pool('a')));
    expect(fetched).toHaveBeenCalledTimes(1);
    expect(fetched).toHaveBeenLastCalledWith('/forts/home/api/supply-depot/v1/pools');
    unmount(el);
    await vi.advanceTimersByTimeAsync(5 * MINUTE);
    expect(fetched).toHaveBeenCalledTimes(1);
    expect(el.textContent).toBe('');
  });
});

// jsdom has no layout, so this holds on to what the layout rests on.
describe('the page', () => {
  /** What app.css declares for exactly this selector, in and out of media queries. */
  const rules = (selector: string) =>
    [...css.replace(/\/\*.*?\*\//gs, '').matchAll(/([^{}]+)\{([^{}]*)\}/g)].filter((m) => m[1]!.trim() === selector).map((m) => m[2]!.trim());

  it.each([
    ['Pools', '/forts/home/quotas', () => pools(pool('a'))],
    ['Usage reports', '/forts/home/quotas/usage', () => report()],
  ])("has all of %s in the theme's page container", async (view, route, answer) => {
    await open(route, answer);
    expect([...el.children].map((c) => c.localName)).toEqual(['void-page']);
    const page = el.querySelector('void-page.depot')!;
    expect([...page.children].map((c) => c.getAttribute('aria-label') ?? c.localName)).toEqual(['void-page-head', view]);
  });

  it('leaves the spacing of the page to the theme', () => {
    // Rules of ours are in no cascade layer, so any of these would win from the theme's.
    expect(css).not.toMatch(/(padding|max-(width|inline-size))[a-z-]*:/);
    expect(css).not.toMatch(/void-(page|page-head|section|card-grid)\b[^{}]*\{/);
    expect(rules('.depot')).toEqual([]);
  });

  it('is not widened by long IDs', () => {
    expect(rules('.depot void-card-title,\n.depot void-breadcrumbs-item').join()).toContain('overflow-wrap: anywhere');
  });
});

describe('pools', () => {
  it('shows what is left, and tells stale readings from fresh ones', async () => {
    await open('/forts/home/quotas', () =>
      pools(pool('a'), pool('b', { fresh: false, stale: true, headroom: null, updatedAt: NOW - 600 * MINUTE, limited: true, retryAt: NOW + 30 * MINUTE })),
    );
    const [a, b] = el.querySelectorAll('void-card');
    expect(a!.querySelector('void-gauge')!.getAttribute('aria-label')).toBe('claude / a: 62% left');
    expect(a!.textContent).toContain('Fresh · read 5 min ago');
    expect(a!.textContent).toContain('resets in 2 h');
    expect(b!.textContent).toContain('Stale · read 10 h ago');
    expect(b!.textContent).toContain('Limit reached · 30 min left');
    expect(b!.querySelector('void-gauge')).toBeNull();
    expect(el.querySelector('[data-kind="connection"]')).toBeNull();
    expect(a!.querySelector('a')!.getAttribute('href')).toBe('/forts/home/quotas/usage?range=7d&by=flow_team_id&provider=claude&account=a');
  });

  it('keeps the pools when the connection is lost, and says so apart from their age', async () => {
    let up = true;
    await open('/forts/home/quotas', () => {
      if (!up) throw new TypeError('Failed to fetch');
      return pools(pool('a'));
    });
    up = false;
    await vi.advanceTimersByTimeAsync(MINUTE);
    expect(text()).toContain('Disconnected');
    expect(el.querySelector('[data-kind="connection"]')!.textContent).toContain('This is what it said at');
    expect(el.querySelector('void-card')!.getAttribute('data-fresh')).toBe('true');
    // Its last reading gets old meanwhile: 5 minutes at first, and fresh for 10.
    await vi.advanceTimersByTimeAsync(5 * MINUTE);
    expect(el.querySelector('void-card')!.getAttribute('data-fresh')).toBe('false');
    up = true;
    await vi.advanceTimersByTimeAsync(MINUTE);
    expect(el.querySelector('[data-kind="connection"]')).toBeNull();
    expect(text()).not.toContain('Disconnected');
  });

  it('drops what it showed when the user may not see it any more', async () => {
    let allowed = true;
    await open('/forts/home/quotas', () => (allowed ? pools(pool('a')) : [403, { ok: false, error: 'no' }]));
    allowed = false;
    await vi.advanceTimersByTimeAsync(MINUTE);
    expect(el.querySelector('void-card')).toBeNull();
    expect(text()).toContain('pools:read');
  });

  it('finds one of very many', async () => {
    await open('/forts/home/quotas', () => pools(...Array.from({ length: 1500 }, (_, i) => pool(`acc-${i}`))));
    expect(el.querySelectorAll('void-card')).toHaveLength(48);
    el.querySelector('void-input')!.dispatchEvent(new CustomEvent('void-input', { detail: { value: 'claude 1499' } }));
    await settle();
    expect(text()).toContain('1 of 1500 pools');
    expect(el.querySelector('void-card')!.textContent).toContain('acc-1499');
  });
});

describe('usage reports', () => {
  it('shows unknown apart from 0, currencies apart, and stale usage without a lost connection', async () => {
    await open('/forts/home/quotas/usage', () => report());
    const rows = [...el.querySelectorAll('tbody tr')].map((tr) => [...tr.children].map((td) => td.textContent!.trim()));
    expect(rows).toEqual([
      ['tm_1', '3,050', '900', '1,800', '—', '—', '350', '—', '2', '3 (1 failed)', '—'],
      ['Unattributed', '0', '—', '—', '—', '—', '—', '—', '1', '—', '—'],
    ]);
    expect(el.querySelector('void-stat[label="Cost"]')!.getAttribute('value')).toBe('$1.50 + €2.00');
    expect(text()).toContain('Stale · last usage came in 10 h ago');
    expect(el.querySelector('[data-kind="connection"]')).toBeNull();
    expect(el.querySelectorAll('tbody a')).toHaveLength(1);
  });

  it('drills down by the rows, and back by the trail and the browser', async () => {
    await open('/forts/home/quotas/usage', () => report());
    el.querySelector<HTMLElement>('tbody a')!.click();
    await settle();
    expect(window.location.pathname + window.location.search).toBe('/forts/home/quotas/usage?range=7d&by=flow_project_id&flow_team_id=tm_1');
    expect(asked().searchParams.get('group_by')).toBe('USAGE_GROUP_BY_FLOW_PROJECT_ID');
    expect(asked().searchParams.get('flow_team_id')).toBe('tm_1');
    el.querySelector<HTMLElement>('void-breadcrumbs a')!.click();
    await settle();
    expect(asked().searchParams.has('flow_team_id')).toBe(false);
    window.history.replaceState(null, '', '/forts/home/quotas/usage?by=model&agent_id=agt_1');
    window.dispatchEvent(new PopStateEvent('popstate'));
    await settle();
    expect(asked().searchParams.get('agent_id')).toBe('agt_1');
  });

  it('turns pages of one and the same window', async () => {
    await open('/forts/home/quotas/usage', (url) => report(url.includes('page_token') ? {} : { next_page_token: 'two' }));
    const first = asked();
    const button = (name: string) => [...el.querySelectorAll<HTMLElement>('void-button')].find((b) => b.textContent!.trim() === name)!;
    await vi.advanceTimersByTimeAsync(MINUTE);
    button('Next').click();
    await settle();
    expect(text()).toContain('Page 2');
    expect(asked().searchParams.get('page_token')).toBe('two');
    expect(asked().searchParams.get('end')).toBe(first.searchParams.get('end'));
    button('Previous').click();
    await settle();
    expect(asked().search).toBe(first.search);
    button('Refresh').click();
    await settle();
    expect(asked().searchParams.get('end')).not.toBe(first.searchParams.get('end'));
  });

  it('never shows the rows of one report under another', async () => {
    let up = true;
    await open('/forts/home/quotas/usage', () => (up ? report() : [503, { ok: false, error: 'the database does not answer' }]));
    up = false;
    el.querySelector<HTMLElement>('tbody a')!.click();
    await settle();
    expect(el.querySelector('table')).toBeNull();
    expect(text()).toContain('There is nothing to show yet.');
  });

  it('says who can give the permission', async () => {
    await open('/forts/home/quotas/usage', () => [403, { ok: false, error: 'no permission to read reports' }]);
    expect(text()).toContain('reports:read');
    expect(text()).toContain('No permission');
  });
});
