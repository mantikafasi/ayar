<script lang="ts">
  import { onMount } from 'svelte'
  import { api, setSession, type Me } from '../lib/api'
  import { timeAgo } from '../lib/format'
  import { addPasskey, passkeysSupported, PasskeyCancelled } from '../lib/passkey'
  import { session } from '../lib/state.svelte'
  import { ask, toast } from '../lib/ui.svelte'
  import type { Passkey, Token } from '../lib/types'
  import Icon from '../components/Icon.svelte'

  let passkeys = $state<Passkey[] | null>(null)
  let tokens = $state<Token[] | null>(null)
  let newToken = $state<{ name: string; token: string } | null>(null)

  let pw = $state({ current: '', next: '', again: '' })
  let pwError = $state('')
  let pwBusy = $state(false)
  let pkBusy = $state(false)

  async function loadPasskeys() {
    passkeys = await api<Passkey[]>('GET', '/me/passkeys').catch(() => [])
  }
  async function loadTokens() {
    tokens = await api<Token[]>('GET', '/me/tokens').catch(() => [])
  }
  onMount(() => {
    loadPasskeys()
    loadTokens()
  })

  async function changePassword(e: SubmitEvent) {
    e.preventDefault()
    pwError = ''
    if (pw.next !== pw.again) {
      pwError = 'The two new passwords are different.'
      return
    }
    pwBusy = true
    try {
      const m = await api<Me>('POST', '/me/password', { current: pw.current, new: pw.next })
      setSession(m)
      session.me = m
      pw = { current: '', next: '', again: '' }
      toast('Password changed. Other devices were signed out.')
    } catch (err: any) {
      pwError = err.message
    } finally {
      pwBusy = false
    }
  }

  async function newPasskey() {
    const name = await ask({
      title: 'Add a passkey',
      body: 'Your browser or device asks you to confirm.',
      confirm: 'Continue',
      input: { label: 'Name', placeholder: 'e.g. MacBook, iPhone, YubiKey', value: guessDevice() },
    })
    if (name === null) return
    pkBusy = true
    try {
      await addPasskey(name.trim())
      toast('Passkey added')
      loadPasskeys()
    } catch (err: any) {
      if (!(err instanceof PasskeyCancelled)) toast(err.message || 'That passkey could not be added', 'error')
    } finally {
      pkBusy = false
    }
  }

  function guessDevice(): string {
    const ua = navigator.userAgent
    if (/iPhone/.test(ua)) return 'iPhone'
    if (/iPad/.test(ua)) return 'iPad'
    if (/Android/.test(ua)) return 'Android'
    if (/Mac OS X/.test(ua)) return 'Mac'
    if (/Windows/.test(ua)) return 'Windows'
    if (/Linux/.test(ua)) return 'Linux'
    return ''
  }

  async function removePasskey(p: Passkey) {
    const ok = await ask({ title: `Remove “${p.name}”?`, body: 'You will no longer be able to sign in with it.', confirm: 'Remove', danger: true })
    if (!ok) return
    try {
      await api('DELETE', '/me/passkeys/' + encodeURIComponent(p.id))
      toast('Passkey removed')
      loadPasskeys()
    } catch (err: any) {
      toast(err.message, 'error')
    }
  }

  async function createToken() {
    const name = await ask({
      title: 'New API token',
      body: 'A token acts as you on the dashboard API, with your access.',
      confirm: 'Create token',
      input: { label: 'Name', placeholder: 'e.g. deploy script' },
    })
    if (name === null) return
    try {
      const r = await api<{ id: number; token: string }>('POST', '/me/tokens', { name: name.trim() || 'token' })
      newToken = { name: name.trim() || 'token', token: r.token }
      loadTokens()
    } catch (err: any) {
      toast(err.message, 'error')
    }
  }

  async function removeToken(t: Token) {
    const ok = await ask({ title: `Revoke “${t.name}”?`, body: 'Anything using this token stops working at once.', confirm: 'Revoke', danger: true })
    if (!ok) return
    try {
      await api('DELETE', '/me/tokens/' + t.id)
      toast('Token revoked')
      loadTokens()
    } catch (err: any) {
      toast(err.message, 'error')
    }
  }

  async function copy(s: string) {
    await navigator.clipboard?.writeText(s)
    toast('Copied')
  }

  const base = $derived(session.me?.public_url || location.origin)
</script>

<div class="page-head">
  <div>
    <h1>Account</h1>
    <div class="sub">Signed in as {session.me?.user} ({session.me?.role})</div>
  </div>
</div>

<div class="card flush">
  <div class="card-head">
    <h2>Passkeys</h2>
    {#if passkeysSupported()}
      <button onclick={newPasskey} disabled={pkBusy}><Icon name="plus" />Add passkey</button>
    {/if}
  </div>
  {#if !passkeysSupported()}
    <div class="empty"><Icon name="key" size={24} /><p>This browser does not support passkeys.</p></div>
  {:else if passkeys === null}
    <p class="empty">Loading…</p>
  {:else if passkeys.length === 0}
    <div class="empty"><Icon name="key" size={24} /><p>No passkeys.</p></div>
  {:else}
    <table>
      <thead><tr><th>Name</th><th>Added</th><th>Last used</th><th></th></tr></thead>
      <tbody>
        {#each passkeys as p (p.id)}
          <tr>
            <td><strong>{p.name}</strong></td>
            <td class="muted">{timeAgo(p.created_at)}</td>
            <td class="muted">{p.last_used_at ? timeAgo(p.last_used_at) : 'never'}</td>
            <td class="end"><button class="danger" aria-label={`Remove ${p.name}`} onclick={() => removePasskey(p)}><Icon name="trash" />Remove</button></td>
          </tr>
        {/each}
      </tbody>
    </table>
  {/if}
</div>

<div class="card flush">
  <div class="card-head">
    <div><h2>API tokens</h2><div class="desc">For scripts; a token acts as you.</div></div>
    <button onclick={createToken}><Icon name="plus" />New token</button>
  </div>
  {#if newToken}
    <div class="notice success inset">
      <p><strong>{newToken.name}</strong>: shown once; copy it now.</p>
      <div class="row nowrap"><div class="keybox grow">{newToken.token}</div>
        <button onclick={() => copy(newToken!.token)}><Icon name="copy" />Copy</button><button onclick={() => (newToken = null)}>Done</button></div>
      <pre>curl -H "Authorization: Bearer $AYAR_TOKEN" {base}/ui/api/apps</pre>
    </div>
  {/if}
  {#if tokens === null}
    <p class="empty">Loading…</p>
  {:else if tokens.length === 0}
    <div class="empty"><Icon name="key" size={24} /><p>No tokens.</p></div>
  {:else}
    <table>
      <thead><tr><th>Name</th><th>Created</th><th>Last used</th><th></th></tr></thead>
      <tbody>
        {#each tokens as t (t.id)}
          <tr>
            <td><strong>{t.name}</strong></td>
            <td class="muted">{timeAgo(t.created_at)}</td>
            <td class="muted">{t.last_used_at ? timeAgo(t.last_used_at) : 'never'}</td>
            <td class="end"><button class="danger" aria-label={`Revoke ${t.name}`} onclick={() => removeToken(t)}><Icon name="trash" />Revoke</button></td>
          </tr>
        {/each}
      </tbody>
    </table>
  {/if}
</div>

<form class="card maxw-form" onsubmit={changePassword}>
  <div class="card-head"><h2>Password</h2></div>
  <div class="field">
    <div class="label"><label class="name" for="pw-cur">Current password</label></div>
    <div class="control"><input id="pw-cur" type="password" bind:value={pw.current} autocomplete="current-password" required /></div>
  </div>
  <div class="field">
    <div class="label"><label class="name" for="pw-new">New password</label></div>
    <div class="control"><input id="pw-new" type="password" bind:value={pw.next} autocomplete="new-password" minlength="8" required /></div>
  </div>
  <div class="field">
    <div class="label"><label class="name" for="pw-again">Repeat new password</label></div>
    <div class="control"><input id="pw-again" type="password" bind:value={pw.again} autocomplete="new-password" minlength="8" required /></div>
  </div>
  {#if pwError}<p class="error">{pwError}</p>{/if}
  <div class="card-foot"><button class="primary" disabled={pwBusy}>Change password</button></div>
</form>
