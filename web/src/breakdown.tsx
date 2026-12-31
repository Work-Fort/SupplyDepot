// SPDX-License-Identifier: Apache-2.0
// Who used a window of a plan: the donut, the ranked list, and the one selected in them.
import type { QuotaPool, ReportWindow, TokenTotals } from '@workfort/proto';
import { createMemo, createSignal, createUniqueId, For, Show } from 'solid-js';
import { capital, day, exact, percent, setPercent, short } from './format';
import { Link } from './nav';
import { resets, type PlanWindow } from './plan';
import { usageOf } from './route';

export interface Project {
  path: string;
  name: string;
  /** Percent of the window. */
  used: number;
  budget: number | undefined;
  /** "none", "ok", "near" or "over". */
  state: string;
  reserveUser: boolean;
  /** 0 when it isn't known. */
  lastActive: number;
  byModel: Record<string, TokenTotals>;
}

/** Projects with a colour and a row of their own; the others are one group. */
const TOP = 6;

interface Row {
  id: string;
  name: string;
  used: number;
  /** The segment of the donut that it is, or is in. */
  segment: string;
  /** One project, the projects of the group, or none. */
  projects: Project[];
  project?: Project;
  /** In the group. */
  child?: boolean;
}

const OTHER = 'other';
const ELSEWHERE = 'elsewhere';
const LEFT = 'left';

const total = (projects: Project[]) => projects.reduce((sum, p) => sum + p.used, 0);
const rowOf = (project: Project, segment: string, child?: boolean): Row => ({
  id: `project:${project.path}`,
  name: project.name,
  used: project.used,
  segment,
  projects: [project],
  project,
  child,
});

export function Breakdown(props: { window: PlanWindow; projects: Project[]; models: ReportWindow | undefined; pool: QuotaPool; now: number }) {
  const [open, setOpen] = createSignal(false);
  const [chosen, setChosen] = createSignal('');
  // The pointer shows a row without choosing it.
  const [pointed, setPointed] = createSignal('');

  const used = () => props.window.used ?? 0;
  const left = () => Math.max(0, 100 - used());
  const rows = createMemo(() => {
    const top = props.projects.slice(0, TOP);
    const rest = props.projects.slice(TOP);
    const list = top.map((p, i) => rowOf(p, String(i + 1)));
    if (rest.length > 0) {
      list.push({ id: OTHER, name: 'Other projects', used: total(rest), segment: OTHER, projects: rest });
      if (open()) list.push(...rest.map((p) => rowOf(p, OTHER, true)));
    }
    if (props.window.elsewhere > 0) list.push({ id: ELSEWHERE, name: 'Elsewhere', used: props.window.elsewhere, segment: ELSEWHERE, projects: [] });
    list.push({ id: LEFT, name: 'Left', used: left(), segment: LEFT, projects: [] });
    return list;
  });
  const current = createMemo(() => rows().find((r) => r.id === chosen()) ?? rows()[0]!);
  const selected = createMemo(() => rows().find((r) => r.id === pointed()) ?? current());

  const choose = (id: string) => {
    setPointed('');
    setChosen(id);
  };
  const toggle = (to: boolean) => {
    setOpen(to);
    choose(OTHER);
  };

  return (
    <>
      <div class="depot-stage">
        <div class="depot-share">
          <span data-void-type="label">{props.window.label}</span>
          <Donut
            rows={rows().filter((r) => !r.child)}
            window={props.window}
            selected={selected()}
            onChoose={choose}
            onPoint={setPointed}
          />
          <div class="depot-caption">
            <strong>{percent(used())} used</strong>
            <span class="depot-muted">
              {percent(left())} left
              {resets(props.window, props.now) ? ` · ${resets(props.window, props.now)}` : ''}
            </span>
          </div>
        </div>
        <Ranking
          label={props.window.label}
          rows={rows()}
          current={current()}
          selected={selected()}
          open={open()}
          onChoose={choose}
          onPoint={setPointed}
          onToggle={toggle}
        />
      </div>
      <Detail row={selected()} window={props.window} models={props.models} pool={props.pool} />
    </>
  );
}

const RADIUS = 80;
const WIDTH = 22;
/** Between two segments, in percent of the ring. */
const GAP = 0.6;

interface Arc {
  segment: string;
  /** The row that it selects. */
  row: string;
  from: number;
  length: number;
}

function Donut(props: { rows: Row[]; window: PlanWindow; selected: Row; onChoose: (id: string) => void; onPoint: (id: string) => void }) {
  const hatch = createUniqueId();
  const arcs = createMemo(() => {
    // What is held back is a part of what is left, at the end of the ring.
    const parts = props.rows.flatMap((r) => {
      if (r.id !== LEFT) return [{ segment: r.segment, row: r.id, value: r.used }];
      const held = Math.min(props.window.reserve, r.used);
      return [
        { segment: LEFT, row: LEFT, value: r.used - held },
        { segment: 'reserve', row: LEFT, value: held },
      ];
    });
    const all = parts.reduce((sum, p) => sum + p.value, 0) || 1;
    let from = 0;
    return parts
      .map((p): Arc => {
        const arc = { segment: p.segment, row: p.row, from, length: (p.value / all) * 100 };
        from += arc.length;
        return arc;
      })
      .filter((a) => a.length > 0);
  });
  const ring = (arc: Arc) => {
    const gap = arcs().length > 1 ? GAP : 0;
    const length = Math.max(arc.length - gap, 0.2);
    // The space is longer than the ring, so that the dash doesn't start again at its end.
    return { 'stroke-dasharray': `${length} 200`, 'stroke-dashoffset': String(-arc.from) };
  };
  return (
    <div class="depot-donut">
      <svg viewBox="0 0 200 200" role="img" aria-label={`${props.window.label}: ${percent(props.window.used ?? 0)} used`}>
        <defs>
          <pattern id={hatch} width="5" height="5" patternUnits="userSpaceOnUse" patternTransform="rotate(45)">
            <rect class="depot-hatch-ground" width="5" height="5" />
            <rect class="depot-hatch-line" width="1.5" height="5" />
          </pattern>
        </defs>
        <g transform="rotate(-90 100 100)" fill="none" onMouseLeave={() => props.onPoint('')}>
          <For each={arcs()} keyed={(a: Arc) => a.segment}>
            {(arc) => (
              <>
                <circle
                  class="depot-arc"
                  data-segment={arc().segment}
                  data-selected={arc().row === props.selected.segment || arc().segment === props.selected.segment ? '' : undefined}
                  cx="100"
                  cy="100"
                  r={RADIUS}
                  pathLength="100"
                  stroke-width={WIDTH}
                  style={arc().segment === 'reserve' ? { stroke: `url(#${hatch})` } : undefined}
                  {...ring(arc())}
                  onClick={() => props.onChoose(arc().row)}
                  onMouseEnter={() => props.onPoint(arc().row)}
                />
                <Show when={arc().row === props.selected.segment || arc().segment === props.selected.segment}>
                  <circle class="depot-arc-ring" cx="100" cy="100" r={RADIUS + WIDTH / 2 + 4} pathLength="100" stroke-width="2" {...ring(arc())} />
                </Show>
              </>
            )}
          </For>
        </g>
      </svg>
      <div class="depot-readout">
        <strong>
          {props.selected.id === LEFT ? '' : '~'}
          {percent(props.selected.used)}
        </strong>
        <span title={props.selected.name}>{props.selected.name}</span>
      </div>
    </div>
  );
}

function Ranking(props: {
  label: string;
  rows: Row[];
  /** Where the keyboard is. */
  current: Row;
  selected: Row;
  open: boolean;
  onChoose: (id: string) => void;
  onPoint: (id: string) => void;
  onToggle: (open: boolean) => void;
}) {
  const id = createUniqueId();
  let list!: HTMLDivElement;
  const at = () => props.rows.findIndex((r) => r.id === props.current.id);
  const move = (to: number) => {
    const index = Math.max(0, Math.min(props.rows.length - 1, to));
    props.onChoose(props.rows[index]!.id);
    list.children[index]?.scrollIntoView?.({ block: 'nearest' });
  };
  const click = (row: Row) => (row.id === OTHER ? props.onToggle(!props.open) : props.onChoose(row.id));
  const onKeyDown = (e: KeyboardEvent) => {
    if (e.metaKey || e.ctrlKey || e.altKey) return;
    const row = props.current;
    const act = {
      ArrowDown: () => move(at() + 1),
      ArrowUp: () => move(at() - 1),
      Home: () => move(0),
      End: () => move(props.rows.length - 1),
      Enter: () => click(row),
      ' ': () => click(row),
      ArrowRight: () => row.id === OTHER && props.onToggle(true),
      ArrowLeft: () => (row.id === OTHER || row.child) && props.onToggle(false),
    }[e.key];
    if (!act) return;
    e.preventDefault();
    act();
  };
  return (
    <div
      class="depot-ranking"
      role="tree"
      tabindex="0"
      aria-label={props.label}
      aria-activedescendant={`${id}-${at()}`}
      ref={list}
      onKeyDown={onKeyDown}
      onMouseLeave={() => props.onPoint('')}
    >
      <For each={props.rows} keyed={(r: Row) => r.id}>
        {(row, i) => (
          <div
            class="depot-row"
            role="treeitem"
            id={`${id}-${i()}`}
            aria-level={row().child ? 2 : 1}
            aria-expanded={row().id === OTHER ? (props.open ? 'true' : 'false') : undefined}
            aria-selected={row().id === props.selected.id ? 'true' : 'false'}
            data-state={row().project?.state}
            data-segment={row().segment}
            onClick={() => click(row())}
            onMouseEnter={() => props.onPoint(row().id)}
          >
            <span class="depot-swatch" aria-hidden="true" />
            <span class="depot-name" title={row().project?.path}>
              <Show when={row().id === OTHER}>
                <svg class="depot-chevron" viewBox="0 0 10 10" width="10" height="10" fill="currentColor" aria-hidden="true">
                  <path d={props.open ? 'M1 3h8L5 8z' : 'M3 1v8l5-4z'} />
                </svg>
              </Show>
              {row().name}
            </span>
            <span class="depot-figure">
              {row().id === LEFT ? '' : '~'}
              {percent(row().used)}
            </span>
            <span class="depot-budget depot-muted">{row().project?.budget !== undefined ? `/ ${setPercent(row().project!.budget!)}` : ''}</span>
          </div>
        )}
      </For>
    </div>
  );
}

interface ModelRow {
  model: string;
  output: bigint;
  input: bigint;
  cacheWrite: bigint;
  cacheRead: bigint;
}

function modelsOf(projects: Project[]): ModelRow[] {
  const all = new Map<string, ModelRow>();
  for (const p of projects) {
    for (const [model, t] of Object.entries(p.byModel)) {
      const row = all.get(model) ?? { model, output: 0n, input: 0n, cacheWrite: 0n, cacheRead: 0n };
      row.output += t.output;
      row.input += t.input;
      row.cacheWrite += t.cacheWrite5m + t.cacheWrite1h;
      row.cacheRead += t.cacheRead;
      all.set(model, row);
    }
  }
  return [...all.values()].sort((a, b) => Number(b.output - a.output) || a.model.localeCompare(b.model));
}

const TOKENS = [
  ['Output', 'output'],
  ['Input', 'input'],
  ['Cache write', 'cacheWrite'],
  ['Cache read', 'cacheRead'],
] as const;

function Detail(props: { row: Row; window: PlanWindow; models: ReportWindow | undefined; pool: QuotaPool }) {
  const project = () => props.row.project;
  const models = createMemo(() => modelsOf(props.row.projects));
  // The service counts models in the primary window only.
  const other = () => props.models && props.models.id !== props.window.id && models().length > 0 && capital(props.models.label || props.models.id);
  return (
    <div class="depot-detail">
      <Show
        when={props.row.id !== LEFT}
        fallback={
          <div class="depot-facts">
            <strong>Remaining quota</strong>
            <span class="depot-muted">
              {percent(props.row.used)} left in {props.window.label}
            </span>
          </div>
        }
      >
        <div class="depot-facts">
          <strong>{props.row.name}</strong>
          <Show when={project()?.budget !== undefined}>
            <span class="depot-muted">
              Budget · {props.window.label} {setPercent(project()!.budget!)}
            </span>
          </Show>
          <Show when={project()?.reserveUser}>
            <void-badge size="sm" variant="outline">
              Reserve user
            </void-badge>
          </Show>
          <Show when={project()?.lastActive}>{(at) => <span class="depot-muted">Last active {day(at())}</span>}</Show>
          <Link to={usageOf(props.pool)}>View usage</Link>
        </div>
        <div class="depot-models">
          <Show when={other()}>{(label) => <span data-void-type="label">{label()}</span>}</Show>
          <Show when={models().length > 0} fallback={<p class="depot-muted">No model breakdown yet.</p>}>
            <void-table compact scrollable sticky-column aria-label={props.row.name}>
              <table>
                <thead>
                  <tr>
                    <th>Model</th>
                    <For each={TOKENS}>{([name]) => <th data-align="end">{name}</th>}</For>
                  </tr>
                </thead>
                <tbody>
                  <For each={models()} keyed={(m: ModelRow) => m.model}>
                    {(m) => (
                      <tr>
                        <td>{m().model}</td>
                        <For each={TOKENS}>
                          {([, of]) => (
                            <td data-align="end" title={exact(m()[of])}>
                              {short(m()[of])}
                            </td>
                          )}
                        </For>
                      </tr>
                    )}
                  </For>
                </tbody>
              </table>
            </void-table>
          </Show>
        </div>
      </Show>
    </div>
  );
}
