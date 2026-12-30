// SPDX-License-Identifier: Apache-2.0
import type { JSX } from '@solidjs/web';
import { For } from 'solid-js';

export interface Action {
  id: string;
  label: string;
  run: () => void;
  disabled?: boolean;
}

/**
 * The controls of a view on one line. No line holds more than four controls at
 * any width: at most three go here, and the others are actions of the menu.
 */
export function Toolbar(props: { actions: Action[]; children?: JSX.Element }) {
  const onSelect = (el: HTMLElement) =>
    el.addEventListener('void-select', (e) => {
      const { value } = (e as CustomEvent<{ value: string }>).detail;
      props.actions.find((a) => a.id === value)?.run();
    });
  return (
    <void-actions class="depot-toolbar">
      {props.children}
      <void-dropdown-menu align="end" ref={onSelect}>
        <void-dropdown-menu-trigger>
          <void-button size="sm" variant="ghost" aria-label="More actions">
            <svg viewBox="0 0 16 16" width="16" height="16" fill="currentColor" aria-hidden="true">
              <circle cx="3" cy="8" r="1.5" />
              <circle cx="8" cy="8" r="1.5" />
              <circle cx="13" cy="8" r="1.5" />
            </svg>
          </void-button>
        </void-dropdown-menu-trigger>
        <void-dropdown-menu-content>
          <For each={props.actions} keyed={(a: Action) => a.id}>
            {(action) => (
              <void-dropdown-menu-item value={action().id} disabled={action().disabled}>
                {action().label}
              </void-dropdown-menu-item>
            )}
          </For>
        </void-dropdown-menu-content>
      </void-dropdown-menu>
    </void-actions>
  );
}
