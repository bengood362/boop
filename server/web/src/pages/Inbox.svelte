<script lang="ts">
  import { api, LEVELS, type Event, type EventQuery, type Project } from '../lib/api'
  import { link, groupPath } from '../lib/router.svelte'
  import { relative, dayGroup, seenRange } from '../lib/format'
  import { LEVEL_LABEL } from '../lib/levels'
  import Card from '../lib/ui/Card.svelte'
  import Select from '../lib/ui/Select.svelte'
  import Button from '../lib/ui/Button.svelte'
  import LevelBadge from '../lib/ui/LevelBadge.svelte'
  import Empty from '../lib/ui/Empty.svelte'
  import Notice from '../lib/ui/Notice.svelte'
  import ProjectIcon from '../lib/ui/ProjectIcon.svelte'
  import { rowIn, reorder, soft, panel } from '../lib/motion'
  import Skeleton from '../lib/ui/Skeleton.svelte'

  let events = $state<Event[]>([])
  let projects = $state<Project[]>([])
  let cursor = $state<string | undefined>()
  let loading = $state(true)
  let loadingMore = $state(false)
  let error = $state('')
  let project = $state('')
  let level = $state('')
  const linked = typeof location !== 'undefined' ? new URLSearchParams(location.search).get('silenced') ?? '' : ''
  let silenced = $state(linked)
  // A link to the silenced events counts dismissed ones too.
  let archived = $state(linked ? '' : 'false')
  let moving = $state('')
  let shown: EventQuery = {} // filters of the rows on screen; the pickers may be ahead of them
  let picks = 0 // times the pickers changed; an answer for an earlier pick is dropped
  let moves = 0 // rows moved so far; tells load() that its answer is out of date
  let now = $state(new Date())
  // Collapse repeats of the same fingerprint into one row. Remembered per browser.
  let grouped = $state(readGrouped())

  function readGrouped(): boolean {
    try {
      return localStorage.getItem('boop.inbox.grouped') !== 'false'
    } catch {
      return true
    }
  }
  function setGrouped(v: boolean) {
    grouped = v
    try {
      localStorage.setItem('boop.inbox.grouped', String(v))
    } catch {
      /* private mode etc. */
    }
  }

  async function load(reset = true) {
    const pick = picks
    try {
      error = ''
      if (reset) loading = true
      else loadingMore = true
      const started = moves
      const row = reset ? { project, level, silenced, archived, grouped } : shown
      const page = await api.events({ ...row, before: reset ? undefined : cursor, limit: 50 })
      if (pick !== picks) return
      if (started !== moves) return await load(reset)
      // A refresh may have brought some of the next page already.
      events = reset ? page.events : [...events, ...page.events.filter((x) => !events.some((e) => e.id === x.id))]
      shown = row
      cursor = page.next_cursor
      now = new Date()
    } catch (e: any) {
      if (pick === picks) error = e.message
    } finally {
      if (pick === picks) loading = loadingMore = false
    }
  }

  async function move(e: Event) {
    moving = e.id
    try {
      const moved = await (e.archived ? api.unarchiveEvent : api.archiveEvent)(e.id, shown)
      moves++
      events = events.map((x) => (x.id === e.id ? { ...x, archived: moved.archived } : x)).filter((x) => !shown.archived || shown.archived === String(x.archived))
      error = ''
      if (events.length === 0 && cursor) load(true)
    } catch (err: any) {
      error = err.message
    } finally {
      moving = ''
    }
  }

  $effect(() => {
    project
    level
    silenced
    archived
    grouped
    picks++
    load(true)
  })
  $effect(() => {
    api.projects().then((r) => (projects = r.projects)).catch(() => {})
    const t = setInterval(() => load(true), 30_000)
    const tick = setInterval(() => (now = new Date()), 15_000)
    return () => {
      clearInterval(t)
      clearInterval(tick)
    }
  })

  const groups = $derived.by(() => {
    const out: { label: string; items: Event[] }[] = []
    for (const e of events) {
      const label = dayGroup(e.created_at, now)
      const g = out[out.length - 1]
      if (g && g.label === label) g.items.push(e)
      else out.push({ label, items: [e] })
    }
    return out
  })
</script>

<div class="stack">
  <div class="toolbar">
    <Select bind:value={archived} options={[{ value: 'false', label: 'Inbox' }, { value: 'true', label: 'Archive' }, { value: '', label: 'Both' }]} aria-label="View" style="padding-right: 24px" />
    <Select
      bind:value={project}
      options={[{ value: '', label: 'All projects' }, ...projects.map((p) => ({ value: p.id, label: p.name }))]}
      aria-label="Project"
    />
    <Select bind:value={level} options={[{ value: '', label: 'All levels' }, ...LEVELS.map((l) => ({ value: l, label: LEVEL_LABEL[l] }))]} aria-label="Level" />
    <Select bind:value={silenced} options={[{ value: '', label: 'Pushed and silenced' }, { value: 'true', label: 'Silenced only' }, { value: 'false', label: 'Pushed only' }]} aria-label="Silenced" />
    <label class="toggle caption">
      <input type="checkbox" checked={grouped} onchange={(e) => setGrouped((e.currentTarget as HTMLInputElement).checked)} />
      Group repeats
    </label>
    <Button variant="secondary" size="sm" style="margin-left: auto" onclick={() => load(true)} disabled={loading}>Refresh</Button>
  </div>

  {#if error}
    <div transition:panel><Notice tone="bad">{error}</Notice></div>
  {/if}

  <Card flush>
    {#if loading && events.length === 0}
      <div class="group">&nbsp;</div>
      <Skeleton rows={6} />
    {:else if events.length === 0}
      <Empty title={silenced === 'true' ? 'No silenced events' : archived === 'true' ? 'Nothing in the archive' : archived ? 'Nothing in the inbox' : 'No events yet'}>
        {#if archived === 'true'}
          Events you dismiss are kept here.
        {:else if projects.length === 0}
          <a href="/projects" onclick={link}>Create a project</a> to get an API key, then send your first boop.
        {:else}
          Send one with curl or a client, or use the test button in <a href="/settings" onclick={link}>settings</a>.
        {/if}
      </Empty>
    {:else}
      {#each groups as g, gi (g.label)}
        <div class="group" in:soft>{g.label}</div>
        {#each g.items as e, i (e.id)}
          {@const repeats = e.group && e.group.count > 1 ? e.group : null}
          <div class="item" in:rowIn={{ i: gi * 4 + i }} animate:reorder>
          <a class="ev" href={repeats ? groupPath(e.project_id, e.fingerprint) : `/events/${e.id}`} onclick={link}>
            <div class="proj">
              <ProjectIcon icon={e.project_icon} size={14} />
              <span>{e.project_name}</span>
            </div>
            <div class="main">
              <div class="title">
                <span class="t">{e.title}</span>
                {#if repeats}<span class="count" title="{repeats.count} occurrences of this fingerprint">×{repeats.count}</span>{/if}
              </div>
              {#if repeats}
                <div class="body seen">{seenRange(repeats.first_seen, repeats.last_seen, now)}</div>
              {:else if e.body}<div class="body">{e.body}</div>{/if}
            </div>
            <div class="lvl">
              <LevelBadge level={e.level} />
              {#if e.silenced}<span class="silenced caption">silenced</span>{/if}
              {#if e.archived && !archived}<span class="silenced caption">archived</span>{/if}
            </div>
            <div class="time" title={e.created_at}>{relative(e.created_at, now)}</div>
          </a>
          <button type="button" class="move" onclick={() => move(e)} disabled={moving === e.id} aria-label="{e.archived ? 'Put back' : 'Dismiss'} {e.title}">{e.archived ? 'Put back' : 'Dismiss'}</button>
          </div>
        {/each}
      {/each}
      {#if cursor}
        <div class="more">
          <Button variant="ghost" size="sm" onclick={() => load(false)} disabled={loading || loadingMore}>{loadingMore ? 'Loading' : 'Load more'}</Button>
        </div>
      {/if}
    {/if}
  </Card>
</div>

<style>
  .toolbar { display: flex; gap: var(--up-space-2); align-items: center; flex-wrap: wrap; }
  /* One line on wide screens: a long project name narrows its own picker instead of pushing Refresh down. */
  @media (min-width: 720px) {
    .toolbar { flex-wrap: nowrap; }
    .toolbar > :global(*) { flex: none; }
    .toolbar > :global(:nth-child(2)) { flex: 0 1 auto; min-width: 0; }
  }
  .group {
    font: var(--up-type-caption);
    color: var(--up-text-faint);
    padding: 10px var(--up-space-4) 6px;
    text-transform: none;
  }
  .item { display: flex; }
  .move { flex: none; padding: 0 var(--up-space-4); border: none; border-radius: var(--up-radius-control); background: none; cursor: pointer; font: var(--up-type-caption); color: var(--up-text-secondary); transition: background 120ms ease-out; }
  .move:hover:not(:disabled) { background: var(--up-bg-hover); color: var(--up-ink); }
  .move:disabled { color: var(--up-text-inactive); cursor: default; }
  .ev {
    flex: 1;
    min-width: 0;
    display: grid;
    grid-template-columns: 120px minmax(0, 1fr) 40px 64px;
    gap: var(--up-space-4);
    align-items: center;
    padding: 12px var(--up-space-4);
    border-radius: var(--up-radius-control);
    color: var(--up-ink);
    transition: background 120ms ease-out;
  }
  .ev:hover { background: var(--up-bg-hover); color: var(--up-ink); }
  .proj { font: var(--up-type-meta); color: var(--up-text-secondary); display: flex; gap: 6px; align-items: center; min-width: 0; }
  .proj span:last-child { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .main { min-width: 0; }
  .title { font: var(--up-type-row-title); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; display: flex; align-items: baseline; gap: 8px; min-width: 0; }
  .title .t { overflow: hidden; text-overflow: ellipsis; }
  .count { font: var(--up-type-small); color: var(--up-accent-hover); background: var(--up-accent-tint); border-radius: var(--up-radius-pill); padding: 1px 8px; flex: none; }
  .seen { color: var(--up-text-secondary); }
  .toggle { display: inline-flex; align-items: center; gap: 6px; color: var(--up-text-secondary); cursor: pointer; user-select: none; }
  .toggle input { accent-color: var(--up-accent); margin: 0; }
  .body { font: var(--up-type-meta); color: var(--up-text-muted); margin-top: 2px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .time { font: var(--up-type-caption); color: var(--up-text-muted); text-align: right; }
  .lvl { display: flex; flex-direction: column; align-items: flex-start; gap: 2px; min-width: 0; }
  .silenced { color: var(--up-text-inactive); }
  .more { display: flex; justify-content: center; padding: 10px 0 4px; }
  @media (max-width: 600px) {
    .ev { grid-template-columns: 1fr auto; grid-template-rows: auto auto; }
    .proj { grid-column: 1; grid-row: 1; }
    .time { grid-column: 2; grid-row: 1; }
    .main { grid-column: 1 / span 2; grid-row: 2; }
    .lvl { display: none; }
  }
</style>
