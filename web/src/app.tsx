// SPDX-License-Identifier: Apache-2.0
import { createSignal, For, Match, onCleanup, Switch } from 'solid-js';
import type { Client } from './client';
import { Link, NavContext, type Nav } from './nav';
import { Plan } from './plan';
import { Pools } from './pools';
import type { Query } from './query';
import { parsePlace, placeHref, START, type Place, type PlanPlace, type Report } from './route';
import { Connection } from './status';
import { Usage } from './usage';
import './app.css';

const VIEWS: { name: string; to: Place }[] = [
  { name: 'Plan', to: { view: 'plan' } },
  { name: 'All pools', to: { view: 'pools' } },
  { name: 'Usage reports', to: { view: 'usage', report: START } },
];

export function App(props: { client: Client; fort?: string; route?: string }) {
  const [place, setPlace] = createSignal<Place>(parsePlace(props.route), { ownedWrite: true });
  // The query of the view on screen, whose connection the page's head shows.
  const [query, setQuery] = createSignal<Query | undefined>(undefined, { ownedWrite: true });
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
      <void-page width="full" class="depot">
        <void-page-head>
          <h1>Quotas</h1>
          <p class="depot-lead">Each project's share of your plan</p>
          <void-nav-menu aria-label="Quotas" class="depot-nav">
            <For each={VIEWS}>
              {(view) => (
                <void-nav-menu-item current={place().view === view.to.view}>
                  <void-nav-menu-trigger>
                    <Link to={view.to} current={place().view === view.to.view}>
                      {view.name}
                    </Link>
                  </void-nav-menu-trigger>
                </void-nav-menu-item>
              )}
            </For>
          </void-nav-menu>
          <void-actions class="depot-state">
            <Connection answer={query()?.answer()} stale={query()?.stale?.()} />
          </void-actions>
        </void-page-head>
        <Switch>
          <Match when={place().view === 'plan'}>
            <Plan client={props.client} place={plan()} onQuery={setQuery} />
          </Match>
          <Match when={place().view === 'pools'}>
            <Pools client={props.client} onQuery={setQuery} />
          </Match>
          <Match when={place().view === 'usage'}>
            <Usage client={props.client} fort={props.fort} report={report()} onQuery={setQuery} />
          </Match>
        </Switch>
      </void-page>
    </NavContext>
  );
}
