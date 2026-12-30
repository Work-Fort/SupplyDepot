// SPDX-License-Identifier: Apache-2.0
import { createSignal, onCleanup, Show } from 'solid-js';
import type { Client } from './client';
import { Link, NavContext, type Nav } from './nav';
import { Pools } from './pools';
import type { Query } from './query';
import { parsePlace, placeHref, START, type Place, type Report } from './route';
import { Connection } from './status';
import { Usage } from './usage';
import './app.css';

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
  const home = nav.href({ view: 'pools' });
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
  const inUsage = () => place().view === 'usage';
  return (
    <NavContext value={nav}>
      <void-page width="wide" class="depot">
        <void-page-head>
          <h1>Quotas</h1>
          <void-nav-menu aria-label="Quotas" class="depot-nav">
            <void-nav-menu-item current={!inUsage()}>
              <void-nav-menu-trigger>
                <Link to={{ view: 'pools' }} current={!inUsage()}>
                  Pools
                </Link>
              </void-nav-menu-trigger>
            </void-nav-menu-item>
            <void-nav-menu-item current={inUsage()}>
              <void-nav-menu-trigger>
                <Link to={{ view: 'usage', report: START }} current={inUsage()}>
                  Usage reports
                </Link>
              </void-nav-menu-trigger>
            </void-nav-menu-item>
          </void-nav-menu>
          <void-actions>
            <Connection answer={query()?.answer()} />
          </void-actions>
        </void-page-head>
        <Show when={inUsage()} fallback={<Pools client={props.client} onQuery={setQuery} />}>
          <Usage client={props.client} report={report()} onQuery={setQuery} />
        </Show>
      </void-page>
    </NavContext>
  );
}
