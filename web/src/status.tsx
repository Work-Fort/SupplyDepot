// SPDX-License-Identifier: Apache-2.0
// Two things can be wrong with what is on screen, and they are told apart: the
// service can't be reached (Connection and Unreachable), or it can, but has heard
// nothing new from the machines ("Stale", in the head or on the badges of the views).
import { Show } from 'solid-js';
import { clock } from './format';
import type { Answer } from './query';

export const lost = (answer: Answer<unknown>) => answer.error?.unreachable === true;

/** The state of the connection, for the head of the page, or how old the data is if that is what is wrong. */
export function Connection(props: { answer: Answer<unknown> | undefined; stale?: string }) {
  return (
    <Show when={props.answer && (props.answer.at > 0 || lost(props.answer)) && props.answer}>
      {(answer) => {
        const stale = () => (lost(answer()) ? undefined : props.stale);
        return (
          <span class="depot-connection depot-muted" data-stale={stale() === undefined ? undefined : ''}>
            <void-status-dot status={lost(answer()) ? 'offline' : stale() ? 'away' : 'online'} aria-label={lost(answer()) ? 'Disconnected' : 'Connected'} />
            <span>{lost(answer()) ? 'Disconnected' : (stale() ?? `Updated ${clock(answer().at)}`)}</span>
          </span>
        );
      }}
    </Show>
  );
}

/** Says that the service can't be reached, and how old what is shown is. */
export function Unreachable(props: { answer: Answer<unknown>; retries?: boolean }) {
  return (
    <Show when={lost(props.answer)}>
      <void-alert color="error" data-kind="connection">
        <void-alert-title>Can't reach Supply Depot</void-alert-title>
        <void-alert-description>
          {props.answer.data === undefined
            ? 'No quota data is loaded yet.'
            : `Showing data from ${clock(props.answer.at)}. It may be out of date.${props.retries ? ' Retrying automatically.' : ''}`}
        </void-alert-description>
      </void-alert>
    </Show>
  );
}

/** Why the service refused. */
export function Refusal(props: { answer: Answer<unknown>; forbidden: string }) {
  const error = () => (props.answer.error?.unreachable ? undefined : props.answer.error);
  return (
    <Show when={error()}>
      <void-alert color="warning" data-kind="refusal">
        <void-alert-title>{error()!.status === 403 ? 'No permission' : error()!.status === 401 ? 'Sign in required' : 'Request failed'}</void-alert-title>
        <void-alert-description>{error()!.status === 403 ? props.forbidden : error()!.message}</void-alert-description>
      </void-alert>
    </Show>
  );
}
