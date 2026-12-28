// SPDX-License-Identifier: Apache-2.0
import type { ListPoolsResponse, QuotaPool, QuotaWindow } from '@workfort/proto';
import { createMemo, createSignal, For, onCleanup, Show } from 'solid-js';
import type { Client } from './client';
import { count, moment, span, UNKNOWN } from './format';
import { Link } from './nav';
import { createQuery } from './query';
import { START } from './route';
import { Connection, Refusal } from './status';

const POLL = 30_000;
/** Cards drawn at first; "Show more" draws as many again. */
const PAGE = 48;

const ZONES = [
  { from: 0, to: 10, color: 'var(--void-color-error)' },
  { from: 10, to: 30, color: 'var(--void-color-warning)' },
  { from: 30, to: 100, color: 'var(--void-color-success)' },
];

const usedColor = (used: number) => (used >= 90 ? 'error' : used >= 70 ? 'warning' : 'success');

export function Pools(props: { client: Client }) {
  const { answer, reload } = createQuery(() => 'pools', (_, signal) => props.client.pools(signal), POLL);
  const [search, setSearch] = createSignal('');
  const [shown, setShown] = createSignal(PAGE);
  // Ages go on while the service can't be reached.
  const [now, setNow] = createSignal(Date.now());
  const timer = setInterval(() => setNow(Date.now()), 10_000);
  onCleanup(() => clearInterval(timer));

  /** The service's time now, whatever this computer's clock says. */
  const serverNow = (data: ListPoolsResponse) => Number(data.at) + Math.max(0, now() - answer().at);
  const found = createMemo(() => {
    const words = search().toLowerCase().split(/\s+/).filter(Boolean);
    return (answer().data?.pools ?? []).filter((p) => {
      const name = `${p.provider} ${p.account}`.toLowerCase();
      return words.every((w) => name.includes(w));
    });
  });

  const onSearch = (el: HTMLElement) =>
    el.addEventListener('void-input', (e) => {
      setSearch((e as CustomEvent<{ value: string }>).detail.value);
      setShown(PAGE);
    });

  return (
    <void-section role="region" aria-label="Pools">
      <Connection answer={answer()} reload={reload} retries />
      <Refusal answer={answer()} forbidden="You may not see the pools. Someone who edits the policy can give you pools:read." />
      <Show when={!answer().data && answer().loading && !answer().error}>
        <void-card-grid aria-busy="true">
          <void-skeleton shape="rectangular" class="depot-skeleton" />
          <void-skeleton shape="rectangular" class="depot-skeleton" />
        </void-card-grid>
      </Show>
      <Show when={answer().data}>
        {(data) => (
          <Show when={data().pools.length > 0} fallback={<p class="depot-muted">No account has reported its quota yet.</p>}>
            <div class="depot-row">
              <void-input type="search" size="sm" placeholder="Find an account" aria-label="Find an account" value={search()} ref={onSearch} />
              <span class="depot-muted" role="status">
                {found().length} of {data().pools.length} pools
              </span>
            </div>
            <void-card-grid>
              <For each={found().slice(0, shown())} keyed={(p: QuotaPool) => p.id}>
                {(pool) => <Pool pool={pool()} data={data()} now={serverNow(data())} />}
              </For>
            </void-card-grid>
            <Show when={found().length > shown()}>
              <void-button onClick={() => setShown(shown() + PAGE)}>Show more</void-button>
            </Show>
          </Show>
        )}
      </Show>
    </void-section>
  );
}

function Pool(props: { pool: QuotaPool; data: ListPoolsResponse; now: number }) {
  const pool = () => props.pool;
  const age = () => props.now - Number(pool().updatedAt);
  // A reading that was fresh gets stale on screen too, without a new answer.
  const fresh = () => pool().fresh && age() <= Number(props.data.freshForSeconds) * 1000;
  const estimated = () => pool().windows.some((w) => w.estimated);
  const tightest = () => pool().windows.find((w) => w.window === pool().tightest)?.label || pool().tightest || 'the tightest window';
  const title = () => `${pool().provider} / ${pool().account}`;
  return (
    <void-card data-pool={pool().id} data-fresh={String(fresh())}>
      <void-card-header>
        <void-card-title>{pool().account}</void-card-title>
        <void-card-description>{pool().provider}</void-card-description>
      </void-card-header>
      <void-card-body>
        <div class="depot-row">
          <void-badge size="sm" variant="outline" color={fresh() ? 'success' : 'warning'} title={`Last reading ${moment(Number(pool().updatedAt))}`}>
            {fresh() ? 'Fresh' : 'Stale'} · read {span(age())} ago
          </void-badge>
          <Show when={pool().limited}>
            <void-badge size="sm" color="error">
              Limit reached
              {pool().retryAt !== undefined && Number(pool().retryAt) > props.now ? ` · ${span(Number(pool().retryAt) - props.now)} left` : ''}
            </void-badge>
          </Show>
          <Show when={pool().id === props.data.recommended}>
            <void-badge size="sm" color="info">
              Recommended
            </void-badge>
          </Show>
          <Show when={estimated()}>
            <void-badge size="sm" title="Tokens against a cap that was set here, not the provider's word">
              Estimated
            </void-badge>
          </Show>
        </div>
        <Show when={pool().headroom !== undefined} fallback={<p class="depot-muted">How much is left isn't known.</p>}>
          <div class="depot-gauge">
            <void-gauge
              prop:value={Math.round(pool().headroom!)}
              prop:zones={ZONES}
              size={150}
              circular="semi"
              unit="%"
              unit-inline
              aria-label={`${title()}: ${Math.round(pool().headroom!)}% left`}
            />
            <span class="depot-muted">left in {tightest()}</span>
          </div>
        </Show>
        <For each={pool().windows} keyed={(w: QuotaWindow) => w.window}>
          {(w) => <Window window={w()} now={props.now} />}
        </For>
      </void-card-body>
      <void-card-footer>
        <Link
          to={{
            view: 'usage',
            report: { ...START, steps: [{ filter: 'account', value: pool().account, provider: pool().provider }] },
          }}
        >
          Who used it
        </Link>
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
    return at > props.now ? `resets in ${span(at - props.now)}` : 'has reset since';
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
