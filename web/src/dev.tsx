// SPDX-License-Identifier: Apache-2.0
// The UI without Scope, for `pnpm dev`. Scope otherwise brings the theme and
// the components. ?theme=light|dark sets the theme.
import '@voidable/theme';
import '@voidable/ui';
import { mount } from './index';

const theme = new URLSearchParams(window.location.search).get('theme');
if (theme) document.documentElement.setAttribute('data-theme', theme);

const { pathname, search } = window.location;
mount(document.getElementById('root')!, {
  apiBase: '',
  connected: true,
  route: pathname.startsWith('/quotas') ? pathname + search : '/quotas',
});
