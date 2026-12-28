// SPDX-License-Identifier: Apache-2.0
import type { JSX } from '@solidjs/web';
import { createContext, useContext } from 'solid-js';
import type { Place } from './route';

export interface Nav {
  go(place: Place): void;
  href(place: Place): string;
}

export const NavContext = createContext<Nav>();

/** A link in the UI: a real address, so that it opens in a new tab too. */
export function Link(props: { to: Place; current?: boolean; title?: string; children: JSX.Element }) {
  const nav = useContext(NavContext);
  return (
    <a
      href={nav.href(props.to)}
      title={props.title}
      aria-current={props.current ? 'page' : undefined}
      onClick={(e: MouseEvent) => {
        if (e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
        e.preventDefault();
        nav.go(props.to);
      }}
    >
      {props.children}
    </a>
  );
}
