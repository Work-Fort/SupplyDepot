// SPDX-License-Identifier: Apache-2.0
import { fromWireJson, UsageReportKeySchema } from '@workfort/proto';
import { describe, expect, it } from 'vitest';
import { drill, parsePlace, placeHref, reportQuery, START, upTo, type Report } from '../src/route';

const key = (json: object) => fromWireJson(UsageReportKeySchema, json as never);

/** Follows the rows with these keys down from everything. */
function down(...keys: object[]): Report {
  return keys.reduce((r: Report, k) => drill(r, key(k))!, START);
}

describe('reports', () => {
  it('goes from the team down to the hours of one day', () => {
    const steps = [
      [{ flow_team_id: 'tm_1' }, 'flow_project_id'],
      [{ flow_project_id: 'prj_1' }, 'flow_instance_id'],
      [{ flow_instance_id: 'ins_1' }, 'agent_id'],
      [{ agent_id: 'agt_1' }, 'flow_worker_run_id'],
      [{ flow_worker_run_id: 'run_1' }, 'account'],
      [{ account: { provider: 'claude', account: 'a+b' } }, 'model'],
      [{ model: 'm' }, 'day'],
      [{ day_start: '2026-12-27T00:00:00Z' }, 'hour'],
    ] as const;
    let r = START;
    for (const [k, by] of steps) {
      r = drill(r, key(k))!;
      expect(r.by).toBe(by);
    }
    expect(r.range).toEqual({ day: '2026-12-27' });
    expect(Object.fromEntries(reportQuery(r, 0, 50, 't'))).toEqual({
      start: '2026-12-27T00:00:00.000Z',
      end: '2026-12-28T00:00:00.000Z',
      group_by: 'USAGE_GROUP_BY_HOUR',
      page_size: '50',
      page_token: 't',
      flow_team_id: 'tm_1',
      flow_project_id: 'prj_1',
      flow_instance_id: 'ins_1',
      agent_id: 'agt_1',
      flow_worker_run_id: 'run_1',
      provider: 'claude',
      account: 'a+b',
      model: 'm',
    });
    expect(parsePlace(placeHref('home', { view: 'usage', report: r }))).toEqual({ view: 'usage', report: r });
  });

  it('has nothing below unattributed usage, since no filter selects it', () => {
    expect(drill(START, key({ unattributed: true }))).toBeUndefined();
    expect(drill({ ...START, by: 'hour' }, key({ hour_start: '2026-12-27T01:00:00Z' }))).toBeUndefined();
  });

  it('skips the levels that are chosen already', () => {
    const byRun: Report = { ...down({ flow_team_id: 'tm_1' }), by: 'flow_worker_run_id' };
    const run = drill(byRun, key({ flow_worker_run_id: 'run_1' }))!;
    expect(drill({ ...run, by: 'agent_id' }, key({ agent_id: 'agt_1' }))!.by).toBe('account');
  });

  it('puts an account in the place of its provider', () => {
    const provider = drill({ ...START, by: 'provider' }, key({ provider: 'claude' }))!;
    expect(provider.by).toBe('account');
    const account = drill(provider, key({ account: { provider: 'claude', account: 'a' } }))!;
    expect(account.steps).toEqual([{ filter: 'account', value: 'a', provider: 'claude' }]);
  });

  it('goes back up', () => {
    const r = down({ flow_team_id: 'tm_1' }, { flow_project_id: 'prj_1' });
    expect(upTo(r, 1)).toEqual({ ...START, steps: r.steps.slice(0, 1), by: 'flow_project_id' });
    expect(upTo(r, 0)).toEqual(START);
  });

  it('ignores what an address can not mean', () => {
    expect(parsePlace(undefined)).toEqual({ view: 'plan' });
    expect(parsePlace('/quotas?account=a')).toEqual({ view: 'plan' });
    expect(parsePlace('/forts/home/quotas/usage?by=x&range=9y&day=2026-13-45&account=a&toString=1')).toEqual({ view: 'usage', report: START });
  });
});

describe('places', () => {
  it.each([
    ['/forts/home/quotas', { view: 'plan' }],
    ['/forts/home/quotas?provider=claude&account=a+b%2Bc', { view: 'plan', provider: 'claude', account: 'a b+c' }],
    ['/forts/home/quotas/pools', { view: 'pools' }],
  ] as const)('has %s for an address', (address, place) => {
    expect(parsePlace(address)).toEqual(place);
    expect(placeHref('home', place)).toBe(address);
  });
});
