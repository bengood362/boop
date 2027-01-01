<script lang="ts">
  import { api } from '../api'
  import { currentWebPushSubscription, rememberedSubscription, subscribeBrowser, webPushEnvironment } from '../web-push'
  import Button from './Button.svelte'
  import Notice from './Notice.svelte'
  import StatusDot from './StatusDot.svelte'

  // `prompt` is the reminder shown above every page on a phone or installed app.
  // It disappears once this device is set up. Browsers only ask for permission
  // after a tap, so there has to be something to tap.
  let { onchange, prompt = false }: { onchange?: () => void; prompt?: boolean } = $props()

  type PushState = 'checking' | 'insecure' | 'unsupported' | 'needs_install' | 'available' | 'enabled' | 'denied'
  let pushState = $state<PushState>('checking')
  let publicKey = $state('')
  let busy = $state(false)
  let error = $state('')
  let justEnabled = $state(false)
  const environment = webPushEnvironment()
  const visible = $derived(!prompt || ((environment.ios || environment.installed) && pushState !== 'checking' && (pushState !== 'enabled' || justEnabled)))

  /** Looks at this device again, such as after it was removed from the list. */
  export async function inspect() {
    error = ''
    justEnabled = false
    // Browsers hide the push APIs on plain http, and installing would not help.
    if (window.isSecureContext === false) {
      pushState = 'insecure'
      return
    }
    // Safari on iPhone hides the push APIs until Boop is on the Home Screen, so
    // this has to come before the support check.
    if (environment.ios && !environment.installed) {
      pushState = 'needs_install'
      return
    }
    if (!environment.supported) {
      pushState = 'unsupported'
      return
    }
    try {
      const [config, known, subscription] = await Promise.all([api.webPushConfig(), api.webPushSubscriptions(), currentWebPushSubscription()])
      publicKey = config.public_key
      if (!config.enabled || !config.public_key) {
        pushState = 'unsupported'
      } else if (subscription && known.subscriptions.some((s) => s.id === rememberedSubscription.get())) {
        pushState = 'enabled'
      } else if (Notification.permission === 'denied') {
        pushState = 'denied'
      } else {
        pushState = 'available'
      }
    } catch (cause) {
      error = cause instanceof Error ? cause.message : 'Could not inspect Web Push.'
      pushState = 'available'
    }
  }

  $effect(() => {
    void inspect()
  })

  async function enable() {
    busy = true
    error = ''
    try {
      const subscription = await subscribeBrowser(publicKey)
      const json = subscription.toJSON()
      if (!json.endpoint || !json.keys?.p256dh || !json.keys.auth) throw new Error('The browser returned an incomplete push subscription.')
      const saved = await api.subscribeWebPush({
        endpoint: json.endpoint,
        keys: { p256dh: json.keys.p256dh, auth: json.keys.auth },
        name: environment.ios ? 'iPhone Home Screen' : environment.installed ? 'Installed web app' : 'Web browser',
      })
      rememberedSubscription.set(saved.id)
      pushState = 'enabled'
      justEnabled = true
      onchange?.()
    } catch (cause) {
      error = cause instanceof Error ? cause.message : 'Could not enable Web Push.'
      if (Notification.permission === 'denied') pushState = 'denied'
    } finally {
      busy = false
    }
  }

  async function disable() {
    busy = true
    error = ''
    try {
      const subscription = await currentWebPushSubscription()
      if (subscription) {
        await api.unsubscribeWebPush(subscription.endpoint)
        await subscription.unsubscribe()
      }
      rememberedSubscription.clear()
      pushState = 'available'
      onchange?.()
    } catch (cause) {
      error = cause instanceof Error ? cause.message : 'Could not disable Web Push.'
    } finally {
      busy = false
    }
  }
</script>

{#if visible}
<div class="control" class:prompt>
  {#if pushState === 'checking'}
    <span class="muted">Checking this browser…</span>
  {:else if pushState === 'enabled'}
    <div class="row spread">
      <StatusDot tone="ok">Notifications enabled on this device</StatusDot>
      {#if !prompt}<Button variant="secondary" size="sm" onclick={disable} disabled={busy}>{busy ? 'Disabling' : 'Disable'}</Button>{/if}
    </div>
  {:else if pushState === 'needs_install'}
    <Notice tone="info">To get notifications on this iPhone, add Boop to the Home Screen first: in Safari, choose Share → Add to Home Screen. Then open Boop from the new icon and tap Enable notifications.</Notice>
  {:else if pushState === 'insecure'}
    <Notice tone="warn">Notifications need HTTPS. Open Boop at its https:// address to turn them on.</Notice>
  {:else if pushState === 'denied'}
    <Notice tone="warn">Notifications are blocked. Allow them for Boop in {environment.ios ? 'iPhone Settings → Notifications' : "this browser's site settings"}, then reload this page.</Notice>
  {:else if pushState === 'unsupported'}
    <Notice tone="warn">{environment.ios ? 'This iPhone cannot receive web notifications. Update it to iOS 16.4 or newer.' : 'This browser cannot receive notifications. Try Chrome, Edge, Firefox or Safari.'}</Notice>
  {:else}
    <div class="row spread">
      <span class="secondary">Receive Boop alerts as system notifications on this device.</span>
      <Button onclick={enable} disabled={busy || !publicKey}>{busy ? 'Enabling' : 'Enable notifications'}</Button>
    </div>
  {/if}
  {#if error}<Notice tone="bad">{error}</Notice>{/if}
</div>
{/if}

<style>
  .control { display: flex; flex-direction: column; gap: 12px; }
  .prompt { margin-bottom: var(--up-space-5); padding: 14px 16px; border-radius: var(--up-radius-tooltip); box-shadow: var(--up-ring-inset); }
  .spread { justify-content: space-between; flex-wrap: wrap; }
</style>
