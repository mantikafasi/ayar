<script lang="ts">
  import { onMount } from 'svelte'
  import { api } from '../lib/api'
  import { onEvent } from '../lib/events'
  import { timeAgo } from '../lib/format'
  import { session, apps } from '../lib/state.svelte'
  import { ask, toast } from '../lib/ui.svelte'
  import type { Access, User } from '../lib/types'
  import Icon from '../components/Icon.svelte'

  let users = $state<User[] | null>(null)
  let error = $state('')
  let editing = $state<number | null>(null)
  let creating = $state(false)

  // Draft for the user being edited or created.
  let draft = $state<{ username: string; password: string; role: 'admin' | 'user'; access: Record<string, Access | ''> }>(
    { username: '', password: '', role: 'user', access: {} },
  )
  let busy = $state(false)
  let formError = $state('')

  async function load() {
    try {
      users = await api<User[]>('GET', '/users')
      error = ''
    } catch (e: any) {
      error = e.message
    }
  }

  onMount(() => {
    load()
    return onEvent((e) => {
      if (e.type === 'users') load()
    })
  })

  function startCreate() {
    editing = null
    creating = true
    formError = ''
    draft = { username: '', password: '', role: 'user', access: {} }
  }

  function startEdit(u: User) {
    creating = false
    editing = u.id
    formError = ''
    draft = { username: u.username, password: '', role: u.role, access: { ...u.access } }
  }

  function close() {
    creating = false
    editing = null
  }

  const accessBody = () =>
    Object.fromEntries(Object.entries(draft.access).filter(([, v]) => v)) as Record<string, Access>

  async function create(e: SubmitEvent) {
    e.preventDefault()
    busy = true
    formError = ''
    try {
      await api('POST', '/users', { username: draft.username.trim(), password: draft.password, role: draft.role, access: accessBody() })
      toast(`Added ${draft.username.trim()}`)
      close()
      load()
    } catch (err: any) {
      formError = err.message
    } finally {
      busy = false
    }
  }

  async function saveEdit(u: User) {
    busy = true
    formError = ''
    try {
      if (draft.role !== u.role) await api('PATCH', `/users/${u.id}`, { role: draft.role })
      await api('PUT', `/users/${u.id}/access`, accessBody())
      toast(`Saved ${u.username}`)
      close()
      load()
    } catch (err: any) {
      formError = err.message
    } finally {
      busy = false
    }
  }

  async function resetPassword(u: User) {
    const pw = await ask({
      title: `New password for ${u.username}`,
      body: 'They will be signed out everywhere and use this password next time.',
      confirm: 'Set password',
      input: { label: 'New password (at least 8 characters)', type: 'password' },
    })
    if (pw === null) return
    try {
      await api('PATCH', `/users/${u.id}`, { password: pw })
      toast('Password changed')
    } catch (err: any) {
      toast(err.message, 'error')
    }
  }

  async function remove(u: User) {
    const ok = await ask({
      title: `Delete ${u.username}?`,
      body: 'Their sessions, passkeys and API tokens are removed too. Settings history keeps their name.',
      confirm: 'Delete user',
      danger: true,
    })
    if (!ok) return
    try {
      await api('DELETE', `/users/${u.id}`)
      toast(`Deleted ${u.username}`)
      close()
      load()
    } catch (err: any) {
      toast(err.message, 'error')
    }
  }

  function summary(u: User): string {
    if (u.role === 'admin') return 'All apps'
    const n = Object.keys(u.access).length
    return n === 0 ? 'No apps' : `${n} app${n === 1 ? '' : 's'}`
  }
</script>

{#snippet accessEditor()}
  {#if draft.role === 'admin'}
    <p class="muted">Admins can see and manage every app, add apps and manage users.</p>
  {:else if (apps.list ?? []).length === 0}
    <p class="muted">No apps yet.</p>
  {:else}
    <table class="access">
      <thead><tr><th>App</th><th>Access</th></tr></thead>
      <tbody>
        {#each apps.list ?? [] as a (a.slug)}
          <tr>
            <td><strong>{a.name}</strong> <span class="mono faint">{a.slug}</span></td>
            <td>
              <select bind:value={draft.access[a.slug]} aria-label={`Access to ${a.name}`}>
                <option value={undefined}>No access</option>
                <option value="view">View</option>
                <option value="edit">Edit settings</option>
                <option value="manage">Manage</option>
              </select>
            </td>
          </tr>
        {/each}
      </tbody>
    </table>
    <p class="help">View: settings, stats, alerts and history. Edit: also settings, overrides and actions. Manage: also alert rules, key, schema and deleting the app.</p>
  {/if}
{/snippet}

<div class="page-head">
  <div>
    <h1>Users</h1>
    {#if users}<div class="sub">{users.length} user{users.length === 1 ? '' : 's'}</div>{/if}
  </div>
  {#if !creating}<button class="primary" onclick={startCreate}><Icon name="plus" />New user</button>{/if}
</div>

{#if creating}
  <form class="card" onsubmit={create}>
    <div class="card-head"><h2>New user</h2></div>
    <div class="stack-row">
      <label class="stack grow"><span class="lbl">Username</span>
        <input bind:value={draft.username} autocomplete="off" required /></label>
      <label class="stack grow"><span class="lbl">Password</span>
        <input type="password" bind:value={draft.password} autocomplete="new-password" minlength="8" required /></label>
      <label class="stack"><span class="lbl">Role</span>
        <select bind:value={draft.role}><option value="user">User</option><option value="admin">Admin</option></select></label>
    </div>
    <h3>App access</h3>
    {@render accessEditor()}
    {#if formError}<p class="error">{formError}</p>{/if}
    <div class="card-foot">
      <button class="primary" disabled={busy}>Add user</button>
      <button type="button" onclick={close}>Cancel</button>
    </div>
  </form>
{/if}

{#if error}<p class="error">{error}</p>{/if}
{#if users === null}
  <p class="muted">Loading…</p>
{:else}
  <div class="card flush table-wrap">
    <table>
      <thead><tr><th>User</th><th>Role</th><th>Apps</th><th class="num">Passkeys</th><th>Added</th><th></th></tr></thead>
      <tbody>
        {#each users as u (u.id)}
          <tr>
            <td>
              <strong>{u.username}</strong>
              {#if u.id === session.me?.id}<span class="faint">(you)</span>{/if}
            </td>
            <td><span class="badge" class:accent={u.role === 'admin'}>{u.role}</span></td>
            <td class="muted">{summary(u)}</td>
            <td class="num muted">{u.passkeys || '—'}</td>
            <td class="muted">{timeAgo(u.created_at)}</td>
            <td class="end">
              <button onclick={() => (editing === u.id ? close() : startEdit(u))}>{#if editing !== u.id}<Icon name="edit" />{/if}{editing === u.id ? 'Close' : 'Edit'}</button>
            </td>
          </tr>
          {#if editing === u.id}
            <tr class="editing">
              <td colspan="6">
                <div class="stack-row">
                  <label class="stack"><span class="lbl">Role</span>
                    <select bind:value={draft.role}><option value="user">User</option><option value="admin">Admin</option></select></label>
                  <span class="grow"></span>
                  <button type="button" onclick={() => resetPassword(u)}><Icon name="key" />Reset password</button>
                  {#if u.id !== session.me?.id}
                    <button type="button" class="danger" onclick={() => remove(u)}><Icon name="trash" />Delete</button>
                  {/if}
                </div>
                <h3>App access</h3>
                {@render accessEditor()}
                {#if formError}<p class="error">{formError}</p>{/if}
                <div class="row actions-row">
                  <button class="primary" disabled={busy} onclick={() => saveEdit(u)}>Save changes</button>
                  <button onclick={close}>Cancel</button>
                </div>
              </td>
            </tr>
          {/if}
        {/each}
      </tbody>
    </table>
  </div>
{/if}
