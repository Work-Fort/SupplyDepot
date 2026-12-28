// SPDX-License-Identifier: Apache-2.0
import {
  fromWireJson,
  ListPoolsResponseSchema,
  UsageReportResponseSchema,
  type ListPoolsResponse,
  type UsageReportResponse,
} from '@workfort/proto';

/** An answer that isn't the one asked for. Its status is 0 when none came at all. */
export class APIError extends Error {
  constructor(
    readonly status: number,
    message: string,
  ) {
    super(message);
    this.name = 'APIError';
  }

  /** The service said nothing about the question, so what it said before may still hold. */
  get unreachable(): boolean {
    return this.status === 0 || this.status >= 500;
  }
}

export interface Client {
  pools(signal: AbortSignal): Promise<ListPoolsResponse>;
  usage(query: URLSearchParams, signal: AbortSignal): Promise<UsageReportResponse>;
}

/** Longer than any answer takes; a request that hangs is a lost connection. */
const TIMEOUT = 30_000;

export function createClient(apiBase: string): Client {
  const base = apiBase.replace(/\/+$/, '');

  async function get(path: string, signal: AbortSignal): Promise<unknown> {
    let response: Response;
    let text: string;
    try {
      response = await fetch(base + path, {
        headers: { Accept: 'application/json' },
        credentials: 'same-origin', // Scope's proxy signs the user in
        signal: AbortSignal.any([signal, AbortSignal.timeout(TIMEOUT)]),
      });
      text = await response.text();
    } catch (err) {
      throw new APIError(0, err instanceof Error ? err.message : 'no answer');
    }
    let body: unknown;
    try {
      body = JSON.parse(text);
    } catch {
      throw new APIError(response.ok ? 502 : response.status, response.statusText || 'the answer is not JSON');
    }
    if (!response.ok) {
      const error = (body as { error?: unknown } | null)?.error;
      throw new APIError(response.status, typeof error === 'string' ? error : response.statusText);
    }
    return body;
  }

  return {
    pools: async (signal) => fromWireJson(ListPoolsResponseSchema, (await get('/v1/pools', signal)) as never),
    usage: async (query, signal) =>
      fromWireJson(UsageReportResponseSchema, (await get(`/v1/reports/usage?${query}`, signal)) as never),
  };
}
