// SPDX-License-Identifier: Apache-2.0
import {
  AccountReportSchema,
  AllotUpdateUserPreferencesRequestSchema,
  fromWireJson,
  GetUserPreferencesResponseSchema,
  ListPoolsResponseSchema,
  toWireJsonString,
  UpdateUserPreferencesResponseSchema,
  UsageReportResponseSchema,
  type AccountReport,
  type AllotUpdateUserPreferencesRequest,
  type GetUserPreferencesResponse,
  type ListPoolsResponse,
  type UpdateUserPreferencesResponse,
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
  status(provider: string, account: string, signal: AbortSignal): Promise<AccountReport>;
  usage(query: URLSearchParams, signal: AbortSignal): Promise<UsageReportResponse>;
  /** The user's own; the service keeps them. */
  preferences(signal: AbortSignal): Promise<GetUserPreferencesResponse>;
  savePreferences(prefs: AllotUpdateUserPreferencesRequest, signal: AbortSignal): Promise<UpdateUserPreferencesResponse>;
}

/** To the service a "+" in a query is itself, not a space. */
const encode = (query: URLSearchParams) => query.toString().replaceAll('+', '%20');

/** Longer than any answer takes; a request that hangs is a lost connection. */
const TIMEOUT = 30_000;

export function createClient(apiBase: string): Client {
  const base = apiBase.replace(/\/+$/, '');

  async function ask(path: string, signal: AbortSignal, put?: string): Promise<unknown> {
    let response: Response;
    let text: string;
    try {
      response = await fetch(base + path, {
        headers: { Accept: 'application/json', ...(put === undefined ? {} : { 'Content-Type': 'application/json' }) },
        ...(put === undefined ? {} : { method: 'PUT', body: put }),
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
    pools: async (signal) => fromWireJson(ListPoolsResponseSchema, (await ask('/v1/pools', signal)) as never),
    status: async (provider, account, signal) =>
      fromWireJson(AccountReportSchema, (await ask(`/v1/status?${encode(new URLSearchParams({ provider, account }))}`, signal)) as never),
    usage: async (query, signal) =>
      fromWireJson(UsageReportResponseSchema, (await ask(`/v1/reports/usage?${encode(query)}`, signal)) as never),
    preferences: async (signal) => fromWireJson(GetUserPreferencesResponseSchema, (await ask('/v1/preferences', signal)) as never),
    savePreferences: async (prefs, signal) =>
      fromWireJson(
        UpdateUserPreferencesResponseSchema,
        (await ask('/v1/preferences', signal, toWireJsonString(AllotUpdateUserPreferencesRequestSchema, prefs))) as never,
      ),
  };
}
