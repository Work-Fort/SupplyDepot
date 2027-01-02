// SPDX-License-Identifier: Apache-2.0
import '@voidable/ui';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import pkg from '../package.json';
import css from '../src/app.css?raw';
import { manifest, mount, unmount } from '../src/index';

// jsdom has no form-associated elements, which void-input and void-select are.
Object.assign(ElementInternals.prototype, { setFormValue() {}, setValidity() {} });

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
const pools = (...list: object[]) => ({ at: NOW, freshForSeconds: 600, recommended: null as string | null, pools: list });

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

const tokens = (input: number, output: number, cacheWrite5m = 0, cacheWrite1h = 0, cacheRead = 0) => ({
  input,
  output,
  cacheWrite5m,
  cacheWrite1h,
  cacheRead,
  total: input + output + cacheWrite5m + cacheWrite1h + cacheRead,
});
const share = (percent: number | null, budget: number | null = null, state = 'none') => ({ percent, budget, state, tokens: tokens(1, 1) });
const project = (name: string, weekly: object, session: object, more: object = {}) => ({
  path: `/src/${name}`,
  name,
  reserveUser: false,
  state: 'none',
  lastActive: '2026-12-27T11:00:00Z',
  byModel: {},
  windowUsage: { weekly, session },
  ...more,
});
const windowReport = (percent: number | null, more: object = {}) => ({
  known: true,
  shown: true,
  percent,
  resetsAt: '2026-12-29T12:00:00Z',
  local: percent,
  elsewhere: 0,
  reserve: null,
  reserveState: 'none',
  calibration: { calibrated: false, steps: 0, stepsFromElsewhere: 0, error: 0 },
  ...more,
});
/** What /v1/status says, with each window under its own key too, as the service sends it. */
const accountReport = (more: object = {}) => {
  const reports = {
    weekly: windowReport(65, { elsewhere: 5, reserve: 10, calibration: { calibrated: true, steps: 42, stepsFromElsewhere: 1, error: 1.2 } }),
    session: windowReport(20),
  };
  return {
    provider: 'claude',
    generatedAt: '2026-12-27T12:00:00Z',
    windows: [
      { id: 'weekly', label: 'weekly', primary: true, listed: true },
      { id: 'session', label: 'session', primary: false, listed: true },
    ],
    windowReports: reports,
    ...reports,
    projects: [
      project('docs', share(3), share(0)),
      project('api', share(20, 15, 'over'), share(5), { byModel: { opus: tokens(8_000, 100_000, 300_000, 700_000, 2_500_000) } }),
      project('web', share(14, 16, 'near'), share(15), { reserveUser: true, byModel: { sonnet: tokens(500, 4_000) } }),
      project('data', share(9, 20, 'ok'), share(0)),
      project('app', share(6), share(0)),
      project('ops', share(4), share(0)),
      project('lab', share(2.5), share(0)),
      project('box', share(1.5), share(0)),
      project('idle', share(0), share(0)),
    ],
    machines: [],
    ...more,
  };
};
/** Answers for the Plan view. */
const plan = (status: (url: string) => unknown = () => accountReport(), list = pools(pool('a'))) => (url: string) =>
  url.includes('/v1/status') ? status(url) : list;

let el: HTMLElement;
const fetched = vi.fn<(url: string) => unknown>();
/** What the service keeps for the user, and the bodies that it was sent to keep. */
let preferences: { monthly_target_usd_micros?: string } = {};
const saves: object[] = [];
/** Answers for /v1/preferences in place of the usual. */
let onPreferences: ((method: string) => unknown) | undefined;
function preferencesAnswer(method: string, body: string | undefined): unknown {
  if (method === 'PUT') saves.push(JSON.parse(body!));
  const other = onPreferences?.(method);
  if (other !== undefined) return other;
  if (method === 'PUT') preferences = JSON.parse(body!);
  return { preferences };
}
const settle = () => vi.advanceTimersByTimeAsync(50);
const text = () => el.textContent!.replace(/\s+/g, ' ');
const headers = () => [...el.querySelectorAll('thead th')].map((th) => th.textContent!.trim());

const trigger = () => el.querySelector<HTMLElement>('void-button[aria-label="More actions"]')!;
const items = () => [...el.querySelectorAll<HTMLElement>('void-dropdown-menu-item')];
const item = (label: string) => items().find((i) => i.textContent!.trim() === label)!;
const isOpen = () => el.querySelector('void-dropdown-menu')!.hasAttribute('open');

/** Opens "More actions" and clicks one of them. */
async function choose(label: string) {
  trigger().click();
  await settle();
  expect(isOpen()).toBe(true);
  item(label).click();
  await settle();
  expect(isOpen()).toBe(false);
}

/** The same with the keyboard alone, from the menu's button. */
async function chooseByKey(label: string) {
  const press = async (key: string) => {
    document.activeElement!.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true }));
    await settle();
  };
  trigger().focus();
  await press('ArrowDown');
  for (let i = 0; document.activeElement !== item(label) && i < items().length; i++) await press('ArrowDown');
  expect(document.activeElement).toBe(item(label));
  await press('Enter');
  expect(isOpen()).toBe(false);
  expect(document.activeElement).toBe(trigger());
}

async function search(value: string) {
  const input = el.querySelector<HTMLInputElement>('void-input input')!;
  input.value = value;
  input.dispatchEvent(new Event('input', { bubbles: true }));
  await settle();
}

const asked = () => new URL(String(fetched.mock.lastCall![0]), 'http://x');

/** Mounts the UI at a route, in place of what was open. `answer` gives a body, or [status, body], or throws. */
async function open(route: string, answer: (url: string) => unknown) {
  unmount(el);
  fetched.mockImplementation(answer);
  mount(el, { fort: 'home', apiBase: '/forts/home/api/supply-depot/', connected: true, route });
  await settle();
}

beforeEach(() => {
  vi.useFakeTimers({ now: NOW });
  el = document.body.appendChild(document.createElement('div'));
  vi.stubGlobal('fetch', async (url: string, init?: RequestInit) => {
    const isPreferences = url === '/forts/home/api/supply-depot/v1/preferences';
    const answer = await (isPreferences ? preferencesAnswer(init?.method ?? 'GET', init?.body as string | undefined) : fetched(url));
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
  preferences = {};
  saves.length = 0;
  onPreferences = undefined;
});

describe('the packages', () => {
  it('pins exact Voidable 0.97.1 packages', () => {
    expect(pkg.dependencies['@voidable/ui']).toBe('0.97.1');
    expect(pkg.dependencies['@voidable/theme']).toBe('0.97.1');
    expect(pkg.devDependencies['@voidable/cli']).toBe('0.97.1');
  });
});

describe('the module', () => {
  it('says the same as /ui/health', () => {
    expect(manifest).toEqual({ name: 'supply-depot', label: 'AI Usage', route: '/quotas', display: 'nav' });
  });

  it('stops asking once it is unmounted', async () => {
    await open('/forts/home/quotas/pools', () => pools(pool('a')));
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
    ['Plan', '/forts/home/quotas', plan()],
    ['Pools', '/forts/home/quotas/pools', () => pools(pool('a'))],
    ['Usage reports', '/forts/home/quotas/usage', () => report()],
  ])("has all of %s in the theme's page container", async (view, route, answer) => {
    await open(route, answer);
    expect([...el.children].map((c) => c.localName)).toEqual(['void-shell']);
    const shell = el.querySelector('void-shell')!;
    expect(shell.getAttribute('nav')).toBe('side');
    expect([...shell.children].map((c) => c.localName)).toEqual(['void-sidebar', 'void-page']);
    expect(shell.querySelector('void-page')!.getAttribute('width')).toBe('full');
    const page = el.querySelector('void-page.depot')!;
    expect([...page.children].map((c) => c.getAttribute('aria-label') ?? c.localName)).toEqual(['void-page-head', view]);
  });

  it('uses void-shell side navigation sidebar for main views', async () => {
    const flat = (e: Element) => e.textContent!.replace(/\s+/g, ' ').trim();
    const links = () => [...el.querySelectorAll<HTMLAnchorElement>('void-shell[nav="side"] > void-sidebar > void-nav-links > a')];
    const link = (label: string) => links().find((a) => flat(a).startsWith(label))!;
    const current = () => [...el.querySelectorAll('void-sidebar [aria-current]')].map((a) => [flat(a), a.getAttribute('aria-current')]);
    const headings = () => [...el.querySelectorAll('void-page-head > h1, void-page-head > .depot-lead')].map(flat);
    const answer = (url: string) => (url.includes('/v1/usage') ? report() : plan(undefined, pools(pool('a'), pool('b')))(url));

    await open('/forts/home/quotas/usage', answer);
    // No view has asked for the pools yet, so there is no count.
    expect(links().map(flat)).toEqual(['Plan', 'All pools', 'Usage reports']);
    expect(links().map((a) => a.getAttribute('href'))).toEqual([
      '/forts/home/quotas',
      '/forts/home/quotas/pools',
      '/forts/home/quotas/usage?range=7d&by=flow_team_id',
    ]);
    expect(current()).toEqual([['Usage reports', 'page']]);
    expect(headings()).toEqual(['Usage reports', 'Tokens and turns by team, project, or agent']);
    const sidebar = el.querySelector('void-sidebar')!;
    expect([sidebar.getAttribute('role'), sidebar.getAttribute('aria-label')]).toEqual(['navigation', 'AI Usage']);
    expect(flat(sidebar.querySelector('void-brand')!)).toBe('AI Usage');
    for (const named of [sidebar.querySelector('void-brand')!, ...links()]) {
      expect(named.querySelector('svg[aria-hidden="true"]')!.getAttribute('fill')).toBe('none');
    }

    link('All pools').click();
    await settle();
    expect(window.location.pathname).toBe('/forts/home/quotas/pools');
    expect(current()).toEqual([['All pools 2', 'page']]);
    expect(headings()).toEqual(['All pools', 'Remaining headroom across accounts']);
    link('Plan').click();
    await settle();
    expect(current()).toEqual([['Plan', 'page']]);
    expect(headings()).toEqual(['Plan', "Each project's share of your plan"]);

    // The address leads the sidebar too: the browser's Back, and Scope's deep links.
    window.history.replaceState(null, '', '/forts/home/quotas/pools');
    window.dispatchEvent(new PopStateEvent('popstate'));
    await settle();
    expect(current()).toEqual([['All pools 2', 'page']]);
    expect(headings()).toEqual(['All pools', 'Remaining headroom across accounts']);
    window.dispatchEvent(new CustomEvent('workfort:deep-link', { detail: { serviceRoute: '/quotas', path: '/quotas/usage' } }));
    await settle();
    expect(current()).toEqual([['Usage reports', 'page']]);
    expect(headings()).toEqual(['Usage reports', 'Tokens and turns by team, project, or agent']);

    expect(el.querySelectorAll('void-nav-menu')).toHaveLength(0);
    expect(el.querySelectorAll('void-page nav, void-page void-nav-links')).toHaveLength(0);

    // Who may not see the pools any more isn't told how many there are.
    fetched.mockImplementation(() => [403, { ok: false, error: 'no' }]);
    link('All pools').click();
    await settle();
    expect(current()).toEqual([['All pools', 'page']]);
    expect(headings()).toEqual(['All pools', 'Remaining headroom across accounts']);
  });

  it('uses full page width and keeps Recommended as the only pool badge', async () => {
    const windows = [{ window: 'weekly', percent: 100, resetsAt: NOW + 120 * MINUTE, at: NOW, label: 'Weekly', tokens: 500, estimated: true }];
    const limited = { limited: true, retryAt: NOW + 30 * MINUTE, windows };
    const old = { fresh: false, stale: true, updatedAt: NOW - 600 * MINUTE };
    const flat = (e: Element) => e.textContent!.replace(/\s+/g, ' ').trim();

    for (const [more, reading] of [
      [limited, ['success', 'Fresh · 5 min ago']],
      [{ ...limited, ...old }, ['warning', 'Stale · 10 h ago']],
    ] as const) {
      const list = { ...pools(pool('a', more), pool('b', more)), recommended: 'claude:a' };
      const check = (where: Element, badges: string[]) => {
        expect([...where.querySelectorAll('void-badge')].map(flat)).toEqual(badges);
        expect([...where.querySelectorAll('void-state')].map((s) => [s.getAttribute('color'), flat(s)])).toEqual([reading, ['error', 'Limit reached · 30 min left']]);
        const estimated = where.querySelector('[title="Estimated from a configured token cap"]')!;
        expect(flat(estimated)).toBe('Estimated');
        expect([estimated.localName, estimated.className]).toEqual(['span', 'depot-muted']);
      };

      await open('/forts/home/quotas', plan(undefined, list));
      expect(el.querySelector('void-page')!.getAttribute('width')).toBe('full');
      check(el.querySelector('.depot-plan')!, ['Recommended']);

      await open('/forts/home/quotas/pools', () => list);
      expect(el.querySelector('void-page')!.getAttribute('width')).toBe('full');
      const [a, b] = el.querySelectorAll('void-card');
      check(a!, ['Recommended']);
      check(b!, []);
    }

    await open('/forts/home/quotas/usage', () => report());
    expect(el.querySelector('void-page')!.getAttribute('width')).toBe('full');
  });

  it('leaves the spacing of the page to the theme', () => {
    // Rules of ours are in no cascade layer, so any of these would win from the theme's.
    expect(css).not.toMatch(/(padding|max-(width|inline-size))[a-z-]*:/);
    expect(css).not.toMatch(/void-(page|page-head|section|card-grid)\b[^{}]*\{/);
    expect(rules('.depot')).toEqual([]);
  });

  it.each([
    ['Plan', '/forts/home/quotas', plan()],
    ['Pools', '/forts/home/quotas/pools', () => pools(pool('a'))],
    ['Usage reports', '/forts/home/quotas/usage', () => report()],
  ])('has equal space above and below the toolbar of %s', async (_, route, answer) => {
    await open(route, answer);
    expect(el.querySelector('void-page > void-page-head + .depot-view > .depot-toolbar:first-child')).not.toBeNull();
    // Each takes the theme's own gap there to the same one, at every width.
    expect(rules('.depot-view')).toEqual(['margin-block-start: calc(var(--void-gap-stack) - var(--void-gap-group));']);
    expect(rules('.depot-view > .depot-toolbar')).toEqual(['margin-block-end: calc(var(--void-gap-stack) - var(--void-gap-inside));']);
  });

  it('is not widened by long IDs', () => {
    expect(rules('.depot void-card-title,\n.depot void-breadcrumbs-item').join()).toContain('overflow-wrap: anywhere');
  });
});

describe('pools', () => {
  it('shows what is left, and tells stale readings from fresh ones', async () => {
    await open('/forts/home/quotas/pools', () =>
      pools(pool('a'), pool('b', { fresh: false, stale: true, headroom: null, updatedAt: NOW - 600 * MINUTE, limited: true, retryAt: NOW + 30 * MINUTE })),
    );
    const [a, b] = el.querySelectorAll('void-card');
    expect(a!.querySelector('void-gauge')!.getAttribute('aria-label')).toBe('claude / a: 62% left');
    expect(a!.textContent).toContain('Fresh · 5 min ago');
    expect(a!.textContent).toContain('resets in 2 h');
    expect(b!.textContent).toContain('Stale · 10 h ago');
    expect(b!.textContent).toContain('Limit reached · 30 min left');
    expect(b!.querySelector('void-gauge')).toBeNull();
    expect(el.querySelector('[data-kind="connection"]')).toBeNull();
    expect(a!.querySelector('void-card-title a')!.getAttribute('href')).toBe('/forts/home/quotas?provider=claude&account=a');
    expect(a!.querySelector('void-card-footer a')!.getAttribute('href')).toBe('/forts/home/quotas/usage?range=7d&by=flow_team_id&provider=claude&account=a');
  });

  it('keeps the pools when the connection is lost, and says so apart from their age', async () => {
    let up = true;
    await open('/forts/home/quotas/pools', () => {
      if (!up) throw new TypeError('Failed to fetch');
      return pools(pool('a'));
    });
    up = false;
    await vi.advanceTimersByTimeAsync(MINUTE);
    expect(text()).toContain('Disconnected');
    expect(el.querySelector('[data-kind="connection"] void-alert-title')!.textContent).toBe("Can't reach AI Usage");
    expect(el.querySelector('[data-kind="connection"]')!.textContent).toMatch(/Showing data from .+\. It may be out of date\. Retrying automatically\./);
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
    await open('/forts/home/quotas/pools', () => (allowed ? pools(pool('a')) : [403, { ok: false, error: 'no' }]));
    allowed = false;
    await vi.advanceTimersByTimeAsync(MINUTE);
    expect(el.querySelector('void-card')).toBeNull();
    expect(text()).toContain("You don't have permission to view pools. Ask an admin for pools:read.");
  });

  it('finds one of very many', async () => {
    await open('/forts/home/quotas/pools', () => pools(...Array.from({ length: 1500 }, (_, i) => pool(`acc-${i}`))));
    expect(el.querySelectorAll('void-card')).toHaveLength(48);
    el.querySelector('void-input')!.dispatchEvent(new CustomEvent('void-input', { detail: { value: 'claude 1499' } }));
    await settle();
    expect(text()).toContain('1 of 1500 pools');
    expect(el.querySelector('void-card')!.textContent).toContain('acc-1499');
  });
});

describe('plan', () => {
  const rows = () => [...el.querySelectorAll<HTMLElement>('[role="treeitem"]')];
  const names = () => rows().map((r) => r.querySelector('.depot-name')!.textContent!.trim());
  const row = (name: string) => rows().find((r) => r.querySelector('.depot-name')!.textContent!.trim() === name)!;
  const chosen = () => rows().filter((r) => r.getAttribute('aria-selected') === 'true').map((r) => r.querySelector('.depot-name')!.textContent!.trim());
  const segments = () => [...el.querySelectorAll('.depot-arc')].map((a) => a.getAttribute('data-segment'));
  const readout = () => el.querySelector('.depot-readout')!.textContent!.replace(/\s+/g, ' ').trim();
  const part = (selector: string) => el.querySelector(selector)!.textContent!.replace(/\s+/g, ' ');
  const models = () => [...el.querySelectorAll('.depot-models tbody tr')].map((tr) => [...tr.children].map((td) => td.textContent!.trim()));
  const press = async (key: string) => {
    el.querySelector('[role="tree"]')!.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true }));
    await settle();
  };
  const pick = async (label: string, value: string) => {
    const select = el.querySelector<HTMLSelectElement>(`void-select select[aria-label="${label}"]`)!;
    select.value = value;
    select.dispatchEvent(new Event('change', { bubbles: true }));
    await settle();
  };

  it('renders allot-style plan dashboard with donut, ranked breakdown, and model detail', async () => {
    await open('/forts/home/quotas', plan());
    expect(text()).toContain("Each project's share of your plan");
    const strip = part('.depot-plan');
    for (const words of ['Weekly', '65.0%', 'resets ', 'Calibrated · 42 steps · ±1.2 pts', 'Fresh · 5 min ago', 'Reserve · Weekly 10% held back for reserve users']) {
      expect(strip).toContain(words);
    }
    expect(el.querySelector('.depot-plan void-progress')!.getAttribute('target')).toBe('90');
    // The page's heading names the view, and the bar and the filter name the window.
    expect(el.querySelectorAll('.depot-plan [data-void-type="label"], .depot-share [data-void-type="label"]')).toHaveLength(0);

    expect(segments()).toEqual(['1', '2', '3', '4', '5', '6', 'other', 'elsewhere', 'left', 'reserve']);
    expect(readout()).toBe('~20.0%api');
    expect(part('.depot-caption')).toMatch(/65\.0% used\s*35\.0% left · resets /);

    expect(names()).toEqual(['api', 'web', 'data', 'app', 'ops', 'docs', 'Other projects', 'Elsewhere', 'Left']);
    expect(row('api').textContent).toMatch(/~20\.0%\s*\/ 15%/);
    expect(row('api').getAttribute('data-state')).toBe('over');
    expect(row('web').getAttribute('data-state')).toBe('near');
    expect(row('app').querySelector('.depot-budget')!.textContent).toBe('');
    expect(row('Other projects').textContent).toContain('~4.0%');
    expect(row('Left').textContent).toMatch(/Left\s*35\.0%/);

    expect(part('.depot-detail')).toContain('Budget · Weekly 15%');
    expect(part('.depot-detail')).toContain('Last active ');
    expect(el.querySelector('.depot-detail a')!.getAttribute('href')).toBe('/forts/home/quotas/usage?range=7d&by=flow_team_id&provider=claude&account=a');
    expect([...el.querySelectorAll('.depot-models th')].map((th) => th.textContent!.trim())).toEqual(['Model', 'Output', 'Input', 'Cache write', 'Cache read']);
    expect(models()).toEqual([['opus', '100K', '8K', '1M', '2.5M']]);

    row('web').click();
    await settle();
    expect(chosen()).toEqual(['web']);
    expect(readout()).toBe('~14.0%web');
    expect(models()).toEqual([['sonnet', '4K', '500', '0', '0']]);
    expect(part('.depot-detail')).toContain('Reserve user');
    await press('ArrowDown');
    expect(chosen()).toEqual(['data']);
    expect(part('.depot-models')).toContain('No model breakdown yet.');
    await press('ArrowUp');
    await press('ArrowUp');
    expect(chosen()).toEqual(['api']);
    expect(models()).toHaveLength(1);

    // The pointer shows a project, and leaves the chosen one as it was.
    el.querySelector('.depot-arc[data-segment="3"]')!.dispatchEvent(new MouseEvent('mouseenter'));
    await settle();
    expect(readout()).toBe('~9.0%data');
    el.querySelector('.depot-arc')!.parentElement!.dispatchEvent(new MouseEvent('mouseleave'));
    await settle();
    expect(chosen()).toEqual(['api']);
    el.querySelector('.depot-arc[data-segment="reserve"]')!.dispatchEvent(new MouseEvent('click', { bubbles: true }));
    await settle();
    expect(readout()).toBe('35.0%Left');
    expect(part('.depot-detail')).toMatch(/Remaining quota\s*35\.0% left in Weekly/);

    row('Other projects').click();
    await settle();
    expect(row('Other projects').getAttribute('aria-expanded')).toBe('true');
    expect(names().slice(6)).toEqual(['Other projects', 'lab', 'box', 'Elsewhere', 'Left']);
    await press('ArrowDown');
    expect(readout()).toBe('~2.5%lab');
    expect(el.querySelector('.depot-arc[data-segment="other"]')!.hasAttribute('data-selected')).toBe(true);
    await press('ArrowUp');
    await press('Enter');
    expect(row('Other projects').getAttribute('aria-expanded')).toBe('false');
    expect(names()).toHaveLength(9);
  });

  it('switches accounts and windows cleanly within the four-control toolbar limit', async () => {
    const list = { ...pools(pool('a'), pool('my team+1')), recommended: 'claude:my team+1' };
    await open(
      '/forts/home/quotas',
      plan((url) => (url.includes('account=a') ? accountReport() : accountReport({ projects: [project('solo', share(60), share(20))] })), list),
    );
    const controls = (line: Element) => line.querySelectorAll('a, void-button, void-input, void-select');
    const check = () => {
      for (const line of el.querySelectorAll('.depot-toolbar, void-page-head, void-actions, void-card-footer, .depot-plan, .depot-stage, .depot-detail')) {
        expect(controls(line).length, line.outerHTML).toBeLessThanOrEqual(4);
      }
    };
    // The recommended one at first. A "+" would be itself to the service, not a space.
    expect(fetched).toHaveBeenLastCalledWith('/forts/home/api/supply-depot/v1/status?provider=claude&account=my%20team%2B1');
    expect(text()).toContain('Recommended');
    expect(names()).toContain('solo');
    expect([...controls(el.querySelector('.depot-toolbar')!)].map((c) => (c.querySelector('select') ?? c).getAttribute('aria-label'))).toEqual(['Account', 'Window', 'More actions']);
    expect(items().map((i) => i.textContent!.trim())).toEqual(['Refresh', 'View usage', 'All pools']);
    check();

    await pick('Account', 'claude:a');
    expect(fetched).toHaveBeenLastCalledWith('/forts/home/api/supply-depot/v1/status?provider=claude&account=a');
    expect(window.location.pathname + window.location.search).toBe('/forts/home/quotas?provider=claude&account=a');
    expect(names()).not.toContain('solo');
    expect(names()[0]).toBe('api');

    await pick('Window', 'session');
    expect(part('.depot-plan')).toContain('Session');
    expect(part('.depot-plan')).toContain('20.0%');
    expect(part('.depot-plan')).not.toContain('Reserve ·');
    expect(part('.depot-caption')).toContain('20.0% used');
    expect(segments()).toEqual(['1', '2', 'left']);
    expect(names()).toEqual(['web', 'api', 'Left']);
    // The service counts models in the primary window only, and that is said.
    expect(el.querySelector('.depot-models [data-void-type="label"]')!.textContent).toBe('Weekly');

    const before = fetched.mock.calls.length;
    await choose('Refresh');
    expect(fetched).toHaveBeenCalledTimes(before + 2);
    await choose('All pools');
    expect(window.location.pathname).toBe('/forts/home/quotas/pools');
    check();
    el.querySelectorAll<HTMLElement>('void-card-title a')[1]!.click();
    await settle();
    expect(names()).toContain('solo');
    fetched.mockImplementation(() => report());
    await choose('View usage');
    expect(asked().searchParams.get('account')).toBe('my team+1');
    expect(text()).toContain('Token');
    check();
  });

  it('falls back gracefully when status returns 403 or has no projects', async () => {
    await open('/forts/home/quotas', plan(() => [403, { ok: false, error: 'no' }]));
    expect(part('.depot-plan')).toContain('37.6%');
    expect(part('.depot-plan')).toContain('Weekly');
    expect(text()).toContain('Project breakdown requires usage:read.');
    expect(el.querySelector('void-alert')).toBeNull();
    expect(el.querySelector('.depot-stage')).toBeNull();

    await open('/forts/home/quotas', plan(() => accountReport({ projects: [] })));
    expect(part('.depot-plan')).toContain('65.0%');
    expect(text()).toContain('No project usage yet');
    expect(text()).toContain('Usage appears here once projects run on this account.');

    // A plan that reports no percentages, only tokens.
    const metered = pool('a', { headroom: null, windows: [{ window: '5h', percent: null, resetsAt: null, at: NOW, label: '5 hours', tokens: 1200, estimated: false }] });
    await open('/forts/home/quotas', plan(() => accountReport({ windows: [], windowReports: {} }), pools(metered)));
    expect(part('.depot-plan')).toContain('Headroom unknown · 1,200 tokens');
    expect(text()).toContain('No project usage yet');
  });

  it('keeps the breakdown when the connection is lost, and drops it when access is', async () => {
    let status: () => unknown = () => accountReport();
    await open('/forts/home/quotas', plan(() => status()));
    status = () => [503, { ok: false, error: 'down' }];
    await vi.advanceTimersByTimeAsync(MINUTE);
    expect(names()).toContain('api');
    expect(text()).toContain('Disconnected');
    expect(el.querySelectorAll('[data-kind="connection"]')).toHaveLength(1);
    status = () => [403, { ok: false, error: 'no' }];
    await vi.advanceTimersByTimeAsync(MINUTE);
    expect(names()).toEqual([]);
    expect(text()).toContain('Project breakdown requires usage:read.');
    expect(part('.depot-plan')).toContain('37.6%');
  });

  it('stays scannable with more than a thousand projects', async () => {
    const many = Array.from({ length: 1200 }, (_, i) => project(`p${i}`, share(60 / 1200), share(0)));
    await open('/forts/home/quotas', plan(() => accountReport({ projects: many })));
    expect(rows()).toHaveLength(9);
    expect(row('Other projects').textContent).toContain('~59.7%');
  });
});

describe('usage reports', () => {
  it('shows unknown apart from 0, currencies apart, and stale usage without a lost connection', async () => {
    await open('/forts/home/quotas/usage', () => report());
    await choose('Show token details');
    const rows = [...el.querySelectorAll('tbody tr')].map((tr) => [...tr.children].map((td) => td.textContent!.trim()));
    expect(rows).toEqual([
      ['tm_1', '100.0%', '3,050', '900', '1,800', '—', '—', '350', '—', '2', '3 (1 failed)', '—'],
      ['Unattributed', '0.0%', '0', '—', '—', '—', '—', '—', '—', '1', '—', '—'],
    ]);
    expect(el.querySelector('void-stat[label="Cost"]')!.getAttribute('value')).toBe('$1.50 + €2.00');
    expect(text()).toContain('Stale · updated 10 h ago');
    expect(el.querySelector('[data-kind="connection"]')).toBeNull();
    expect(el.querySelectorAll('tbody a')).toHaveLength(1);
  });

  it('says how old the usage is once, in the page head, and only names failures where there are some', async () => {
    const head = () => el.querySelector('.depot-connection')!;
    const times = (words: RegExp) => text().match(words)?.length ?? 0;
    await open('/forts/home/quotas/usage', () => report());
    expect(head().textContent!.trim()).toBe('Stale · updated 10 h ago');
    expect(head().hasAttribute('data-stale')).toBe(true);
    expect(times(/updated/gi)).toBe(1);
    expect(text()).toContain('Recent usage may be missing.');

    const row = (id: string, failed: string) => ({ key: { flow_team_id: id }, metrics: { total: '10', turn_count: '5', error_turn_count: failed, costs: [] } });
    await open('/forts/home/quotas/usage', () =>
      report({
        rows: [row('a', '2'), row('b', '0')],
        totals: { total: '20', turn_count: '10', error_turn_count: '2', costs: [] },
        last_successful_ingest_at: '2026-12-27T11:59:00Z',
        freshness: 'USAGE_FRESHNESS_FRESH',
      }),
    );
    expect(head().textContent).toContain('Updated ');
    expect(head().hasAttribute('data-stale')).toBe(false);
    expect(times(/updated/gi)).toBe(1);
    expect(text()).not.toMatch(/Fresh|Stale/);
    expect(el.querySelector('void-stat[label="Turns"]')!.getAttribute('description')).toBe('2 failed');
    expect([...el.querySelectorAll('tbody tr')].map((tr) => tr.children[5]!.textContent!.trim())).toEqual(['5 (2 failed)', '5']);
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
    await choose('Refresh');
    expect(asked().searchParams.get('end')).not.toBe(first.searchParams.get('end'));
  });

  it('never shows the rows of one report under another', async () => {
    let up = true;
    await open('/forts/home/quotas/usage', () => (up ? report() : [503, { ok: false, error: 'the database does not answer' }]));
    up = false;
    el.querySelector<HTMLElement>('tbody a')!.click();
    await settle();
    expect(el.querySelector('table')).toBeNull();
    expect(text()).toContain('No quota data is loaded yet.');
  });

  const usd = (dollars: number) => ({ micros: String(dollars * 1e6), currency: 'USD' });
  const eur = (euros: number) => ({ micros: String(euros * 1e6), currency: 'EUR' });
  const teamRow = (id: string, total: number | undefined, ...list: object[]) => ({
    key: { flow_team_id: id },
    metrics: { ...(total === undefined ? {} : { total: String(total) }), costs: list },
  });

  it('shows per-row usage share progress bars in usage reports', async () => {
    const shares = () =>
      [...el.querySelectorAll('tbody tr')].map((tr) => [tr.children[1]!.textContent!.trim(), tr.querySelector('void-progress')?.getAttribute('aria-label')]);
    // By cost where all of it is in one currency, whatever the tokens say.
    const byCost = [teamRow('a', 100, usd(30)), teamRow('b', 800, usd(10)), teamRow('c', 100)];
    await open('/forts/home/quotas/usage', () => report({ rows: byCost, totals: { total: '1000', costs: [usd(40)] } }));
    const expected = [
      ['75.0%', 'a: 75.0% of total'],
      ['25.0%', 'b: 25.0% of total'],
      ['—', undefined],
    ];
    expect(headers()[1]).toBe('Share');
    expect(shares()).toEqual(expected);
    expect(Number(el.querySelector('tbody void-progress')!.getAttribute('value'))).toBe(75);
    // In the theme's own colour, not that of a status.
    expect(el.querySelector('tbody void-progress')!.getAttribute('color') ?? 'default').toBe('default');
    await choose('Show token details');
    expect(shares()).toEqual(expected);

    // By tokens where costs are in two currencies, or not reported.
    for (const list of [[usd(40), eur(5)], []]) {
      await open('/forts/home/quotas/usage', () =>
        report({ rows: [teamRow('a', 100, ...list), teamRow('b', 900), teamRow('c', undefined)], totals: { total: '1000', costs: list } }),
      );
      expect(shares()).toEqual([
        ['90.0%', 'b: 90.0% of total'],
        ['10.0%', 'a: 10.0% of total'],
        ['—', undefined],
      ]);
    }

    // Nothing used has no shares.
    await open('/forts/home/quotas/usage', () => report({ rows: [teamRow('a', 0)], totals: { total: '0', costs: [] } }));
    expect(shares()).toEqual([['—', undefined]]);

    // The most rows the service puts on one page.
    const many = Array.from({ length: 500 }, (_, i) => teamRow(`t${i}`, 5));
    await open('/forts/home/quotas/usage', () => report({ rows: many, totals: { total: '2500', costs: [] } }));
    expect(el.querySelectorAll('tbody void-progress')).toHaveLength(500);
  });

  it('sorts usage report columns numerically with exact sort values', async () => {
    const row = (id: string, metrics: object) => ({ key: { flow_team_id: id }, metrics });
    const rows = [
      row('small', { total: '9800', input: '5', reasoning: '7', turn_count: '12', error_turn_count: '3', response_count: '3', costs: [usd(12.5)] }),
      row('none', { costs: [] }),
      row('large', { total: '995800', input: '1200', turn_count: '9', response_count: '20', costs: [usd(353.64)] }),
      row('mid', { total: '1300000', input: '80', reasoning: '30', turn_count: '100', response_count: '1', costs: [usd(100)] }),
      row('mixed', { total: '40', input: '0', costs: [usd(1), eur(2)] }),
    ];
    const answer = (url: string) =>
      url.includes('page_token')
        ? report({ rows: [rows[0], rows[2]], totals: { total: '1005600', costs: [usd(1016.2)] } })
        : report({ rows, totals: { total: '2305640', costs: [usd(1016.2)] }, next_page_token: 'two' });
    await open('/forts/home/quotas/usage', answer);

    const th = (name: string) => [...el.querySelectorAll<HTMLElement>('thead th')].find((h) => h.textContent!.trim() === name)!;
    const cell = (id: string, name: string) =>
      [...el.querySelectorAll('tbody tr')].find((tr) => tr.children[0]!.textContent!.trim() === id)!.children[headers().indexOf(name)]!;
    const shown = (id: string, name: string) => [cell(id, name).textContent!.trim(), cell(id, name).getAttribute('data-sort-value')];
    const order = () => [...el.querySelectorAll('tbody tr')].map((tr) => tr.children[0]!.textContent!.trim());
    const sorted = () => [...el.querySelectorAll('thead th')].filter((h) => h.getAttribute('aria-sort') !== 'none').map((h) => [h.textContent!.trim(), h.getAttribute('aria-sort')]);
    const sortBy = async (name: string) => {
      th(name).querySelector('button')!.click();
      await settle();
    };
    const press = async (name: string) => {
      [...el.querySelectorAll<HTMLElement>('void-button')].find((b) => b.textContent!.trim() === name)!.click();
      await settle();
    };
    const byShare = ['large', 'mid', 'small', 'mixed', 'none'];

    // Largest share first, whatever order the service answers in.
    expect(sorted()).toEqual([['Share', 'descending']]);
    expect(order()).toEqual(byShare);

    // The shortened figures carry all of their digits.
    expect(shown('large', 'Total')).toEqual(['995.8K', '995800']);
    expect(shown('mid', 'Total')).toEqual(['1.3M', '1300000']);
    expect(shown('large', 'Cost')).toEqual(['$353.64', '353640000']);
    expect(shown('large', 'Share')).toEqual(['34.8%', String((353640000 / 1016200000) * 100)]);
    expect(shown('small', 'Turns')).toEqual(['12 (3 failed)', '12']);
    expect(shown('mixed', 'Input')).toEqual(['0', '0']);
    expect(shown('mixed', 'Cost')).toEqual(['$1.00 + €2.00', '']);
    for (const name of headers().slice(1)) expect(shown('none', name)).toEqual(['—', '']);

    // By number, not by text, with what isn't known last in both directions.
    await sortBy('Total');
    expect(sorted()).toEqual([['Total', 'ascending']]);
    expect(order()).toEqual(['mixed', 'small', 'large', 'mid', 'none']);
    await sortBy('Total');
    expect(order()).toEqual(['mid', 'large', 'small', 'mixed', 'none']);
    await sortBy('Total');
    expect(sorted()).toEqual([]);
    expect(order()).toEqual(['small', 'none', 'large', 'mid', 'mixed']);
    await sortBy('Turns');
    expect(order().slice(0, 3)).toEqual(['large', 'small', 'mid']);
    await sortBy('Cost');
    expect(order()).toEqual(['small', 'mid', 'large', 'none', 'mixed']);
    await sortBy('Team');
    expect(order()).toEqual(['large', 'mid', 'mixed', 'none', 'small']);

    // The token details come and go under the rows as they are sorted.
    await choose('Show token details');
    expect(order()).toEqual(['large', 'mid', 'mixed', 'none', 'small']);
    expect(th('Team').getAttribute('data-sort')).toBe('');
    for (const name of headers().slice(1)) expect([name, th(name).getAttribute('data-sort')]).toEqual([name, 'number']);
    expect(shown('mid', 'Reasoning')).toEqual(['30', '30']);
    expect(shown('large', 'Responses')).toEqual(['20', '20']);
    await sortBy('Reasoning');
    await sortBy('Reasoning');
    expect(order().slice(0, 2)).toEqual(['mid', 'small']);
    await choose('Hide token details');
    expect(sorted()).toEqual([['Share', 'descending']]);
    expect(order()).toEqual(byShare);
    expect(headers()).toEqual(['Team', 'Share', 'Total', 'Input', 'Output', 'Turns', 'Cost']);
    expect([...el.querySelectorAll('tbody tr')].every((tr) => tr.children.length === 7)).toBe(true);

    // The order chosen stays for other pages, a refresh, and another grouping.
    await sortBy('Total');
    await press('Next');
    expect(sorted()).toEqual([['Total', 'ascending']]);
    expect(order()).toEqual(['small', 'large']);
    await press('Previous');
    expect(order()).toEqual(['mixed', 'small', 'large', 'mid', 'none']);
    await choose('Refresh');
    expect(order()).toEqual(['mixed', 'small', 'large', 'mid', 'none']);
    const by = [...el.querySelectorAll('select')].find((s) => s.querySelector('option[value="model"]'))!;
    by.value = 'model';
    by.dispatchEvent(new Event('change', { bubbles: true }));
    await settle();
    expect(headers()[0]).toBe('Model');
    expect(sorted()).toEqual([['Total', 'ascending']]);
    expect(order()).toHaveLength(5);
  });

  it('shows read-only monthly reference target progress when configured and keeps toolbar within four controls', async () => {
    const line = () => el.querySelector('.depot-target');
    const readout = () => line()!.textContent!.replace(/\s+/g, ' ').trim();
    const dialog = () => el.querySelector('void-dialog')!;
    const button = (label: string) => [...dialog().querySelectorAll<HTMLElement>('void-button')].find((b) => b.textContent!.trim() === label)!;
    const enter = async (value: number | null) => {
      dialog().querySelector('void-number-input')!.dispatchEvent(new CustomEvent('void-input', { detail: { value } }));
      await settle();
    };
    const press = async (label: string) => {
      button(label).click();
      await settle();
      expect(dialog().hasAttribute('open')).toBe(false);
    };
    const isMonth = (url: string) => url.includes('page_size=1&') || url.endsWith('page_size=1');
    let spent: object[] = [usd(500)];
    const answer = (url: string) => report({ totals: { total: '3050', costs: isMonth(url) ? spent : [usd(120)] } });
    await open('/forts/home/quotas/usage?range=7d&by=model&agent_id=agt_1', answer);
    expect(line()).toBeNull();
    expect(fetched).toHaveBeenCalledTimes(1);

    await choose('Set reference target');
    expect(dialog().hasAttribute('open')).toBe(true);
    expect(dialog().querySelector('void-dialog-title')!.textContent).toBe('Monthly reference target');
    expect(dialog().querySelector('void-field')!.getAttribute('label')).toBe('Monthly amount (USD)');
    expect(dialog().querySelector('void-field-helper')!.textContent).toBe('Read-only display target. Does not limit usage.');
    expect(button('Clear').hasAttribute('disabled')).toBe(true);
    for (const none of [null, 0, -5]) {
      await enter(none);
      expect(button('Save').hasAttribute('disabled')).toBe(true);
    }
    await enter(2000);
    await press('Save');

    // The month's own total, not that of the report's range and filters.
    expect(readout()).toBe('Monthly target$500.00 of $2,000.00 (25.0%)');
    // A card of its own before the report's totals, where what is spent stands out.
    expect(line()!.localName).toBe('void-card');
    expect(line()!.nextElementSibling!.className).toBe('depot-stats');
    // Its label is in the body with the bar: a header would draw a line under it.
    expect(line()!.querySelector('void-card-header')).toBeNull();
    expect(line()!.querySelector('void-card-body > h2')!.textContent).toBe('Monthly target');
    // The theme keeps a <p> to the width of running text, away from the end of the bar.
    expect(line()!.querySelector('.depot-target-figures')!.localName).toBe('div');
    expect(line()!.querySelector('strong')!.textContent).toBe('$500.00');
    expect(line()!.querySelector('void-progress')!.getAttribute('aria-label')).toBe('Monthly target: $500.00 of $2,000.00 (25.0%)');
    expect(line()!.querySelector('void-progress')!.getAttribute('value')).toBe('25');
    expect(Object.fromEntries(asked().searchParams)).toEqual({
      start: '2026-12-01T00:00:00.000Z',
      end: expect.stringMatching(/^2026-12-27T12:00/),
      group_by: 'USAGE_GROUP_BY_PROVIDER',
      page_size: '1',
    });
    // The service keeps it, and no report is asked for by it.
    expect(saves).toEqual([{ monthly_target_usd_micros: '2000000000' }]);
    for (const [url] of fetched.mock.calls) expect(url).toMatch(/\/v1\/reports\/usage\?/);
    expect(fetched.mock.calls.join()).not.toContain('2000');

    const toolbar = el.querySelector('.depot-toolbar')!;
    expect(toolbar.querySelectorAll('void-select, void-input, void-button')).toHaveLength(3);
    expect(line()!.querySelectorAll('a, button, input, void-button, void-input, void-select')).toHaveLength(0);

    // Over the target the bar is full, and Refresh asks for the month too.
    spent = [usd(3000)];
    await choose('Refresh');
    expect(readout()).toBe('Monthly target$3,000.00 of $2,000.00 (150.0%)');
    expect(line()!.querySelector('void-progress')!.getAttribute('value')).toBe('100');

    // It is there again next time. Costs that aren't known, or in other currencies, have no percentage.
    spent = [];
    await open('/forts/home/quotas/usage', answer);
    expect(readout()).toBe('Monthly target— of $2,000.00');
    expect(line()!.querySelector('void-progress')).toBeNull();
    spent = [usd(5), eur(2)];
    await choose('Refresh');
    expect(readout()).toBe('Monthly target$5.00 + €2.00 of $2,000.00');
    expect(line()!.querySelector('void-progress')).toBeNull();

    await choose('Set reference target');
    await enter(9);
    await press('Cancel');
    expect(preferences).toEqual({ monthly_target_usd_micros: '2000000000' });
    await choose('Set reference target');
    expect(dialog().querySelector('void-number-input')!.getAttribute('value')).toBe('2000');
    await press('Clear');
    expect(line()).toBeNull();
    expect(saves).toHaveLength(2);
    expect(preferences).toEqual({});
  });

  it('says why a target was not saved, and keeps the one that was', async () => {
    const dialog = () => el.querySelector('void-dialog')!;
    const alert = () => dialog().querySelector('void-alert')?.textContent!.trim();
    const button = (label: string) => [...dialog().querySelectorAll<HTMLElement>('void-button')].find((b) => b.textContent!.trim() === label)!;
    const save = async (value: number) => {
      dialog().querySelector('void-number-input')!.dispatchEvent(new CustomEvent('void-input', { detail: { value } }));
      await settle();
      button('Save').click();
      await settle();
    };
    preferences = { monthly_target_usd_micros: '12500000' };
    await open('/forts/home/quotas/usage', () => report({ totals: { costs: [usd(5)] } }));
    const shown = () => el.querySelector('.depot-target')!.textContent;
    expect(shown()).toContain('of $12.50');

    await choose('Set reference target');
    expect(alert()).toBeUndefined();
    onPreferences = () => [400, { ok: false, error: 'not that much' }];
    await save(99);
    expect(alert()).toBe('not that much');
    for (const gone of [
      () => [503, { ok: false, error: 'the database does not answer' }],
      () => {
        throw new TypeError('Failed to fetch');
      },
    ]) {
      onPreferences = gone;
      await save(99);
      expect(alert()).toBe('Could not save target.');
    }
    button('Clear').click();
    await settle();
    expect(alert()).toBe('Could not save target.');
    expect(dialog().hasAttribute('open')).toBe(true);
    expect(shown()).toContain('of $12.50');

    // One save at a time. Closing the dialog meanwhile leaves the next one alone.
    let answer!: (body: unknown) => void;
    onPreferences = (method) => (method === 'PUT' ? new Promise((resolve) => (answer = resolve)) : undefined);
    const before = saves.length;
    await save(20);
    expect(alert()).toBeUndefined();
    expect(button('Save').hasAttribute('disabled')).toBe(true);
    expect(button('Clear').hasAttribute('disabled')).toBe(true);
    await save(30);
    expect(saves).toHaveLength(before + 1);
    button('Cancel').click();
    await settle();
    await choose('Set reference target');
    answer({ preferences: { monthly_target_usd_micros: '20000000' } });
    await settle();
    expect(dialog().hasAttribute('open')).toBe(true);
    expect(shown()).toContain('of $20.00');

    // A later try works, and Refresh shows what another device set.
    onPreferences = undefined;
    await save(0.1 + 0.2);
    expect(dialog().hasAttribute('open')).toBe(false);
    expect(preferences).toEqual({ monthly_target_usd_micros: '300000' });
    preferences = { monthly_target_usd_micros: '7000000' };
    await choose('Refresh');
    expect(shown()).toContain('of $7.00');
  });

  it('says who can give the permission', async () => {
    await open('/forts/home/quotas/usage', () => [403, { ok: false, error: 'no permission to read reports' }]);
    expect(text()).toContain("You don't have permission to view usage reports. Ask an admin for reports:read or usage:read.");
    expect(text()).toContain('No permission');
  });
});

describe('the actions', () => {
  // A menu counts as one control: its items are not on the line. So does a void-* control with a native one in it.
  const CONTROLS = 'a, button, input, select, void-button, void-input, void-select';
  const controls = (line: Element) =>
    [...line.querySelectorAll(CONTROLS)].filter((c) => !c.closest('void-dropdown-menu-content') && !c.parentElement!.closest('void-button, void-input, void-select'));
  const lines = () => [...el.querySelectorAll('void-actions, void-nav-links, void-page-head, void-card-footer, void-section > *:not(void-card-grid, void-table)')];
  const menu = () => items().map((i) => i.textContent!.trim());

  it('enforces at most four controls per toolbar and action row', async () => {
    const check = () => {
      expect(el.querySelectorAll('.depot-toolbar')).toHaveLength(1);
      expect(trigger().closest('.depot-toolbar')).not.toBeNull();
      for (const line of lines()) expect(controls(line).length, line.outerHTML).toBeLessThanOrEqual(4);
    };
    await open('/forts/home/quotas/pools', () => pools(...Array.from({ length: 60 }, (_, i) => pool(`acc-${i}`))));
    check();
    expect(controls(el.querySelector('.depot-toolbar')!).map((c) => c.localName)).toEqual(['void-input', 'void-button']);
    expect(menu()).toEqual(['Refresh', 'Clear search']);
    await search('none');
    expect(text()).toContain('No matching pools');
    check();

    await open('/forts/home/quotas/usage', () => report({ next_page_token: 'two' }));
    check();
    expect(controls(el.querySelector('.depot-toolbar')!).map((c) => c.localName)).toEqual(['void-select', 'void-select', 'void-button']);
    expect(menu()).toEqual(['Refresh', 'Show token details', 'Set reference target', 'Reset filters']);
    // The one line stays one line on a phone.
    expect(css).toMatch(/\.depot \.depot-toolbar \{\s*flex-wrap: nowrap;/);
  });

  it.each([
    ['click', choose],
    ['keyboard', chooseByKey],
  ])('reaches all overflow menu actions via keyboard and click: %s', async (_, pick) => {
    await open('/forts/home/quotas/pools', () => pools(pool('a'), pool('b')));
    expect(item('Clear search').hasAttribute('disabled')).toBe(true);
    await pick('Refresh');
    expect(fetched).toHaveBeenCalledTimes(2);
    await search('b');
    expect(text()).toContain('1 of 2 pools');
    await pick('Clear search');
    expect(text()).toContain('2 of 2 pools');
    expect(el.querySelector<HTMLInputElement>('void-input input')!.value).toBe('');

    await open('/forts/home/quotas/usage', () => report());
    expect(item('Reset filters').hasAttribute('disabled')).toBe(true);
    const before = fetched.mock.calls.length;
    await pick('Refresh');
    expect(fetched).toHaveBeenCalledTimes(before + 1);
    await pick('Show token details');
    expect(headers()).toHaveLength(12);
    await pick('Hide token details');
    expect(headers()).toHaveLength(7);
    el.querySelector<HTMLElement>('tbody a')!.click();
    await settle();
    expect(asked().searchParams.get('flow_team_id')).toBe('tm_1');
    await pick('Reset filters');
    expect(asked().searchParams.has('flow_team_id')).toBe(false);
    expect(window.location.search).toBe('?range=7d&by=flow_team_id');
    expect(item('Reset filters').hasAttribute('disabled')).toBe(true);
  });

  it('defaults usage table to compact columns and toggles full breakdown', async () => {
    await open('/forts/home/quotas/usage', () => report());
    const compact = ['Team', 'Share', 'Total', 'Input', 'Output', 'Turns', 'Cost'];
    expect(headers()).toEqual(compact);
    expect([...el.querySelectorAll('tbody tr:first-child td')].map((td) => td.textContent!.trim())).toEqual(['tm_1', '100.0%', '3,050', '900', '350', '3 (1 failed)', '—']);
    await choose('Show token details');
    expect(headers()).toEqual(['Team', 'Share', 'Total', 'Input', 'Cached input', 'Cache write 5m', 'Cache write 1h', 'Output', 'Reasoning', 'Responses', 'Turns', 'Cost']);
    await choose('Hide token details');
    expect(headers()).toEqual(compact);
  });
});

describe('the head of the page', () => {
  it('has the connection of the view on screen, and real links to all views', async () => {
    let up = true;
    await open('/forts/home/quotas/pools', () => {
      if (!up) throw new TypeError('Failed to fetch');
      return pools(pool('a'));
    });
    const head = () => el.querySelector('void-page-head')!;
    expect(head().textContent).toContain('Updated ');
    expect(head().querySelector('void-status-dot')!.getAttribute('aria-label')).toBe('Connected');
    expect(text()).toContain('1 pool');
    expect(text()).not.toContain('1 of 1');
    up = false;
    const link = [...el.querySelectorAll<HTMLElement>('void-sidebar a')].find((a) => a.textContent!.trim() === 'Usage reports')!;
    expect(link.getAttribute('href')).toBe('/forts/home/quotas/usage?range=7d&by=flow_team_id');
    link.click();
    await settle();
    expect(link.getAttribute('aria-current')).toBe('page');
    expect(head().textContent).toContain('Disconnected');
  });

  it('says when no account has reported', async () => {
    await open('/forts/home/quotas/pools', () => pools());
    expect(text()).toContain('No pools yet');
    expect(text()).toContain('Accounts appear here after they report quota usage.');
  });
});
