<script lang="ts">
  import { api, type Status, type ProjectCreated } from '../lib/api'
  import { router } from '../lib/router.svelte'
  import Card from '../lib/ui/Card.svelte'
  import Button from '../lib/ui/Button.svelte'
  import Input from '../lib/ui/Input.svelte'
  import CodeBlock from '../lib/ui/CodeBlock.svelte'
  import StatusDot from '../lib/ui/StatusDot.svelte'
  import Notice from '../lib/ui/Notice.svelte'
  import Devices from './Devices.svelte'
  import { fly } from 'svelte/transition'
  import { cubicOut } from 'svelte/easing'
  import { dur, panel } from '../lib/motion'
  import AddPhone from '../lib/ui/AddPhone.svelte'
  import WebPushControl from '../lib/ui/WebPushControl.svelte'
  import { nativeState, plural, readyDevices, testOutcome, type Outcome } from '../lib/push'
  import { webPushEnvironment } from '../lib/web-push'

  let { onfinished, onpushchange }: { onfinished: () => void; onpushchange?: () => void } = $props()

  const STEPS = ['Server', 'Notifications', 'First project', 'Test Boop']
  const { ios } = webPushEnvironment()
  let step = $state(0)
  let status = $state<Status | null>(null)
  let error = $state('')
  let projectName = $state('')
  let created = $state<ProjectCreated | null>(null)
  let testing = $state(false)
  let outcome = $state<Outcome[]>([])
  const ready = $derived(status ? readyDevices(status) : 0)
  const native = $derived(status ? nativeState(status) : 'off')

  async function refresh() {
    try {
      status = await api.status()
    } catch (e: any) {
      error = e.message
    }
  }
  $effect(() => {
    refresh()
    // The phone is set up on another screen; show it here as soon as it is ready.
    if (step !== 1) return
    const t = setInterval(refresh, 3000)
    return () => clearInterval(t)
  })

  function pushChanged() {
    refresh()
    onpushchange?.()
  }

  async function createProject() {
    if (!projectName.trim()) return
    try {
      created = await api.createProject({ name: projectName.trim() })
      await refresh()
    } catch (e: any) {
      error = e.message
    }
  }

  async function sendTest() {
    testing = true
    outcome = []
    try {
      const r = await api.test()
      await refresh()
      outcome = testOutcome(r, ready)
    } catch (e: any) {
      outcome = [{ tone: 'bad', text: e.message }]
    } finally {
      testing = false
    }
  }

  async function finish() {
    try {
      await api.updateSettings({ setup_completed: true })
      onfinished()
      router.navigate('/', true)
    } catch (e: any) {
      error = e.message
    }
  }

  const origin = typeof location !== 'undefined' ? location.origin : ''
</script>

<div class="setup">
  <div class="hero">
    <h1>Welcome to Boop</h1>
    <p class="secondary">A few steps to your first push notification.</p>
  </div>

  <ol class="steps">
    {#each STEPS as s, i (s)}
      <li class:done={i < step} class:active={i === step}><button type="button" onclick={() => (step = i)}><span class="num">{i + 1}</span>{s}</button></li>
    {/each}
  </ol>

  <!-- The Notifications step has the full control. -->
  {#if step !== 1}<WebPushControl prompt onchange={pushChanged} />{/if}

  {#if error}<div transition:panel><Notice tone="bad">{error}</Notice></div>{/if}

  {#key step}
  <div in:fly={{ x: 12, duration: dur(180), easing: cubicOut }} class="step-body">
  {#if step === 0}
    <Card title="Server">
      <div class="facts">
        <div><span class="k">Server</span><StatusDot tone="ok">Running</StatusDot></div>
        <div><span class="k">Database</span>{#if status?.database === 'ok'}<StatusDot tone="ok">Healthy</StatusDot>{:else}<StatusDot tone="bad">{status?.database ?? 'checking'}</StatusDot>{/if}</div>
        <div><span class="k">Database path</span><span class="mono">{status?.database_path ?? '—'}</span></div>
        <div><span class="k">Base URL</span><span class="mono">{status?.base_url ?? '—'}</span></div>
        <div><span class="k">Version</span><span>{status?.version ?? '—'}</span></div>
      </div>
      <p class="lead secondary" style="margin-top: 16px">Your phone must be able to reach the base URL over HTTPS. If it shows a local address, put Boop behind an HTTPS proxy and set BOOP_BASE_URL to that address.</p>
      <p class="lead secondary">Back up by copying the database file. It includes the identity your devices trust, so a restored copy keeps notifying them.{#if native !== 'off'} Back up your APNs key separately.{/if}</p>
    </Card>
  {:else if step === 1}
    <Card title={ios ? 'Notifications on this iPhone' : 'Get notifications on your phone'}>
      {#if ios}
        <WebPushControl onchange={pushChanged} />
      {:else}
        <p class="lead secondary" style="margin: 0 0 12px">Boop reaches your phone as a web app on its Home Screen. There is nothing to buy or build.</p>
        <AddPhone address={status?.base_url ?? origin} />
      {/if}
      <div style="margin-top: 16px">
        {#if ready > 0}
          <StatusDot tone="ok">{plural(ready, 'device has', 'devices have')} notifications on</StatusDot>
        {:else}
          <StatusDot tone="muted">No device has notifications on yet</StatusDot>
        {/if}
      </div>
    </Card>
    {#if !ios}
      <Card title="Also notify this browser">
        <WebPushControl onchange={pushChanged} />
      </Card>
    {/if}
    {#if native === 'off'}
      <p class="caption muted">There is also an optional native iOS app that you build yourself with a paid Apple Developer account. Set it up later in Settings if you want it.</p>
    {:else}
      <Devices embedded onpaired={refresh} />
    {/if}
  {:else if step === 2}
    <Card title="First project">
      {#if created}
        <p class="lead secondary">Copy this API key now. It is shown once.</p>
        <CodeBlock code={created.api_key} />
        <p class="lead muted" style="margin-top: 16px">Send an event:</p>
        <CodeBlock code={`curl ${origin}/api/v1/events \\\n  -H "Authorization: Bearer ${created.api_key}" \\\n  -H "Content-Type: application/json" \\\n  -d '{"title": "Deploy complete", "level": "success"}'`} />
      {:else if (status?.projects ?? 0) > 0}
        <p class="lead secondary">You already have {status?.projects} project{status?.projects === 1 ? '' : 's'}. Manage them from the Projects tab after setup.</p>
      {:else}
        <p class="lead secondary">Projects group events and each has its own API key. Name it after the app or system that will send events.</p>
        <form
          class="row"
          style="margin-top: 12px"
          onsubmit={(e) => {
            e.preventDefault()
            createProject()
          }}
        >
          <Input bind:value={projectName} placeholder="e.g. Uini" aria-label="Project name" style="width: 240px" />
          <Button type="submit" disabled={!projectName.trim()}>Create project</Button>
        </form>
      {/if}
    </Card>
  {:else}
    <Card title="Test Boop">
      <p class="lead secondary">Creates a test event and sends it to every device with notifications on.</p>
      <div class="row" style="margin-top: 12px">
        <Button onclick={sendTest} disabled={testing || (status?.projects ?? 0) === 0}>{testing ? 'Sending' : 'Send test notification'}</Button>
        {#if (status?.projects ?? 0) === 0}<span class="muted">Create a project first.</span>{/if}
      </div>
      {#if outcome.length > 0}
        <div class="outcome" transition:panel>
          {#each outcome as o, i (i)}<Notice tone={o.tone}>{o.text}</Notice>{/each}
        </div>
      {/if}
    </Card>
  {/if}
  </div>
  {/key}

  <div class="nav">
    <Button variant="secondary" onclick={() => (step = Math.max(0, step - 1))} disabled={step === 0}>Back</Button>
    <span class="spacer"></span>
    <Button variant="ghost" onclick={finish}>Skip setup</Button>
    {#if step < STEPS.length - 1}
      <Button onclick={() => (step = step + 1)}>Next</Button>
    {:else}
      <Button onclick={finish}>Finish</Button>
    {/if}
  </div>
</div>

<style>
  .setup { display: flex; flex-direction: column; gap: var(--up-space-5); }
  .step-body { display: flex; flex-direction: column; gap: var(--up-space-5); }
  .hero { padding: var(--up-space-6) 0 0; display: flex; flex-direction: column; gap: 6px; }
  h1 { font: var(--up-type-metric); letter-spacing: -0.01em; }
  .hero p { font: var(--up-type-status-line); }
  .steps { list-style: none; margin: 0; padding: 0; display: flex; gap: var(--up-space-5); border-bottom: 1px solid var(--up-border-hairline); overflow-x: auto; }
  .steps button { background: none; border: none; cursor: pointer; padding: 0 0 10px; font: var(--up-type-ui); color: var(--up-text-muted); display: inline-flex; gap: 8px; align-items: center; white-space: nowrap; }
  .steps .active button { color: var(--up-ink); box-shadow: inset 0 -2px 0 var(--up-accent); }
  .steps .done button { color: var(--up-text-secondary); }
  .num { width: 18px; height: 18px; border-radius: 50%; background: var(--up-bg-hover); box-shadow: var(--up-ring-inset); font: var(--up-type-caption); display: inline-flex; align-items: center; justify-content: center; }
  .active .num { background: var(--up-accent); color: var(--up-text-on-accent); box-shadow: none; }
  .done .num { background: var(--up-operational); }
  .facts { display: grid; grid-template-columns: 1fr 1fr; gap: 12px 24px; }
  .facts > div { display: flex; flex-direction: column; gap: 3px; font: var(--up-type-meta); min-width: 0; }
  .facts span:last-child { overflow: hidden; text-overflow: ellipsis; }
  .k { font: var(--up-type-caption); color: var(--up-text-muted); }
  .lead { font: var(--up-type-meta); line-height: 1.6; margin-top: 8px; }
  .setup > :global(.prompt) { margin-bottom: 0; } /* the gap spaces it here */
  .outcome { display: flex; flex-direction: column; gap: 8px; margin-top: 16px; }
  .nav { display: flex; gap: var(--up-space-3); align-items: center; }
  .spacer { flex: 1; }
</style>
