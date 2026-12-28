// SPDX-License-Identifier: Apache-2.0
import { createSignal, onCleanup, Show } from 'solid-js';
import type { Client } from './client';
import { Link, NavContext, type Nav } from './nav';
import { Pools } from './pools';
import { parsePlace, placeHref, START, type Place, type Report } from './route';
import { Usage } from './usage';
import './app.css';

export function App(props: { client: Client; fort?: string; route?: string }) {
  const [place, setPlace] = createSignal<Place>(parsePlace(props.route), { ownedWrite: true });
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
        <header class="depot-head">
          <h1>Quotas</h1>
          <nav aria-label="Quotas" class="depot-nav">
            <Link to={{ view: 'pools' }} current={!inUsage()}>
              Pools
            </Link>
            <Link to={{ view: 'usage', report: START }} current={inUsage()}>
              Usage reports
            </Link>
          </nav>
        </header>
        <Show when={inUsage()} fallback={<Pools client={props.client} />}>
          <Usage client={props.client} report={report()} />
        </Show>
      </void-page>
    </NavContext>
  );
}
