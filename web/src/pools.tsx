// SPDX-License-Identifier: Apache-2.0
import type { ListPoolsResponse, QuotaPool, QuotaWindow } from '@workfort/proto';
import { createMemo, createSignal, For, onCleanup, Show } from 'solid-js';
import type { Client } from './client';
import { count, moment, span, UNKNOWN } from './format';
import { Link } from './nav';
import { createQuery, type Answer, type Query } from './query';
import { planOf, usageOf } from './route';
import { Refusal, Unreachable } from './status';
import { Toolbar } from './toolbar';

export const POLL = 30_000;
/** Cards drawn at first; "Show more" draws as many again. */
const PAGE = 48;

const ZONES = [
  { from: 0, to: 10, color: 'var(--void-color-error)' },
  { from: 10, to: 30, color: 'var(--void-color-warning)' },
  { from: 30, to: 100, color: 'var(--void-color-success)' },
];

export const usedColor = (used: number) => (used >= 90 ? 'error' : used >= 70 ? 'warning' : 'success');

/** The service's time now, whatever this computer's clock says. Ages go on while it can't be reached. */
export function createServerNow(answer: () => Answer<ListPoolsResponse>) {
  const [now, setNow] = createSignal(Date.now());
  const timer = setInterval(() => setNow(Date.now()), 10_000);
  onCleanup(() => clearInterval(timer));
  return (data: ListPoolsResponse) => Number(data.at) + Math.max(0, now() - answer().at);
}

export function Pools(props: { client: Client; onQuery: (query: Query) => void }) {
  const { answer, reload } = createQuery(() => 'pools', (_, signal) => props.client.pools(signal), POLL);
  props.onQuery({ answer });
  const [search, setSearch] = createSignal('');
  const [shown, setShown] = createSignal(PAGE);
  const serverNow = createServerNow(answer);
  const found = createMemo(() => {
    const words = search().toLowerCase().split(/\s+/).filter(Boolean);
    return (answer().data?.pools ?? []).filter((p) => {
      const name = `${p.provider} ${p.account}`.toLowerCase();
      return words.every((w) => name.includes(w));
    });
  });

  const find = (text: string) => {
    setSearch(text);
    setShown(PAGE);
  };
  const onSearch = (el: HTMLElement) =>
    el.addEventListener('void-input', (e) => find((e as CustomEvent<{ value: string }>).detail.value));

  return (
    <void-section class="depot-view" role="region" aria-label="Pools">
      <Toolbar
        actions={[
          { id: 'refresh', label: 'Refresh', run: reload },
          { id: 'clear', label: 'Clear search', run: () => find(''), disabled: search() === '' },
        ]}
      >
        <Show when={answer().data?.pools.length}>
          {(total) => (
            <>
              <void-input type="search" size="sm" placeholder="Search accounts" aria-label="Search accounts" value={search()} ref={onSearch} />
              <span class="depot-muted" role="status">
                {total() === 1 && found().length === 1 ? '1 pool' : `${found().length} of ${total()} pools`}
              </span>
            </>
          )}
        </Show>
      </Toolbar>
      <Unreachable answer={answer()} retries />
      <Refusal answer={answer()} forbidden="You don't have permission to view pools. Ask an admin for pools:read." />
      <Show when={!answer().data && answer().loading && !answer().error}>
        <void-card-grid aria-busy="true">
          <void-skeleton shape="rectangular" class="depot-skeleton" />
          <void-skeleton shape="rectangular" class="depot-skeleton" />
        </void-card-grid>
      </Show>
      <Show when={answer().data}>
        {(data) => (
          <Show
            when={found().length > 0}
            fallback={
              <Show
                when={data().pools.length > 0}
                fallback={
                  <void-empty bordered>
                    <h3>No pools yet</h3>
                    <p>Accounts appear here after they report quota usage.</p>
                  </void-empty>
                }
              >
                <void-empty bordered>
                  <h3>No matching pools</h3>
                  <p>Try a different provider or account name.</p>
                  <void-actions>
                    <void-button size="sm" onClick={() => find('')}>
                      Clear search
                    </void-button>
                  </void-actions>
                </void-empty>
              </Show>
            }
          >
            <void-card-grid>
              <For each={found().slice(0, shown())} keyed={(p: QuotaPool) => p.id}>
                {(pool) => <Pool pool={pool()} data={data()} now={serverNow(data())} />}
              </For>
            </void-card-grid>
            <Show when={found().length > shown()}>
              <void-actions justify="center">
                <void-button onClick={() => setShown(shown() + PAGE)}>Show more</void-button>
              </void-actions>
            </Show>
          </Show>
        )}
      </Show>
    </void-section>
  );
}

interface PoolProps {
  pool: QuotaPool;
  data: ListPoolsResponse;
  now: number;
}

const ageOf = (p: PoolProps) => p.now - Number(p.pool.updatedAt);
/** A reading that was fresh gets stale on screen too, without a new answer. */
const isFresh = (p: PoolProps) => p.pool.fresh && ageOf(p) <= Number(p.data.freshForSeconds) * 1000;

/** How a pool stands: the age of its reading, its limit, and whether to use it, which alone is a badge. */
export function Standing(props: PoolProps) {
  const pool = () => props.pool;
  const age = () => ageOf(props);
  const fresh = () => isFresh(props);
  const estimated = () => pool().windows.some((w) => w.estimated);
  return (
    <void-cluster class="depot-standing">
      <void-state color={fresh() ? 'success' : 'warning'} title={`Last updated ${moment(Number(pool().updatedAt))}`}>
        {fresh() ? 'Fresh' : 'Stale'} · {span(age())} ago
      </void-state>
      <Show when={pool().limited}>
        <void-state color="error">
          Limit reached
          {pool().retryAt !== undefined && Number(pool().retryAt) > props.now ? ` · ${span(Number(pool().retryAt) - props.now)} left` : ''}
        </void-state>
      </Show>
      <Show when={pool().id === props.data.recommended}>
        <void-badge size="sm" color="info">
          Recommended
        </void-badge>
      </Show>
      <Show when={estimated()}>
        <span class="depot-muted" title="Estimated from a configured token cap">
          Estimated
        </span>
      </Show>
    </void-cluster>
  );
}

function Pool(props: PoolProps) {
  const pool = () => props.pool;
  const tightest = () => pool().windows.find((w) => w.window === pool().tightest)?.label || pool().tightest;
  const title = () => `${pool().provider} / ${pool().account}`;
  return (
    <void-card data-pool={pool().id} data-fresh={String(isFresh(props))}>
      <void-card-header>
        <void-card-title>
          <Link to={planOf(pool())}>{pool().account}</Link>
        </void-card-title>
        <void-card-description>{pool().provider}</void-card-description>
      </void-card-header>
      <void-card-body>
        <Standing pool={pool()} data={props.data} now={props.now} />
        <div class="depot-gauge">
          <Show when={pool().headroom !== undefined} fallback={<span class="depot-muted">Headroom unknown</span>}>
            <void-gauge
              prop:value={Math.round(pool().headroom!)}
              prop:zones={ZONES}
              size={160}
              thickness={12}
              circular="semi"
              unit="%"
              unit-inline
              aria-label={`${title()}: ${Math.round(pool().headroom!)}% left`}
            />
            <Show when={tightest()}>
              <span class="depot-muted">left in {tightest()}</span>
            </Show>
          </Show>
        </div>
        <For each={pool().windows} keyed={(w: QuotaWindow) => w.window}>
          {(w) => <Window window={w()} now={props.now} />}
        </For>
      </void-card-body>
      <void-card-footer>
        <Link to={usageOf(pool())}>View usage</Link>
      </void-card-footer>
    </void-card>
  );
}

function Window(props: { window: QuotaWindow; now: number }) {
  const w = () => props.window;
  const used = () => (w().percent === undefined ? undefined : Math.round(w().percent!));
  const resets = () => {
    const at = Number(w().resetsAt ?? 0n);
    if (at === 0) return '';
    return at > props.now ? `resets in ${span(at - props.now)}` : 'reset passed';
  };
  return (
    <div class="depot-window">
      <div class="depot-between">
        <span>{w().label || w().window}</span>
        <span class="depot-muted">
          {used() !== undefined ? `${used()}% used` : w().tokens !== undefined ? `${count(w().tokens)} tokens` : UNKNOWN}
          {resets() ? ` · ${resets()}` : ''}
        </span>
      </div>
      <Show when={used() !== undefined}>
        <void-progress size="sm" value={used()} color={usedColor(used()!)} aria-label={`${w().label || w().window}: ${used()}% used`} />
      </Show>
    </div>
  );
}
