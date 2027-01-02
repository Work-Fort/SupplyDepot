// SPDX-License-Identifier: Apache-2.0
// A monthly amount to read the costs against. The service keeps it for the user,
// and it is only shown: nothing is limited by it.
import { create } from '@bufbuild/protobuf';
import { AllotUpdateUserPreferencesRequestSchema, type AllotUserPreferences, type UsageCost } from '@workfort/proto';
import { createEffect, createSignal, Show, untrack } from 'solid-js';
import { APIError, type Client } from './client';
import { costs, percent, UNKNOWN } from './format';
import { usedColor } from './pools';
import { createQuery } from './query';

const CURRENCY = 'USD';

const valid = (amount: number | null | undefined): amount is number => Number.isFinite(amount) && amount! > 0;

/** The user's target in dollars, undefined when none is set or known. */
export function createTarget(client: Client) {
  const [target, setTarget] = createSignal<number | undefined>(undefined, { ownedWrite: true });
  const show = (prefs: AllotUserPreferences | undefined) => {
    const micros = prefs?.monthlyTargetUsdMicros;
    setTarget(micros === undefined ? undefined : Number(micros) / 1e6);
  };
  let saves = 0;
  const { reload } = createQuery(
    () => 'preferences',
    async (_, signal) => {
      const before = saves;
      const answer = await client.preferences(signal);
      // One that was asked for before a save may not have it.
      if (before === saves && !signal.aborted) show(answer.preferences);
      return answer;
    },
  );
  /** Keeps a target, or none. It throws when the service didn't. */
  const save = async (amount: number | undefined) => {
    const monthlyTargetUsdMicros = amount === undefined ? undefined : BigInt(Math.round(amount * 1e6));
    // Leaving the page doesn't take a save back.
    const answer = await client.savePreferences(
      create(AllotUpdateUserPreferencesRequestSchema, { monthlyTargetUsdMicros }),
      new AbortController().signal,
    );
    saves++;
    show(answer.preferences);
  };
  return { target, save, reload };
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

export function TargetDialog(props: { open: boolean; target: number | undefined; onSet: (amount: number | undefined) => Promise<void>; onClose: () => void }) {
  const [draft, setDraft] = createSignal<number | null>(null, { ownedWrite: true });
  const [saving, setSaving] = createSignal(false, { ownedWrite: true });
  const [error, setError] = createSignal<string | undefined>(undefined, { ownedWrite: true });
  let turn = 0; // counts the times it opened and closed
  createEffect(
    () => props.open,
    (open) => {
      turn++;
      if (!open) return;
      setDraft(untrack(() => props.target) ?? null);
      setError(undefined);
    },
  );
  const finish = async (amount: number | undefined) => {
    if (saving()) return;
    const mine = turn;
    setSaving(true);
    setError(undefined);
    let failed: string | undefined;
    try {
      await props.onSet(amount);
    } catch (err) {
      failed = err instanceof APIError && !err.unreachable && err.message ? err.message : 'Could not save target.';
    }
    setSaving(false);
    // It may have been closed by now, and opened again.
    if (mine !== turn) return;
    if (failed === undefined) props.onClose();
    else setError(failed);
  };
  const save = () => {
    const amount = draft();
    if (valid(amount)) void finish(amount);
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
        <Show when={error()}>
          <void-alert color="error">
            <void-alert-description>{error()}</void-alert-description>
          </void-alert>
        </Show>
        <void-field label="Monthly amount (USD)">
          <void-number-input min={0} precision={2} controls="none" prefix="$" value={draft()} ref={onInput} />
          <void-field-helper>Read-only display target. Does not limit usage.</void-field-helper>
        </void-field>
      </void-dialog-body>
      <void-dialog-actions>
        <void-button class="depot-clear" variant="outline" disabled={props.target === undefined || saving()} onClick={() => void finish(undefined)}>
          Clear
        </void-button>
        <void-button variant="outline" onClick={() => props.onClose()}>
          Cancel
        </void-button>
        <void-button variant="filled" disabled={!valid(draft()) || saving()} onClick={save}>
          Save
        </void-button>
      </void-dialog-actions>
    </void-dialog>
  );
}
