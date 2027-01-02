// SPDX-License-Identifier: Apache-2.0
import { describe, expect, it } from 'vitest';
import { accessed, STORAGE } from './storage';

const BANNED = /\b(?:localStorage|sessionStorage|indexedDB|caches|cookieStore|openDatabase)\b|\bdocument\s*(?:\??\.\s*|(?:\?\.)?\[\s*['"`])cookie\b/;

const files = import.meta.glob<string>(['../src/**/*', '../index.html'], { query: '?raw', import: 'default', eager: true, exhaustive: true });

describe('browser storage', () => {
  it('is named nowhere in the source', () => {
    for (const file of ['../index.html', '../src/app.css', '../src/client.ts', '../src/target.tsx']) expect(files[file], file).toBeTruthy();
    const found = Object.entries(files).flatMap(([file, text]) =>
      text.split('\n').flatMap((line, i) => (BANNED.test(line) ? [`${file}:${i + 1}: ${line.trim()}`] : [])),
    );
    expect(found).toEqual([]);
  });

  it.each([
    ...STORAGE.flatMap((name) => [`window.${name}`, `globalThis['${name}']`, `${name}.x()`]),
    'document.cookie = "a=b"',
    'document?.cookie',
    "document['cookie']",
  ])('is found in %s', (code) => {
    expect(code).toMatch(BANNED);
  });

  it.each([
    ...STORAGE.flatMap((name) => [
      [`window.${name}`, name, (): unknown => Reflect.get(window, name)] as const,
      [`globalThis.${name}`, name, (): unknown => Reflect.get(globalThis, name)] as const,
      [`defaultView.${name}`, name, (): unknown => Reflect.get(document.defaultView!, name)] as const,
    ]),
    ['document.cookie', 'cookie', (): unknown => document.cookie] as const,
    ['document.cookie =', 'cookie', (): unknown => (document.cookie = 'a=b')] as const,
  ])('throws when a test reaches %s', (_, name, use) => {
    expect(use).toThrow(`${name} is browser storage`);
    // Recorded too, for code that catches the error. Taken out, as it is meant here.
    expect(accessed.splice(0)).toEqual([name]);
  });
});
