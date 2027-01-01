// SPDX-License-Identifier: Apache-2.0
import { createSignal, For, Match, onCleanup, Show, Switch } from 'solid-js';
import { APIError, type Client } from './client';
import { Icon, type IconName } from './icons';
import { Link, NavContext, type Nav } from './nav';
import { Plan } from './plan';
import { Pools } from './pools';
import type { Query } from './query';
import { parsePlace, placeHref, START, type Place, type PlanPlace, type Report } from './route';
import { Connection } from './status';
import { Usage } from './usage';
import './app.css';

const VIEWS: { name: string; lead: string; icon: IconName; to: Place }[] = [
  { name: 'Plan', lead: "Each project's share of your plan", icon: 'pie', to: { view: 'plan' } },
  { name: 'All pools', lead: 'Remaining headroom across accounts', icon: 'layers', to: { view: 'pools' } },
  { name: 'Usage reports', lead: 'Tokens and turns by team, project, or agent', icon: 'bars', to: { view: 'usage', report: START } },
];

export function App(props: { client: Client; fort?: string; route?: string }) {
  const [place, setPlace] = createSignal<Place>(parsePlace(props.route), { ownedWrite: true });
  // The query of the view on screen, whose connection the page's head shows.
  const [query, setQuery] = createSignal<Query | undefined>(undefined, { ownedWrite: true });
  // How many pools there are, from whichever view asked last; the sidebar asks nothing itself.
  const [total, setTotal] = createSignal<number | undefined>(undefined, { ownedWrite: true });
  const client: Client = {
    ...props.client,
    async pools(signal) {
      try {
        const answer = await props.client.pools(signal);
        setTotal(answer.pools.length);
        return answer;
      } catch (err) {
        if (err instanceof APIError && !err.unreachable) setTotal(undefined);
        throw err;
      }
    },
  };
  const nav: Nav = {
    go(next) {
      setPlace(next);
      window.history.pushState(null, '', nav.href(next));
    },
    href: (to) => placeHref(props.fort, to),
  };
  const home = nav.href({ view: 'plan' });
  const show = (address: string) => {
    const { pathname } = new URL(address, 'http://ui');
    if (pathname === home || pathname.startsWith(`${home}/`)) setPlace(parsePlace(address));
  };
  const onPop = () => show(window.location.pathname + window.location.search);
  const onDeepLink = (e: Event) => {
    const { serviceRoute, path } = (e as CustomEvent<{ serviceRoute?: string; path?: string }>).detail ?? {};
    if (serviceRoute === '/quotas' && path) setPlace(parsePlace(path));
  };
  window.addEventListener('popstate', onPop);
  window.addEventListener('workfort:deep-link', onDeepLink);
  onCleanup(() => {
    window.removeEventListener('popstate', onPop);
    window.removeEventListener('workfort:deep-link', onDeepLink);
  });

  const shown = () => VIEWS.find((view) => view.to.view === place().view)!;
  const report = (): Report => {
    const p = place();
    return p.view === 'usage' ? p.report : START;
  };
  const plan = (): PlanPlace => {
    const p = place();
    return p.view === 'plan' ? p : { view: 'plan' };
  };
  return (
    <NavContext value={nav}>
      <void-shell nav="side" class="depot-shell">
        <void-sidebar aria-label="AI Usage">
          <void-brand>
            <Icon name="gauge" />
            AI Usage
          </void-brand>
          <void-nav-links>
            <For each={VIEWS}>
              {(view) => (
                <Link to={view.to} current={place().view === view.to.view}>
                  <Icon name={view.icon} />
                  {view.name}{' '}
                  <Show when={view.to.view === 'pools' && total() !== undefined}>
                    <span class="depot-count depot-muted">{total()!.toLocaleString()}</span>
                  </Show>
                </Link>
              )}
            </For>
          </void-nav-links>
        </void-sidebar>
        <void-page width="full" class="depot">
          <void-page-head>
            <h1>{shown().name}</h1>
            <p class="depot-lead">{shown().lead}</p>
            <void-actions class="depot-state">
              <Connection answer={query()?.answer()} stale={query()?.stale?.()} />
            </void-actions>
          </void-page-head>
          <Switch>
            <Match when={place().view === 'plan'}>
              <Plan client={client} place={plan()} onQuery={setQuery} />
            </Match>
            <Match when={place().view === 'pools'}>
              <Pools client={client} onQuery={setQuery} />
            </Match>
            <Match when={place().view === 'usage'}>
              <Usage client={client} fort={props.fort} report={report()} onQuery={setQuery} />
            </Match>
          </Switch>
        </void-page>
      </void-shell>
    </NavContext>
  );
}
