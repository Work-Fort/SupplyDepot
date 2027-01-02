// SPDX-License-Identifier: Apache-2.0
// Nothing is kept in the browser: a WebView may lose it at any time, and it
// doesn't follow the user to another device. Preferences go to the service.
// Vitest sets this trap up before every test file.
import { afterEach } from 'vitest';

export const STORAGE = ['localStorage', 'sessionStorage', 'indexedDB', 'caches', 'cookieStore', 'openDatabase'] as const;

/** What was accessed since the last test. Code that catches the trap's error is still found by it. */
export const accessed: string[] = [];

function trap(target: object, name: string) {
  const refuse = (): never => {
    accessed.push(name);
    throw new Error(`${name} is browser storage, which the UI must not use`);
  };
  // Not enumerable, as Lit copies all that is.
  Object.defineProperty(target, name, { configurable: true, enumerable: false, get: refuse, set: refuse });
}

// In Vitest `window` is Node's global object, and not the document's own window.
for (const target of new Set<object>([globalThis, window, document.defaultView!])) {
  for (const name of STORAGE) trap(target, name);
}
trap(document, 'cookie');

afterEach(() => {
  const names = accessed.splice(0);
  if (names.length > 0) throw new Error(`browser storage was used: ${names.join(', ')}`);
});
