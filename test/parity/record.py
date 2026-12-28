#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Record what a real allot-hub answers, for TestParity to compare with.

usage: record.py SEED FIXTURE DATABASE COMMAND...

COMMAND runs allot-hub ("allot hub"), and must use DATABASE, which is made
anew. Everything recorded is made up from SEED: a month of usage of a few
accounts on three machines, their plans' readings with scheduled and early
resets, sessions that switch accounts, limits, budgets and aliases. The hub has
no clock but the real one, so each answer is kept with the time it was given.
"""

import datetime
import json
import pathlib
import random
import sqlite3
import subprocess
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

HOUR = 3600 * 1000
DAY = 24 * HOUR
seed, fixture, database = int(sys.argv[1]), pathlib.Path(sys.argv[2]), pathlib.Path(sys.argv[3])
command = sys.argv[4:]
rnd = random.Random(seed)
port = 18000 + seed
start = int(time.time() * 1000)

for suffix in ('', '-wal', '-shm'):
    pathlib.Path(str(database) + suffix).unlink(missing_ok=True)
key = subprocess.run([*command, 'key', 'add', 'recorder'], check=True, capture_output=True, text=True).stdout.split()[-1]


def call(method, target, body=None):
    request = urllib.request.Request(f'http://127.0.0.1:{port}{target}', method=method,
                                     data=None if body is None else json.dumps(body).encode(),
                                     headers={'Authorization': f'Bearer {key}', 'Content-Type': 'application/json'})
    try:
        with urllib.request.urlopen(request, timeout=30) as response:
            return response.status, json.load(response)
    except urllib.error.HTTPError as refusal:
        return refusal.code, json.load(refusal)


PROJECTS = ['atlas', 'beacon', 'cedar', 'delta', '/srv/work/ember', '/srv/work/ember/tools', 'fjord']
MODELS = {'claude': [('claude-opus', 'opus'), ('claude-sonnet', 'sonnet'), ('claude-haiku', 'haiku'),
                     ('claude-fable', 'fable'), ('claude-opus', 'opus-fast'), (None, None)],
          'agy': [('gemini-neon', 'gemini-neon'), ('gemini-argon', 'gemini-argon'), ('3p-opus', '3p-opus')],
          'openai-chatgpt': [('gpt', 'gpt'), (None, None)]}
WINDOWS = {'claude': [('weekly', 7 * DAY, ''), ('session', 5 * HOUR, ''), ('fable', 7 * DAY, 'fable')],
           'agy': [('agy.gemini.weekly', 7 * DAY, 'gemini'), ('agy.gemini.5h', 5 * HOUR, 'gemini'),
                   ('agy.other.weekly', 7 * DAY, '3p'), ('agy.other.5h', 5 * HOUR, '3p')]}
MACHINES = ['node-a', 'node-b', 'node-c']
# Each account: its provider, the name it is pushed under, when its use ended.
ACCOUNTS = [('claude', 'kim', 0), ('claude', 'lee', 0), ('claude', 'lee-laptop', 0), ('claude', 'stale', 20 * HOUR),
            ('agy', 'kim', 0), ('agy', 'mo+work', 2 * HOUR), ('openai-chatgpt', 'kim', 0), ('openai-chatgpt', 'lee', 0)]


def batches():
    machines = {name: dict(machine=name, messages=[], readings=[], limits=[]) for name in MACHINES}
    number = 0
    for provider, account, ended in ACCOUNTS:
        since = start - rnd.choice([6, 12, 33]) * DAY
        windows = {}
        rates = {name: rnd.uniform(3e-7, 3e-6) * (4 if length < DAY else 1) for name, length, _ in WINDOWS.get(provider, [])}
        at = since
        while at < start - ended:
            machine = rnd.choice(MACHINES)
            session = rnd.choice([None, '', *(f'{account}-{n}' for n in range(8))]) if rnd.random() < .1 else \
                f'{account}-{at // DAY % 5}'
            if provider == 'claude' and rnd.random() < .15:
                session = 'shared-' + str(at // DAY % 4)  # the sessions that switch accounts
            burst = at
            for _ in range(rnd.randint(1, 5)):
                burst += rnd.randint(1, 9) * 60000
                if burst >= start - ended:
                    break
                model, family = rnd.choice(MODELS[provider])
                number += 1
                m = dict(provider=provider, id=f'm{number}', ts=burst, project=rnd.choice(PROJECTS),
                         input=rnd.randint(0, 9000), output=rnd.randint(0, 20000), cw5m=rnd.randint(0, 40000),
                         cw1h=rnd.randint(0, 9000), cr=rnd.randint(0, 900000))
                m.update({name: value for name, value in (('model', model), ('family', family), ('session', session))
                          if value is not None})
                if rnd.random() < .85:
                    m['account'] = account
                machines[machine]['messages'].append(m)
                cost = m['input'] + 5 * m['output'] + 1.25 * m['cw5m'] + 2 * m['cw1h'] + .1 * m['cr']
                for name, length, counts in WINDOWS.get(provider, []):
                    if not (family or '').startswith(counts):
                        continue
                    used, resets = windows.get(name, (0, 0))
                    if burst >= resets:  # over, or the first
                        used, resets = 0, burst + length if not resets or length < DAY else resets + length
                    elif rnd.random() < .004:  # an early reset
                        used, resets = 0, burst + length
                    windows[name] = min(used + cost * rates[name], 100), resets
            for name, _, _ in WINDOWS.get(provider, []):
                if name in windows and rnd.random() < .8 and burst < start - ended:
                    used, resets = windows[name]
                    r = dict(provider=provider, ts=burst + 1000, window=name, percent=float(round(used)),
                             source=rnd.choice(['line', 'line', 'poll', 'limit']), resetsAt=resets,
                             session=session or '')
                    if rnd.random() < .9:
                        r['account'] = account
                    if rnd.random() < .04:
                        r['percent'] = float(rnd.randint(0, 100))  # a reading that can't be right
                    if rnd.random() < .03:
                        r['resetsAt'] = 0
                    machines[machine]['readings'].append(r)
            at = burst + int(rnd.expovariate(1 / (7 * HOUR)))
        if provider == 'openai-chatgpt':
            for ago in (30 * HOUR, rnd.randint(1, 8) * HOUR):
                machines[machine]['limits'].append(dict(
                    provider=provider, account=account, ts=start - ago, retryAt=start - ago + HOUR, session='s',
                    model='gpt', code='usage_limit_reached', resetsAt=rnd.choice([0, start - ago + 9 * HOUR])))
    return list(machines.values())


def settings():
    share = lambda: rnd.choice([2, 10, 25, 40, 80])
    budgets = dict(projects={name: {'weekly': share(), 'agy.gemini.weekly': share()} for name in PROJECTS[:4]},
                   reserve={'weekly': rnd.choice([10, 30, 60]), 'session': 20}, reserveUsers=['atlas'],
                   names={'beacon': 'Beacon'}, merges={'fjord': 'cedar', 'delta': 'fjord'}, mergeOrder=['fjord', 'delta'])
    budgets['projects']['atlas']['session'] = share()
    if rnd.random() < .5:
        budgets['default'] = {'weekly': share()}
    found = {'hub.aliases': {'lee-laptop': 'lee'}, 'budgets': budgets}
    if rnd.random() < .5:
        found['hub.token_caps'] = {'openai-chatgpt': [{'account': 'kim', 'windows': {'5h': 3000000, '7d': 90000000}}]}
    return {name: json.dumps(value) for name, value in found.items()} | (
        {'hub.fresh_for_ms': str(rnd.choice([1, 30]) * HOUR)} if rnd.random() < .4 else {})


def questions():
    plans = sorted({(provider, account) for provider, account, _ in ACCOUNTS if account != 'lee-laptop'})
    ask = []
    for provider, account in [*plans, ('claude', 'nobody'), ('nothing', 'kim')]:
        plan = urllib.parse.urlencode(dict(provider=provider, account=account))
        ask.append(('GET', '/v1/status?' + plan, None))
        for _ in range(8):
            more = {}
            if rnd.random() < .9:
                more['project'] = rnd.choice([*PROJECTS, '/srv/work/ember/deep/er', 'unheard-of'])
            if rnd.random() < .8:
                more['priority'] = rnd.choice(['low', 'normal', 'high', 'critical'])
            if rnd.random() < .5:
                more['group'] = rnd.choice(['fable', 'opus', 'gemini', '3p-opus', 'gpt'])
            ask.append(('GET', f'/v1/budget?{plan}&{urllib.parse.urlencode(more)}', None))
    for number in range(40):
        body = dict(candidates=[])
        for provider, account in rnd.sample([*plans, ('claude', 'nobody')], rnd.randint(1, 6)):
            c = dict(id=f'c{len(body["candidates"])}')
            where = dict(provider=provider, account=account)
            if rnd.random() < .4:
                where['group'] = rnd.choice(['fable', 'opus', 'gemini', '3p-opus'])
            c.update(where if rnd.random() < .5 else dict(allot=where))
            if rnd.random() < .1:
                c['tier'] = rnd.choice(['overflow', 'api'])
            body['candidates'].append(c)
        for name, values in (('priority', ['low', 'normal', 'high', 'critical']), ('project', PROJECTS),
                             ('strategy', ['drain_soonest_reset', 'sequential', 'balance']),
                             ('avoid_cold_start', [True, False, None])):
            if rnd.random() < .7:
                body[name] = rnd.choice(values)
        ask.append(('POST', '/v1/select', body))
    return ask


def recorded(method, target, body=None):
    """The answer, with a time that is in the same second as the hub's. A push
    counts differently the second time, so it is made once."""
    while True:
        before = call('GET', '/v1/pools')[1]['at']
        status, answer = call(method, target, body)
        after = call('GET', '/v1/pools')[1]['at']
        if before // 1000 == after // 1000 or target == '/v1/ingest':
            return dict(at=before, method=method, target=target, body=body, status=status, answer=answer)


hub = subprocess.Popen([*command, 'serve', '--listen', f'127.0.0.1:{port}'],
                       stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
try:
    for _ in range(100):
        try:
            call('GET', '/v1/health')
            break
        except OSError:
            time.sleep(.1)
    kept = settings()
    with sqlite3.connect(database, timeout=10) as db:
        db.executemany('INSERT OR REPLACE INTO settings(key, value) VALUES(?, ?)', kept.items())
    db.close()
    steps = []
    pushes = batches()
    # The last quarter comes after the first questions, so that what reports
    # remember between questions counts too.
    late = []
    for push in pushes:
        cut = len(push['messages']) * 3 // 4
        late.append(dict(push, messages=push['messages'][cut:], readings=[], limits=[]))
        push['messages'] = push['messages'][:cut]
    for push in [*pushes, pushes[0]]:
        steps.append(recorded('POST', '/v1/ingest', push))
    asked = questions()
    pools = lambda: (lambda answer: dict(at=answer['at'], method='GET', target='/v1/pools', body=None, status=200,
                                         answer=answer))(call('GET', '/v1/pools')[1])
    steps.append(pools())
    steps += [recorded(*question) for question in asked[::2]]
    # A correction by the machine that sent a response, and one by another.
    fix = [dict(m, project='beacon', account=m.get('account', 'kim')) for m in pushes[0]['messages'][-20:]]
    steps.append(recorded('POST', '/v1/ingest', dict(machine=pushes[0]['machine'], messages=fix)))
    steps.append(recorded('POST', '/v1/ingest', dict(machine='node-z', messages=fix)))
    steps += [recorded('POST', '/v1/ingest', push) for push in late]
    steps.append(pools())
    steps += [recorded(*question) for question in asked]
finally:
    hub.terminate()
    hub.wait(10)
fixture.write_text(json.dumps(dict(settings=kept, steps=steps), separators=(',', ':'), sort_keys=True) + '\n')
print(fixture, len(steps), 'steps', datetime.timedelta(milliseconds=time.time() * 1000 - start))
