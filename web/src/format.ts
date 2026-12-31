// SPDX-License-Identifier: Apache-2.0
import type { UsageCost } from '@workfort/proto';

/** Shown for what isn't known, which is never the same as 0. */
export const UNKNOWN = '—';

const compact = new Intl.NumberFormat(undefined, { notation: 'compact', maximumFractionDigits: 1 });
const whole = new Intl.NumberFormat();

export function count(n: bigint | undefined): string {
  return n === undefined ? UNKNOWN : n < 10_000n ? whole.format(n) : compact.format(n);
}

/** Every digit of what `count` shortens. */
export function exact(n: bigint | undefined): string | undefined {
  return n === undefined ? undefined : whole.format(n);
}

/** Amounts in different currencies stand side by side; they are never added. */
export function costs(list: readonly UsageCost[]): string {
  if (list.length === 0) return UNKNOWN;
  return list
    .map((c) => {
      const amount = Number(c.micros ?? 0n) / 1e6;
      try {
        return new Intl.NumberFormat(undefined, { style: 'currency', currency: c.currency }).format(amount);
      } catch {
        return `${amount.toFixed(2)} ${c.currency}`; // not a currency's code
      }
    })
    .join(' + ');
}

/** How long ago or how far ahead, in its largest unit: "5 min". */
export function span(ms: number): string {
  const minutes = Math.floor(Math.abs(ms) / 60_000);
  if (minutes < 1) return 'less than a minute';
  if (minutes < 60) return `${minutes} min`;
  const hours = Math.floor(minutes / 60);
  if (hours < 48) return `${hours} h`;
  return `${Math.floor(hours / 24)} days`;
}

export function moment(ms: number): string {
  return new Date(ms).toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short' });
}

/** `moment`, short enough for a line of figures. */
export function day(ms: number): string {
  return new Date(ms).toLocaleString(undefined, { month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' });
}

export const percent = (n: number) => `${n.toFixed(1)}%`;

/** A percentage that someone set: 20%, or 12.5%. */
export const setPercent = (n: number) => `${Number(n.toFixed(1))}%`;

export const capital = (s: string) => s.charAt(0).toUpperCase() + s.slice(1);

/** `count`, shortened from a thousand on: 8K. */
export const short = (n: bigint) => compact.format(n);

export function clock(ms: number): string {
  return new Date(ms).toLocaleTimeString();
}
