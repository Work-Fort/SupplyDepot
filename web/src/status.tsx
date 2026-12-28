// SPDX-License-Identifier: Apache-2.0
// Two things can be wrong with what is on screen, and they are told apart: the
// service can't be reached (Connection), or it can, but has heard nothing new
// from the machines (the "Stale" badges of the views).
import { Show } from 'solid-js';
import { clock } from './format';
import type { Answer } from './query';

export function Connection(props: { answer: Answer<unknown>; reload: () => void; retries?: boolean }) {
  const lost = () => props.answer.error?.unreachable === true;
  return (
    <>
      <div class="depot-row">
        <Show when={props.answer.at > 0 || lost()}>
          <void-status-dot status={lost() ? 'offline' : 'online'} aria-label={lost() ? 'Disconnected' : 'Connected'} />
          <span class="depot-muted">{lost() ? 'Disconnected' : `Received ${clock(props.answer.at)}`}</span>
        </Show>
        <void-button size="sm" variant="ghost" disabled={props.answer.loading} onClick={() => props.reload()}>
          Refresh
        </void-button>
      </div>
      <Show when={lost()}>
        <void-alert color="error" data-kind="connection">
          <void-alert-title>Supply Depot can't be reached</void-alert-title>
          <void-alert-description>
            {props.answer.data === undefined
              ? 'There is nothing to show yet.'
              : `This is what it said at ${clock(props.answer.at)}. It may have changed since.`}
            {props.retries ? ' Trying again by itself.' : ''} ({props.answer.error!.message})
          </void-alert-description>
        </void-alert>
      </Show>
    </>
  );
}

/** Why the service refused. */
export function Refusal(props: { answer: Answer<unknown>; forbidden: string }) {
  const error = () => (props.answer.error?.unreachable ? undefined : props.answer.error);
  return (
    <Show when={error()}>
      <void-alert color="warning" data-kind="refusal">
        <void-alert-title>{error()!.status === 403 ? 'No permission' : error()!.status === 401 ? 'Not signed in' : 'Not possible'}</void-alert-title>
        <void-alert-description>{error()!.status === 403 ? props.forbidden : error()!.message}</void-alert-description>
      </void-alert>
    </Show>
  );
}
