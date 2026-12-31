// SPDX-License-Identifier: Apache-2.0
// Where in the UI the user is, as the address says it.
import { UsageGroupBy, type UsageReportKey } from '@workfort/proto';

/** What a report can be narrowed to: the filters of UsageReportRequest. */
export type Filter =
  | 'flow_team_id'
  | 'flow_project_id'
  | 'flow_instance_id'
  | 'flow_work_item_id'
  | 'flow_worker_run_id'
  | 'agent_id'
  | 'runtime'
  | 'provider'
  | 'account'
  | 'model';

export type Dimension = Filter | 'hour' | 'day';

export const DIMENSIONS: Record<Dimension, { label: string; by: UsageGroupBy }> = {
  flow_team_id: { label: 'Team', by: UsageGroupBy.FLOW_TEAM_ID },
  flow_project_id: { label: 'Project', by: UsageGroupBy.FLOW_PROJECT_ID },
  flow_instance_id: { label: 'Board', by: UsageGroupBy.FLOW_INSTANCE_ID },
  flow_work_item_id: { label: 'Work item', by: UsageGroupBy.FLOW_WORK_ITEM_ID },
  agent_id: { label: 'Agent', by: UsageGroupBy.AGENT_ID },
  flow_worker_run_id: { label: 'Run', by: UsageGroupBy.FLOW_WORKER_RUN_ID },
  runtime: { label: 'Runtime', by: UsageGroupBy.RUNTIME },
  provider: { label: 'Provider', by: UsageGroupBy.PROVIDER },
  account: { label: 'Account', by: UsageGroupBy.ACCOUNT },
  model: { label: 'Model', by: UsageGroupBy.MODEL },
  day: { label: 'Day (UTC)', by: UsageGroupBy.DAY },
  hour: { label: 'Hour (UTC)', by: UsageGroupBy.HOUR },
};

export const ALL_DIMENSIONS = Object.keys(DIMENSIONS) as Dimension[];

/** The way down from everything to one run's models. */
const DOWN: Dimension[] = ['flow_team_id', 'flow_project_id', 'flow_instance_id', 'agent_id', 'flow_worker_run_id', 'account', 'model', 'day'];

const HOUR = 3_600_000;
const DAY = 24 * HOUR;

export const RANGES = { '24h': DAY, '7d': 7 * DAY, '30d': 30 * DAY } as const;
export type Range = keyof typeof RANGES;

/** One step down. An account is only known by its provider too. */
export interface Step {
  filter: Filter;
  value: string;
  provider?: string;
}

export interface Report {
  /** A range that ends now, or the start of one day in UTC. */
  range: Range | { day: string };
  by: Dimension;
  steps: Step[];
}

/** One plan; without an account, the view chooses one. */
export interface PlanPlace {
  view: 'plan';
  provider?: string;
  account?: string;
}

export type Place = PlanPlace | { view: 'pools' } | { view: 'usage'; report: Report };

export const START: Report = { range: '7d', by: 'flow_team_id', steps: [] };

interface Account {
  provider: string;
  account: string;
}

export const planOf = ({ provider, account }: Account): Place => ({ view: 'plan', provider, account });

export const usageOf = ({ provider, account }: Account): Place => ({
  view: 'usage',
  report: { ...START, steps: [{ filter: 'account', value: account, provider }] },
});

const isDimension = (s: string | null): s is Dimension => s !== null && Object.hasOwn(DIMENSIONS, s);
const isRange = (s: string | null): s is Range => s !== null && Object.hasOwn(RANGES, s);

/** Reads an address, with or without the fort that Scope puts before it. */
export function parsePlace(route: string | undefined): Place {
  const url = new URL(route ?? '/quotas', 'http://ui');
  const q = url.searchParams;
  if (/\/quotas\/pools\/?$/.test(url.pathname)) return { view: 'pools' };
  if (!/\/quotas\/usage\/?$/.test(url.pathname)) {
    const [provider, account] = [q.get('provider'), q.get('account')];
    return provider && account ? { view: 'plan', provider, account } : { view: 'plan' };
  }
  const steps: Step[] = [];
  for (const [name, value] of q) {
    if (!value || !isDimension(name) || name === 'day' || name === 'hour') continue;
    if (steps.some((s) => s.filter === name || (s.filter === 'account' && name === 'provider'))) continue;
    if (name !== 'account') {
      steps.push({ filter: name, value });
      continue;
    }
    const provider = q.get('provider');
    if (!provider) continue; // the service refuses an account without one
    const at = steps.findIndex((s) => s.filter === 'provider');
    if (at >= 0) steps.splice(at, 1);
    steps.push({ filter: name, value, provider });
  }
  const by = q.get('by');
  const range = q.get('range');
  const day = q.get('day');
  return {
    view: 'usage',
    report: {
      range: day && /^\d{4}-\d\d-\d\d$/.test(day) && !Number.isNaN(Date.parse(day)) ? { day } : isRange(range) ? range : START.range,
      by: isDimension(by) ? by : START.by,
      steps,
    },
  };
}

function putSteps(q: URLSearchParams, steps: Step[]) {
  for (const s of steps) {
    if (s.provider) q.set('provider', s.provider);
    q.set(s.filter, s.value);
  }
}

export function placeHref(fort: string | undefined, place: Place): string {
  const base = `${fort ? `/forts/${encodeURIComponent(fort)}` : ''}/quotas`;
  if (place.view === 'pools') return `${base}/pools`;
  if (place.view === 'plan') {
    const { provider, account } = place;
    return provider && account ? `${base}?${new URLSearchParams({ provider, account })}` : base;
  }
  const { range, by, steps } = place.report;
  const q = new URLSearchParams(typeof range === 'string' ? { range, by } : { day: range.day, by });
  putSteps(q, steps);
  return `${base}/usage?${q}`;
}

/** The query of a report's page, at a moment that all its pages share. */
export function reportQuery(r: Report, now: number, pageSize: number, pageToken: string): URLSearchParams {
  const [start, end] =
    typeof r.range === 'string' ? [now - RANGES[r.range], now] : [Date.parse(r.range.day), Date.parse(r.range.day) + DAY];
  const q = new URLSearchParams({
    start: new Date(start).toISOString(),
    end: new Date(end).toISOString(),
    group_by: `USAGE_GROUP_BY_${UsageGroupBy[DIMENSIONS[r.by].by]}`,
    page_size: String(pageSize),
  });
  putSteps(q, r.steps);
  if (pageToken) q.set('page_token', pageToken);
  return q;
}

/** The report behind a row; undefined where there is nothing further down. */
export function drill(r: Report, key: UsageReportKey | undefined): Report | undefined {
  const v = key?.value;
  if (!v || v.case === undefined || v.case === 'unattributed' || v.case === 'hourStart') return undefined;
  if (v.case === 'dayStart') {
    return { ...r, range: { day: new Date(Number(v.value.seconds) * 1000).toISOString().slice(0, 10) }, by: 'hour' };
  }
  const step: Step =
    v.case === 'account'
      ? { filter: 'account', value: v.value.account, provider: v.value.provider }
      : { filter: r.by as Filter, value: v.value };
  // An account names its provider, so it takes the place of that step.
  const steps = [...r.steps.filter((s) => s.filter !== step.filter && !(step.provider && s.filter === 'provider')), step];
  return { ...r, steps, by: below(r, steps) };
}

/** What to look at next: the first level under the present one that isn't chosen yet. */
function below(r: Report, steps: Step[]): Dimension {
  const taken = new Set<Dimension>(steps.map((s) => s.filter));
  const from = r.by === 'flow_work_item_id' ? DOWN.indexOf('agent_id') : r.by === 'runtime' || r.by === 'provider' ? DOWN.indexOf('account') : DOWN.indexOf(r.by) + 1;
  return DOWN.slice(from).find((d) => !taken.has(d)) ?? 'day';
}

/** The report with only its first n steps, by the level of the one after. */
export function upTo(r: Report, n: number): Report {
  return n >= r.steps.length ? r : { ...r, steps: r.steps.slice(0, n), by: r.steps[n]!.filter };
}
