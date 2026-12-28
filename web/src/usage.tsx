// SPDX-License-Identifier: Apache-2.0
import { UsageFreshness, type UsageMetrics, type UsageReportKey, type UsageReportResponse, type UsageReportRow } from '@workfort/proto';
import { createMemo, createSignal, For, Show, useContext } from 'solid-js';
import type { Client } from './client';
import { costs, count, exact, moment, span, UNKNOWN } from './format';
import { Link, NavContext } from './nav';
import { createQuery } from './query';
import { ALL_DIMENSIONS, DIMENSIONS, drill, RANGES, reportQuery, upTo, type Dimension, type Range, type Report } from './route';
import { Connection, Refusal } from './status';

const PAGE = 50;

const COLUMNS: { name: string; of: (m: UsageMetrics) => bigint | undefined; hint?: string }[] = [
  { name: 'Total', of: (m) => m.total },
  { name: 'Input', of: (m) => m.input, hint: 'Not read from or written to a cache' },
  { name: 'Cached input', of: (m) => m.cachedInput },
  { name: 'Cache write 5 min', of: (m) => m.cacheWrite5m },
  { name: 'Cache write 1 h', of: (m) => m.cacheWrite1h },
  { name: 'Output', of: (m) => m.output, hint: 'Includes reasoning' },
  { name: 'Reasoning', of: (m) => m.reasoning, hint: 'Part of the output' },
];

export function Usage(props: { client: Client; report: Report }) {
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
  const turn = (tokens: string[]) => setPages({ ...page(), tokens });
  // A range that ends now moves on, unless the service has to be asked the same again.
  const refresh = () => (answer().error ? reload() : setPages({ of: id(), now: Date.now(), tokens: [''] }));

  return (
    <void-section role="region" aria-label="Usage reports">
      <Connection answer={answer()} reload={refresh} />
      <div class="depot-row">
        <void-select aria-label="Time">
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
        <void-select aria-label="Group by">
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
      </div>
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
      <Refusal answer={answer()} forbidden="You may not read usage reports. Someone who edits the policy can give you reports:read for your own teams, or usage:read for everyone's." />
      <Show when={!answer().data && answer().loading && !answer().error}>
        <void-skeleton shape="rectangular" class="depot-skeleton" aria-busy="true" />
      </Show>
      <Show when={answer().data}>
        {(data) => (
          <>
            <Freshness data={data()} />
            <Totals metrics={data().totals} />
            <Show when={data().rows.length > 0} fallback={<p class="depot-muted">No usage that you may see matches this.</p>}>
              <Rows report={props.report} data={data()} />
            </Show>
            <Show when={page().tokens.length > 1 || data().nextPageToken}>
              <nav aria-label="Pages" class="depot-row">
                <void-button size="sm" disabled={page().tokens.length === 1 || answer().loading} onClick={() => turn(page().tokens.slice(0, -1))}>
                  Previous
                </void-button>
                <span class="depot-muted">Page {page().tokens.length}</span>
                <void-button size="sm" disabled={!data().nextPageToken || answer().loading} onClick={() => turn([...page().tokens, data().nextPageToken])}>
                  Next
                </void-button>
              </nav>
            </Show>
          </>
        )}
      </Show>
    </void-section>
  );
}

const ms = (t: { seconds: bigint } | undefined) => (t ? Number(t.seconds) * 1000 : 0);

/** Whether the machines still send usage. It says nothing of the connection. */
function Freshness(props: { data: UsageReportResponse }) {
  const last = () => ms(props.data.lastSuccessfulIngestAt);
  const age = () => span(ms(props.data.generatedAt) - last());
  return (
    <div class="depot-row" data-freshness={UsageFreshness[props.data.freshness]}>
      <Show
        when={last() > 0}
        fallback={
          <void-badge size="sm" variant="outline">
            Freshness not known
          </void-badge>
        }
      >
        <void-badge
          size="sm"
          variant="outline"
          color={props.data.freshness === UsageFreshness.FRESH ? 'success' : 'warning'}
          title={`Last usage came in ${moment(last())}`}
        >
          {props.data.freshness === UsageFreshness.FRESH ? 'Fresh' : 'Stale'} · last usage came in {age()} ago
        </void-badge>
        <Show when={props.data.freshness === UsageFreshness.STALE}>
          <span class="depot-muted">Recent usage may be missing.</span>
        </Show>
      </Show>
    </div>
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

function Rows(props: { report: Report; data: UsageReportResponse }) {
  const by = () => DIMENSIONS[props.report.by];
  return (
    <>
      <void-table hoverable compact scrollable sticky-column aria-label={`Usage by ${by().label}`}>
        <table>
          <thead>
            <tr>
              <th>{by().label}</th>
              <For each={COLUMNS}>
                {(c) => (
                  <th data-align="end" title={c.hint}>
                    {c.name}
                  </th>
                )}
              </For>
              <th data-align="end">Responses</th>
              <th data-align="end">Turns</th>
              <th data-align="end">Cost</th>
            </tr>
          </thead>
          <tbody>
            <For each={props.data.rows}>{(row) => <Row report={props.report} row={row} />}</For>
          </tbody>
        </table>
      </void-table>
      <p class="depot-muted">{UNKNOWN} is not known, which is not 0. Part of the records didn't say.</p>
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

function Row(props: { report: Report; row: UsageReportRow }) {
  const metrics = () => props.row.metrics;
  const next = () => drill(props.report, props.row.key);
  return (
    <tr>
      <td>
        <Show
          when={next()}
          fallback={
            <span title={props.row.key?.value.case === 'unattributed' ? `No ${DIMENSIONS[props.report.by].label.toLowerCase()} was recorded` : undefined}>
              {name(props.row.key)}
            </span>
          }
        >
          {(report) => (
            <Link to={{ view: 'usage', report: report() }} title={`Show ${DIMENSIONS[report().by].plural.toLowerCase()}`}>
              {name(props.row.key)}
            </Link>
          )}
        </Show>
      </td>
      <For each={COLUMNS}>
        {(c) => {
          const n = () => (metrics() ? c.of(metrics()!) : undefined);
          return (
            <td data-align="end" title={exact(n())}>
              {count(n())}
            </td>
          );
        }}
      </For>
      <td data-align="end">{count(metrics()?.responseCount)}</td>
      <td data-align="end">
        {count(metrics()?.turnCount)}
        {metrics()?.errorTurnCount ? ` (${count(metrics()!.errorTurnCount)} failed)` : ''}
      </td>
      <td data-align="end">{costs(metrics()?.costs ?? [])}</td>
    </tr>
  );
}
