// SPDX-License-Identifier: Apache-2.0
import { For } from 'solid-js';

/** Outlines on a 24 by 24 grid. */
const PATHS = {
  gauge: ['m12 14 4-4', 'M3.34 19a10 10 0 1 1 17.32 0'],
  pie: ['M21 12a1 1 0 0 0 1-1 10 10 0 0 0-9-9 1 1 0 0 0-1 1v8a1 1 0 0 0 1 1Z', 'M21.2 15.9A10 10 0 1 1 8 2.8'],
  layers: ['m12 2 10 5-10 5L2 7Z', 'm2 12 10 5 10-5', 'm2 17 10 5 10-5'],
  bars: ['M3 3v16a2 2 0 0 0 2 2h16', 'M8 17v-3', 'M13 17V5', 'M18 17V9'],
};

export type IconName = keyof typeof PATHS;

/** An outline icon beside words that say the same, so hidden from screen readers. */
export function Icon(props: { name: IconName }) {
  return (
    <svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
      <For each={PATHS[props.name]}>{(d) => <path d={d} />}</For>
    </svg>
  );
}
