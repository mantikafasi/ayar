<script lang="ts">
  import { login, type Me } from '../lib/api'
  import { passkeysSupported, signInWithPasskey, PasskeyCancelled } from '../lib/passkey'
  import Icon from '../components/Icon.svelte'
  import Logo from '../components/Logo.svelte'

  let { onlogin }: { onlogin: (m: Me) => void } = $props()
  let username = $state('')
  let password = $state('')
  let error = $state('')
  let busy = $state(false)

  async function submit(e: SubmitEvent) {
    e.preventDefault()
    busy = true
    error = ''
    try {
      onlogin(await login(username, password))
    } catch (err: any) {
      error = err.message
    } finally {
      busy = false
    }
  }

  async function withPasskey() {
    busy = true
    error = ''
    try {
      onlogin(await signInWithPasskey())
    } catch (err: any) {
      if (!(err instanceof PasskeyCancelled)) error = err.message
    } finally {
      busy = false
    }
  }
</script>

<div class="login-wrap">
  <div class="login">
    <span class="brand"><Logo size={30} />Ayar</span>
    <div class="card">
      <h1>Sign in</h1>
      {#if passkeysSupported()}
        <button class="w-full" type="button" onclick={withPasskey} disabled={busy}><Icon name="key" />Sign in with a passkey</button>
        <div class="divider">or</div>
      {/if}
      <form onsubmit={submit}>
        <label class="stack"><span class="lbl">Username</span>
          <input bind:value={username} autocomplete="username" required />
        </label>
        <label class="stack"><span class="lbl">Password</span>
          <input type="password" bind:value={password} autocomplete="current-password" required />
        </label>
        {#if error}<p class="error">{error}</p>{/if}
        <button class="primary" disabled={busy}>Sign in</button>
      </form>
    </div>
  </div>
</div>
