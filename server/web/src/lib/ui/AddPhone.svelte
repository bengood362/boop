<script lang="ts">
  // How to get Boop onto a phone. Shown on another screen, so the address is a
  // QR code the phone's camera can open.
  import Notice from './Notice.svelte'
  import QR from './QR.svelte'

  let { address }: { address: string } = $props()
  const https = $derived(address.startsWith('https://'))
</script>

{#if !https}
  <Notice tone="warn">
    Phones only allow notifications from an HTTPS address, and Boop's address is <span class="mono">{address}</span>. Put Boop behind an HTTPS proxy, such as <span class="mono">tailscale serve</span>, then set BOOP_BASE_URL to that address and restart.
  </Notice>
{/if}
<div class="add">
  <ol>
    <li>On your iPhone (iOS 16.4 or newer), open {#if https}<span class="mono addr">{address}</span>{:else}that address{/if} in Safari.</li>
    <li>Choose Share → Add to Home Screen.</li>
    <li>Open Boop from the new icon and sign in again if asked.</li>
    <li>Tap Enable notifications.</li>
  </ol>
  {#if https}<QR data={address} size={132} />{/if}
</div>
<p class="caption muted">On Android, open the address in Chrome and tap Enable notifications.</p>

<style>
  .add { display: flex; gap: var(--up-space-5); align-items: flex-start; justify-content: space-between; margin: 12px 0; }
  ol { font: var(--up-type-meta); color: var(--up-text-secondary); line-height: 1.8; padding-left: 20px; margin: 0; min-width: 0; }
  .addr { overflow-wrap: anywhere; }
  @media (max-width: 600px) {
    .add { flex-direction: column; }
  }
</style>
