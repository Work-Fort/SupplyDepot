// SPDX-License-Identifier: Apache-2.0
// A monthly amount to read the costs against. It is only kept in this browser
// and only shown: the service never learns of it, and nothing is limited by it.
import type { UsageCost } from '@workfort/proto';
import { createEffect, createSignal, Show, untrack } from 'solid-js';
import { costs, percent, UNKNOWN } from './format';
import { usedColor } from './pools';

const CURRENCY = 'USD';

const valid = (amount: number | null | undefined): amount is number => Number.isFinite(amount) && amount! > 0;

/** The fort's target in dollars, undefined when none is set. */
export function createTarget(fort: string | undefined): [() => number | undefined, (amount: number | undefined) => void] {
  const key = `workfort:supply-depot:${fort ?? ''}:monthly-target`;
  const read = () => {
    try {
      const amount = Number(window.localStorage.getItem(key));
      return valid(amount) ? amount : undefined;
    } catch {
      return undefined; // the browser keeps nothing for this page
    }
  };
  const [target, setTarget] = createSignal(read());
  return [
    target,
    (amount) => {
      setTarget(amount);
      try {
        if (amount === undefined) window.localStorage.removeItem(key);
        else window.localStorage.setItem(key, String(amount));
      } catch {
        // It holds until the page is closed.
      }
    },
  ];
}

/** When the month began, in UTC as the reports' days are. */
export function monthStart(now: number): string {
  const d = new Date(now);
  return new Date(Date.UTC(d.getUTCFullYear(), d.getUTCMonth())).toISOString();
}

/** Asks for the totals of all usage since then; the rows aren't needed. */
export function monthQuery(start: string, now: number): URLSearchParams {
  const end = new Date(Math.max(now, Date.parse(start) + 1)).toISOString();
  return new URLSearchParams({ start, end, group_by: 'USAGE_GROUP_BY_PROVIDER', page_size: '1' });
}

export function Target(props: { target: number; spent: readonly UsageCost[] }) {
  // Costs in another currency can't be set against dollars, so there is no percentage with them.
  const used = () => {
    const [cost, ...others] = props.spent;
    return cost?.currency === CURRENCY && others.length === 0 ? (Number(cost.micros ?? 0n) / 1e6 / props.target) * 100 : undefined;
  };
  const spent = () => (props.spent.length > 0 ? costs(props.spent) : UNKNOWN);
  const allowance = () => {
    const of = costs([{ currency: CURRENCY, micros: BigInt(Math.round(props.target * 1e6)) } as UsageCost]);
    return `of ${of}${used() === undefined ? '' : ` (${percent(used()!)})`}`;
  };
  // It takes the theme's accent, as the rows' bars do, until it nears the target.
  const color = () => (usedColor(used()!) === 'success' ? undefined : usedColor(used()!));
  return (
    <void-card class="depot-target">
      <void-card-body>
        <h2>Monthly target</h2>
        <Show when={used() !== undefined}>
          <void-progress size="lg" value={Math.min(100, used()!)} color={color()} aria-label={`Monthly target: ${spent()} ${allowance()}`} />
        </Show>
        {/* Not a <p>, which the theme keeps to the width of running text. */}
        <div class="depot-target-figures">
          <strong>{spent()}</strong> <span>{allowance()}</span>
        </div>
      </void-card-body>
    </void-card>
  );
}

export function TargetDialog(props: { open: boolean; target: number | undefined; onSet: (amount: number | undefined) => void; onClose: () => void }) {
  const [draft, setDraft] = createSignal<number | null>(null, { ownedWrite: true });
  createEffect(
    () => props.open,
    (open) => {
      if (open) setDraft(untrack(() => props.target) ?? null);
    },
  );
  const finish = (amount: number | undefined) => {
    props.onSet(amount);
    props.onClose();
  };
  const save = () => {
    const amount = draft();
    if (valid(amount)) finish(amount);
  };
  const onInput = (el: HTMLElement) => {
    el.addEventListener('void-input', (e) => setDraft((e as CustomEvent<{ value: number | null }>).detail.value));
    el.addEventListener('void-change', (e) => setDraft((e as CustomEvent<{ value: number | null }>).detail.value));
    el.addEventListener('keydown', (e) => {
      if (e.key === 'Enter') save();
    });
  };
  return (
    <void-dialog size="sm" open={props.open} ref={(el: HTMLElement) => el.addEventListener('void-close', () => props.onClose())}>
      <void-dialog-title>Monthly reference target</void-dialog-title>
      <void-dialog-body>
        <void-field label="Monthly amount (USD)">
          <void-number-input min={0} precision={2} controls="none" prefix="$" value={draft()} ref={onInput} />
          <void-field-helper>Read-only display target. Does not limit usage.</void-field-helper>
        </void-field>
      </void-dialog-body>
      <void-dialog-actions>
        <void-button class="depot-clear" variant="outline" disabled={props.target === undefined} onClick={() => finish(undefined)}>
          Clear
        </void-button>
        <void-button variant="outline" onClick={() => props.onClose()}>
          Cancel
        </void-button>
        <void-button variant="filled" disabled={!valid(draft())} onClick={save}>
          Save
        </void-button>
      </void-dialog-actions>
    </void-dialog>
  );
}
