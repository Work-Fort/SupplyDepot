// SPDX-License-Identifier: Apache-2.0
import { UsageFreshness, type UsageMetrics, type UsageReportKey, type UsageReportResponse, type UsageReportRow } from '@workfort/proto';
import { createMemo, createSignal, For, Show, useContext } from 'solid-js';
import type { Client } from './client';
import { costs, count, exact, percent, span, UNKNOWN } from './format';
import { Link, NavContext } from './nav';
import { createQuery, type Query } from './query';
import { ALL_DIMENSIONS, DIMENSIONS, drill, RANGES, reportQuery, START, upTo, type Dimension, type Range, type Report } from './route';
import { Refusal, Unreachable } from './status';
import { createTarget, monthQuery, monthStart, Target, TargetDialog } from './target';
import { Toolbar } from './toolbar';

const PAGE = 50;

interface Column {
  name: string;
  /** Shown without the token details too. */
  compact?: boolean;
  text: (m: UsageMetrics) => string;
  title?: (m: UsageMetrics) => string | undefined;
  /** What the column sorts by, as `text` is shortened. Undefined sorts last. */
  value: (m: UsageMetrics) => bigint | undefined;
}

const tokens = (name: string, of: (m: UsageMetrics) => bigint | undefined, compact = false): Column => ({
  name,
  compact,
  text: (m) => count(of(m)),
  title: (m) => exact(of(m)),
  value: of,
});

const COLUMNS: Column[] = [
  tokens('Total', (m) => m.total, true),
  tokens('Input', (m) => m.input, true),
  tokens('Cached input', (m) => m.cachedInput),
  tokens('Cache write 5m', (m) => m.cacheWrite5m),
  tokens('Cache write 1h', (m) => m.cacheWrite1h),
  tokens('Output', (m) => m.output, true),
  tokens('Reasoning', (m) => m.reasoning),
  { name: 'Responses', text: (m) => count(m.responseCount), value: (m) => m.responseCount },
  {
    name: 'Turns',
    compact: true,
    text: (m) => count(m.turnCount) + (m.errorTurnCount ? ` (${count(m.errorTurnCount)} failed)` : ''),
    value: (m) => m.turnCount,
  },
  {
    name: 'Cost',
    compact: true,
    text: (m) => costs(m.costs),
    // Amounts in several currencies have no one value.
    value: (m) => (m.costs.length === 1 ? (m.costs[0]!.micros ?? 0n) : undefined),
  },
];
const COMPACT = COLUMNS.filter((c) => c.compact);

/** The `data-key` of the sorted column and its direction, or undefined for the service's own order. */
type Sort = { column: string; direction: 'ascending' | 'descending' } | undefined;
const GROUP = 'group';
const SHARE = 'share';
const LARGEST: Sort = { column: SHARE, direction: 'descending' };

export function Usage(props: { client: Client; report: Report; onQuery: (query: Query) => void }) {
  const nav = useContext(NavContext);
  const go = (report: Report) => nav.go({ view: 'usage', report });
  const id = createMemo(() => JSON.stringify(props.report));
  // The tokens of the pages up to the present one. They are only good for the
  // report and the moment that they came with.
  const [pages, setPages] = createSignal({ of: '', now: 0, tokens: [''] }, { ownedWrite: true });
  const page = createMemo(() => {
    const p = pages();
    return p.of === id() ? p : { of: id(), now: Date.now(), tokens: [''] };
  });
  const { answer, reload } = createQuery(
    () => reportQuery(props.report, page().now, PAGE, page().tokens.at(-1)!).toString(),
    (query, signal) => props.client.usage(new URLSearchParams(query), signal),
  );
  props.onQuery({ answer, stale: () => staleness(answer().data) });
  const [details, setDetails] = createSignal(false);
  // Kept here, as the table goes away while another page or report loads.
  const [sort, setSort] = createSignal<Sort>(LARGEST);
  const turn = (tokens: string[]) => setPages({ ...page(), tokens });
  // A range that ends now moves on, unless the service has to be asked the same again.
  const refresh = () => {
    if (answer().error) reload();
    else setPages({ of: id(), now: Date.now(), tokens: [''] });
    month.reload();
    reloadTarget();
  };
  // The target is of a calendar month, so it has a total of its own: the report's is of any range and filters.
  const { target, save: saveTarget, reload: reloadTarget } = createTarget(props.client);
  const [asksTarget, setAsksTarget] = createSignal(false);
  const month = createQuery(
    () => (target() === undefined ? undefined : monthStart(page().now)),
    (start, signal) => props.client.usage(monthQuery(start, Date.now()), signal),
  );

  return (
    <void-section class="depot-view" role="region" aria-label="Usage reports">
      <Toolbar
        actions={[
          { id: 'refresh', label: 'Refresh', run: refresh },
          { id: 'details', label: details() ? 'Hide token details' : 'Show token details', run: () => setDetails(!details()) },
          { id: 'target', label: 'Set reference target', run: () => setAsksTarget(true) },
          { id: 'reset', label: 'Reset filters', run: () => go(START), disabled: id() === JSON.stringify(START) },
        ]}
      >
        <void-select size="sm" aria-label="Time range">
          <select onChange={(e: Event) => go({ ...props.report, range: (e.currentTarget as HTMLSelectElement).value as Range })}>
            <Show when={typeof props.report.range !== 'string' && props.report.range}>
              {(range) => (
                <option value="" selected>
                  {range().day} (UTC)
                </option>
              )}
            </Show>
            <For each={Object.keys(RANGES) as Range[]}>
              {(range) => (
                <option value={range} selected={props.report.range === range}>
                  {{ '24h': 'Last 24 hours', '7d': 'Last 7 days', '30d': 'Last 30 days' }[range]}
                </option>
              )}
            </For>
          </select>
        </void-select>
        <void-select size="sm" aria-label="Group by">
          <select onChange={(e: Event) => go({ ...props.report, by: (e.currentTarget as HTMLSelectElement).value as Dimension })}>
            <For each={ALL_DIMENSIONS}>
              {(d) => (
                <option value={d} selected={props.report.by === d}>
                  By {DIMENSIONS[d].label.replace(/^\w/, (c) => c.toLowerCase())}
                </option>
              )}
            </For>
          </select>
        </void-select>
      </Toolbar>
      <TargetDialog open={asksTarget()} target={target()} onSet={saveTarget} onClose={() => setAsksTarget(false)} />
      <void-breadcrumbs aria-label="Selected usage">
        <void-breadcrumbs-list>
          <void-breadcrumbs-item aria-current={props.report.steps.length === 0 ? 'page' : undefined}>
            <Show when={props.report.steps.length > 0} fallback="All usage">
              <Link to={{ view: 'usage', report: upTo(props.report, 0) }}>All usage</Link>
            </Show>
          </void-breadcrumbs-item>
          <For each={props.report.steps}>
            {(step, i) => {
              const text = `${DIMENSIONS[step.filter].label} ${step.provider ? `${step.provider} / ` : ''}${step.value}`;
              return (
                <void-breadcrumbs-item aria-current={i() === props.report.steps.length - 1 ? 'page' : undefined}>
                  <Show when={i() < props.report.steps.length - 1} fallback={text}>
                    <Link to={{ view: 'usage', report: upTo(props.report, i() + 1) }}>{text}</Link>
                  </Show>
                </void-breadcrumbs-item>
              );
            }}
          </For>
        </void-breadcrumbs-list>
      </void-breadcrumbs>
      <Unreachable answer={answer()} />
      <Refusal answer={answer()} forbidden="You don't have permission to view usage reports. Ask an admin for reports:read or usage:read." />
      <Show when={!answer().data && answer().loading && !answer().error}>
        <void-skeleton shape="rectangular" class="depot-skeleton" aria-busy="true" />
      </Show>
      <Show when={answer().data}>
        {(data) => (
          <>
            <Freshness data={data()} />
            <Show when={target() !== undefined}>
              <Target target={target()!} spent={month.answer().data?.totals?.costs ?? []} />
            </Show>
            <Totals metrics={data().totals} />
            <Show when={data().rows.length > 0} fallback={
              <void-empty bordered>
                <h3>No matching usage</h3>
                <p>No visible usage was recorded for this selection.</p>
              </void-empty>
            }>
              <Rows report={props.report} data={data()} columns={details() ? COLUMNS : COMPACT} sort={sort()} onSort={setSort} />
            </Show>
            <Show when={page().tokens.length > 1 || data().nextPageToken}>
              <nav aria-label="Pages">
                <void-actions justify="center">
                  <void-button size="sm" disabled={page().tokens.length === 1 || answer().loading} onClick={() => turn(page().tokens.slice(0, -1))}>
                    Previous
                  </void-button>
                  <span class="depot-muted">Page {page().tokens.length}</span>
                  <void-button size="sm" disabled={!data().nextPageToken || answer().loading} onClick={() => turn([...page().tokens, data().nextPageToken])}>
                    Next
                  </void-button>
                </void-actions>
              </nav>
            </Show>
          </>
        )}
      </Show>
    </void-section>
  );
}

const ms = (t: { seconds: bigint } | undefined) => (t ? Number(t.seconds) * 1000 : 0);

/** How old the usage is, when the machines have stopped sending it. It says nothing of the connection. */
function staleness(data: UsageReportResponse | undefined): string | undefined {
  const last = ms(data?.lastSuccessfulIngestAt);
  if (!data || last === 0 || data.freshness === UsageFreshness.FRESH) return undefined;
  return `Stale · updated ${span(ms(data.generatedAt) - last)} ago`;
}

/** What is wrong with the age of the usage; nothing while it is fresh. The age itself is in the page's head. */
function Freshness(props: { data: UsageReportResponse }) {
  return (
    <>
      <Show when={ms(props.data.lastSuccessfulIngestAt) === 0}>
        <void-cluster>
          <void-badge size="sm" variant="outline">
            Freshness unknown
          </void-badge>
        </void-cluster>
      </Show>
      <Show when={staleness(props.data) !== undefined && props.data.freshness === UsageFreshness.STALE}>
        <p class="depot-muted">Recent usage may be missing.</p>
      </Show>
    </>
  );
}

function Totals(props: { metrics: UsageMetrics | undefined }) {
  const m = () => props.metrics;
  return (
    <div class="depot-stats">
      <void-stat label="Tokens" value={count(m()?.total)} title={exact(m()?.total)} />
      <void-stat label="Responses" value={count(m()?.responseCount)} />
      <void-stat label="Turns" value={count(m()?.turnCount)} description={m()?.errorTurnCount ? `${count(m()!.errorTurnCount)} failed` : ''} />
      <void-stat label="Cost" value={costs(m()?.costs ?? [])} />
    </div>
  );
}

/**
 * A row's percentage of the report's total: of its cost where that is in one
 * currency, otherwise of its tokens. Undefined when either isn't known.
 */
function shareOf(row: UsageMetrics | undefined, totals: UsageMetrics | undefined): number | undefined {
  const cost = totals?.costs.length === 1 ? totals.costs[0]! : undefined;
  const [part, whole] = cost?.micros
    ? [row?.costs.find((c) => c.currency === cost.currency)?.micros, cost.micros]
    : [row?.total, totals?.total];
  return part === undefined || !whole ? undefined : (Number(part) / Number(whole)) * 100;
}

function Rows(props: { report: Report; data: UsageReportResponse; columns: Column[]; sort: Sort; onSort: (sort: Sort) => void }) {
  const by = () => DIMENSIONS[props.report.by];
  // A column that went away with the token details can't be sorted by.
  const sort = () => {
    const column = props.sort?.column;
    return column === undefined || column === GROUP || column === SHARE || props.columns.some((c) => c.name === column) ? props.sort : LARGEST;
  };
  const listen = (el: HTMLElement) =>
    el.addEventListener('void-sort', (e) => {
      const { column, direction } = (e as CustomEvent<{ column: string; direction: 'ascending' | 'descending' | 'none' }>).detail;
      props.onSort(direction === 'none' ? undefined : { column, direction });
    });
  return (
    <>
      <void-table
        hoverable
        compact
        scrollable
        sticky-column
        sort={sort()?.column}
        sort-direction={sort()?.direction}
        aria-label={`Usage by ${by().label}`}
        ref={listen}
      >
        <table>
          <thead>
            <tr>
              <th data-key={GROUP} data-sort>
                {/* The table moves what is in here into a button, so the text that changes needs an element of its own. */}
                <span>{by().label}</span>
              </th>
              <th class="depot-share-head" data-key={SHARE} data-sort="number">
                Share
              </th>
              <For each={props.columns}>
                {(c) => (
                  <th data-align="end" data-key={c.name} data-sort="number">
                    {c.name}
                  </th>
                )}
              </For>
            </tr>
          </thead>
          {/* The table reorders the rows, so new ones get a new body rather than the places of the old. */}
          <Show when={props.data} keyed>
            {(data) => (
              <tbody>
                <For each={data.rows}>{(row) => <Row report={props.report} row={row} totals={data.totals} columns={props.columns} />}</For>
              </tbody>
            )}
          </Show>
        </table>
      </void-table>
      <p class="depot-muted">{UNKNOWN} means not reported, not 0.</p>
    </>
  );
}

function name(key: UsageReportKey | undefined): string {
  const v = key?.value;
  switch (v?.case) {
    case undefined:
    case 'unattributed':
      return 'Unattributed';
    case 'account':
      return `${v.value.provider} / ${v.value.account}`;
    case 'hourStart':
      return `${new Date(ms(v.value)).toISOString().slice(0, 16).replace('T', ' ')}`;
    case 'dayStart':
      return new Date(ms(v.value)).toISOString().slice(0, 10);
    default:
      return v!.value;
  }
}

function Row(props: { report: Report; row: UsageReportRow; totals: UsageMetrics | undefined; columns: Column[] }) {
  const metrics = () => props.row.metrics;
  const share = () => shareOf(metrics(), props.totals);
  const next = () => drill(props.report, props.row.key);
  return (
    <tr>
      <td>
        <Show when={next()} fallback={name(props.row.key)}>
          {(report) => <Link to={{ view: 'usage', report: report() }}>{name(props.row.key)}</Link>}
        </Show>
      </td>
      <td data-sort-value={String(share() ?? '')}>
        <Show when={share() !== undefined} fallback={UNKNOWN}>
          <div class="depot-row-share">
            <void-progress value={share()} aria-label={`${name(props.row.key)}: ${percent(share()!)} of total`} />
            <span class="depot-figure">{percent(share()!)}</span>
          </div>
        </Show>
      </td>
      <For each={props.columns}>
        {(c) => (
          <td data-align="end" data-sort-value={String((metrics() && c.value(metrics()!)) ?? '')} title={metrics() && c.title?.(metrics()!)}>
            {metrics() ? c.text(metrics()!) : UNKNOWN}
          </td>
        )}
      </For>
    </tr>
  );
}
