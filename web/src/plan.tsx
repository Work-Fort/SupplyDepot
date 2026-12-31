// SPDX-License-Identifier: Apache-2.0
import type { AccountReport, ListPoolsResponse, QuotaPool, TokenTotals, WindowCalibration } from '@workfort/proto';
import { createMemo, createSignal, For, Show, useContext } from 'solid-js';
import { Breakdown, type Project } from './breakdown';
import type { Client } from './client';
import { capital, count, day, percent, setPercent } from './format';
import { NavContext } from './nav';
import { createServerNow, POLL, Standing, usedColor } from './pools';
import { createQuery, type Query } from './query';
import { planOf, usageOf, type PlanPlace } from './route';
import { lost, Refusal, Unreachable } from './status';
import { Toolbar } from './toolbar';

/** A quota window, by the account's report, or by its pool while there is none. */
export interface PlanWindow {
  id: string;
  label: string;
  /** Percent used; undefined when it isn't known. */
  used: number | undefined;
  tokens: bigint | undefined;
  /** 0 when it isn't known. */
  resetsAt: number;
  reserve: number;
  elsewhere: number;
  calibration: WindowCalibration | undefined;
}

function windowsOf(pool: QuotaPool, report: AccountReport | undefined): PlanWindow[] {
  const listed = (report?.windows ?? []).filter((w) => w.listed && report!.windowReports[w.id]);
  if (listed.length === 0) {
    return pool.windows.map((w) => ({
      id: w.window,
      label: capital(w.label || w.window),
      used: w.percent,
      tokens: w.tokens,
      resetsAt: Number(w.resetsAt ?? 0n),
      reserve: 0,
      elsewhere: 0,
      calibration: undefined,
    }));
  }
  return listed.map((w) => {
    const r = report!.windowReports[w.id]!;
    return {
      id: w.id,
      label: capital(w.label || w.id),
      used: r.percent,
      tokens: pool.windows.find((p) => p.window === w.id)?.tokens,
      resetsAt: Date.parse(r.resetsAt) || 0,
      reserve: r.reserve ?? 0,
      elsewhere: r.elsewhere ?? 0,
      calibration: r.calibration?.calibrated ? r.calibration : undefined,
    };
  });
}

export const resets = (w: PlanWindow, now: number) => (w.resetsAt === 0 ? '' : w.resetsAt > now ? `resets ${day(w.resetsAt)}` : 'reset passed');

export function Plan(props: { client: Client; place: PlanPlace; onQuery: (query: Query) => void }) {
  const nav = useContext(NavContext);
  const pools = createQuery(() => 'pools', (_, signal) => props.client.pools(signal), POLL);
  const serverNow = createServerNow(pools.answer);

  // Once chosen, a pool stays, even when another becomes the recommended one.
  const pool = createMemo<QuotaPool | undefined>((before) => {
    const data = pools.answer().data;
    const { provider, account } = props.place;
    return (
      data?.pools.find((p) => p.provider === provider && p.account === account) ??
      data?.pools.find((p) => p.id === before?.id) ??
      data?.pools.find((p) => p.id === data.recommended) ??
      data?.pools[0]
    );
  });
  const key = createMemo(() => {
    const p = pool();
    return p && JSON.stringify([p.provider, p.account]);
  });
  const status = createQuery(
    key,
    (of, signal) => {
      const [provider, account] = JSON.parse(of) as [string, string];
      return props.client.status(provider, account, signal);
    },
    POLL,
  );
  // The page's head says "Disconnected" when either can't be reached.
  props.onQuery({ answer: () => (lost(status.answer()) ? status.answer() : pools.answer()) });

  const [chosen, setChosen] = createSignal('');
  const windows = createMemo(() => {
    const p = pool();
    return p ? windowsOf(p, status.answer().data) : [];
  });
  const primary = () => status.answer().data?.windows.find((w) => w.primary)?.id;
  const active = () => windows().find((w) => w.id === chosen()) ?? windows().find((w) => w.id === primary()) ?? windows()[0];

  const refresh = () => {
    pools.reload();
    status.reload();
  };
  const select = (id: string) => {
    const next = pools.answer().data?.pools.find((p) => p.id === id);
    if (next) nav.go(planOf(next));
  };

  return (
    <void-section role="region" aria-label="Plan">
      <Toolbar
        actions={[
          { id: 'refresh', label: 'Refresh', run: refresh },
          { id: 'usage', label: 'View usage', run: () => nav.go(usageOf(pool()!)), disabled: !pool() },
          { id: 'pools', label: 'All pools', run: () => nav.go({ view: 'pools' }) },
        ]}
      >
        <Show when={pool()}>
          <void-select size="sm" aria-label="Account">
            <select onChange={(e: Event) => select((e.currentTarget as HTMLSelectElement).value)}>
              <For each={pools.answer().data!.pools} keyed={(p: QuotaPool) => p.id}>
                {(p) => (
                  <option value={p().id} selected={p().id === pool()?.id}>
                    {p().provider} / {p().account}
                  </option>
                )}
              </For>
            </select>
          </void-select>
        </Show>
        <Show when={windows().length > 1}>
          <void-select size="sm" aria-label="Window">
            <select onChange={(e: Event) => setChosen((e.currentTarget as HTMLSelectElement).value)}>
              <For each={windows()} keyed={(w: PlanWindow) => w.id}>
                {(w) => (
                  <option value={w().id} selected={w().id === active()?.id}>
                    {w().label}
                  </option>
                )}
              </For>
            </select>
          </void-select>
        </Show>
      </Toolbar>
      <Unreachable answer={pools.answer()} retries />
      <Refusal answer={pools.answer()} forbidden="You don't have permission to view pools. Ask an admin for pools:read." />
      <Show when={!pools.answer().data && pools.answer().loading && !pools.answer().error}>
        <void-skeleton shape="rectangular" class="depot-skeleton" aria-busy="true" />
      </Show>
      <Show when={pools.answer().data?.pools.length === 0}>
        <void-empty bordered>
          <h3>No pools yet</h3>
          <p>Accounts appear here after they report quota usage.</p>
        </void-empty>
      </Show>
      <Show when={pool()}>
        {(p) => (
          <>
            <Strip pool={p()} data={pools.answer().data!} now={serverNow(pools.answer().data!)} window={active()} />
            <Show when={!lost(pools.answer())}>
              <Unreachable answer={status.answer()} retries />
            </Show>
            <Show
              when={status.answer().error?.status === 403}
              fallback={<Refusal answer={status.answer()} forbidden="" />}
            >
              <p class="depot-muted">Project breakdown requires usage:read.</p>
            </Show>
            <Show when={!status.answer().data && status.answer().loading && !status.answer().error}>
              <void-skeleton shape="rectangular" class="depot-skeleton" aria-busy="true" />
            </Show>
            <Show when={status.answer().data}>
              {(report) => (
                <Show
                  when={hasUsage(report(), active()) && active()}
                  fallback={
                    <void-empty bordered>
                      <h3>No project usage yet</h3>
                      <p>Usage appears here once projects run on this account.</p>
                    </void-empty>
                  }
                >
                  {(w) => (
                    <Breakdown
                      window={w()}
                      projects={projectsOf(report(), w().id)}
                      models={report().windows.find((r) => r.primary)}
                      pool={p()}
                      now={serverNow(pools.answer().data!)}
                    />
                  )}
                </Show>
              )}
            </Show>
          </>
        )}
      </Show>
    </void-section>
  );
}

/** The projects that used the window, the most first. */
function projectsOf(report: AccountReport, window: string): Project[] {
  return report.projects
    .map((p) => {
      const usage = p.windowUsage[window];
      return {
        path: p.path,
        name: p.name || p.path,
        used: usage?.percent ?? 0,
        budget: usage?.budget,
        state: usage?.state ?? 'none',
        reserveUser: p.reserveUser,
        lastActive: Date.parse(p.lastActive) || 0,
        byModel: p.byModel as Record<string, TokenTotals>,
      };
    })
    .filter((p) => p.used > 0)
    .sort((a, b) => b.used - a.used || a.name.localeCompare(b.name));
}

const hasUsage = (report: AccountReport, w: PlanWindow | undefined) =>
  w?.used !== undefined && report.projects.length > 0 && (w.elsewhere > 0 || projectsOf(report, w.id).length > 0);

/** The plan's own figures, on one line where there is room. */
function Strip(props: { pool: QuotaPool; data: ListPoolsResponse; now: number; window: PlanWindow | undefined }) {
  const w = () => props.window;
  const used = () => w()?.used;
  const reserve = () => w()?.reserve ?? 0;
  return (
    <div class="depot-plan">
      <span data-void-type="label">Plan</span>
      <div class="depot-plan-line">
        <Show when={w()}>
          <strong>{w()!.label}</strong>
        </Show>
        <Show
          when={used() !== undefined}
          fallback={
            <span class="depot-muted">
              Headroom unknown
              {w()?.tokens !== undefined ? ` · ${count(w()!.tokens)} tokens` : ''}
            </span>
          }
        >
          <void-progress
            size="sm"
            value={Math.min(100, used()!)}
            target={reserve() > 0 ? 100 - reserve() : undefined}
            color={usedColor(used()!)}
            aria-label={`${w()!.label}: ${percent(used()!)} used`}
          />
          <strong class="depot-figure">{percent(used()!)}</strong>
        </Show>
        <Show when={w() && resets(w()!, props.now)}>
          <span class="depot-muted">{resets(w()!, props.now)}</span>
        </Show>
        <div class="depot-plan-state">
          <Show when={w()?.calibration}>
            {(c) => (
              <span class="depot-muted">
                Calibrated · {c().steps} steps · ±{c().error} pts
              </span>
            )}
          </Show>
          <Standing pool={props.pool} data={props.data} now={props.now} />
        </div>
      </div>
      <Show when={reserve() > 0}>
        <p class="depot-muted">
          Reserve · {w()!.label} {setPercent(reserve())} held back for reserve users
        </p>
      </Show>
    </div>
  );
}
