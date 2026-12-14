<script lang="ts">
  import { onMount } from 'svelte'
  import { me, logout, setUnauthorizedHandler, type Me } from './lib/api'
  import { startEvents, stopEvents } from './lib/events'
  import { route, go } from './lib/router.svelte'
  import { session, apps, loadApps, wireApps, isAdmin } from './lib/state.svelte'
  import Login from './pages/Login.svelte'
  import AppList from './pages/AppList.svelte'
  import NewApp from './pages/NewApp.svelte'
  import AppPage from './pages/AppPage.svelte'
  import Users from './pages/Users.svelte'
  import Notifications from './pages/Notifications.svelte'
  import Backup from './pages/Backup.svelte'
  import Account from './pages/Account.svelte'
  import Icon from './components/Icon.svelte'
  import Logo from './components/Logo.svelte'
  import Overlays from './components/Overlays.svelte'

  let loading = $state(true)
  let menuOpen = $state(false)

  function signedIn(m: Me) {
    session.me = m
    startEvents()
    wireApps()
    loadApps()
  }

  onMount(async () => {
    setUnauthorizedHandler(() => {
      session.me = null
      stopEvents()
    })
    const m = await me()
    if (m) signedIn(m)
    loading = false
  })

  async function signOut() {
    await logout()
    stopEvents()
    session.me = null
    apps.list = null
    go('/')
  }

  // Close the mobile menu after navigating.
  $effect(() => {
    route.parts
    menuOpen = false
  })

  const page = $derived(route.parts[0] ?? '')
</script>

{#if loading}
  <div class="login-wrap"><p class="faint">Loading…</p></div>
{:else if !session.me}
  <Login onlogin={signedIn} />
{:else}
  <div class="shell" class:open={menuOpen}>
    <header class="topbar">
      <button class="sq" onclick={() => (menuOpen = !menuOpen)} aria-label="Menu" aria-expanded={menuOpen}><Icon name="menu" /></button>
      <a class="brand" href="#/"><Logo />Ayar</a>
    </header>
    <aside class="sidebar">
      <div class="side-head"><a class="brand" href="#/"><Logo />Ayar</a></div>
      <div class="side-scroll">
        <nav class="nav">
          <a href="#/" class:active={page === ''}><Icon name="apps" />Apps</a>
          {#if isAdmin()}
            <a href="#/users" class:active={page === 'users'}><Icon name="users" />Users</a>
            <a href="#/notifications" class:active={page === 'notifications'}><Icon name="bell" />Notifications</a>
            <a href="#/backup" class:active={page === 'backup'}><Icon name="database" />Backup</a>
          {/if}
          <a href="#/account" class:active={page === 'account'}><Icon name="account" />Account</a>
        </nav>
        <div class="nav-label">Apps</div>
        <nav class="nav">
          {#each apps.list ?? [] as a (a.slug)}
            <a href={'#/apps/' + encodeURIComponent(a.slug)} class:active={page === 'apps' && route.parts[1] === a.slug}>
              <span class="dot" class:on={a.online > 0} title={a.online > 0 ? 'online' : 'offline'}></span>
              <span class="grow">{a.name}</span>
            </a>
          {/each}
          {#if apps.list?.length === 0}<span class="none">none</span>{/if}
          {#if isAdmin()}
            <a href="#/new" class:active={page === 'new'}><Icon name="plus" />New app</a>
          {/if}
        </nav>
      </div>
      <div class="side-foot">
        <span class="avatar" aria-hidden="true">{session.me.user.slice(0, 1)}</span>
        <div class="who"><strong>{session.me.user}</strong><span>{session.me.role}</span></div>
        <button onclick={signOut} aria-label="Sign out"><Icon name="logout" />Sign out</button>
      </div>
    </aside>
    <main>
      {#if page === 'new'}
        <NewApp publicUrl={session.me.public_url} />
      {:else if page === 'users' && isAdmin()}
        <Users />
      {:else if page === 'notifications' && isAdmin()}
        <Notifications />
      {:else if page === 'backup' && isAdmin()}
        <Backup />
      {:else if page === 'account'}
        <Account />
      {:else if page === 'apps' && route.parts[1]}
        {#key route.parts[1]}
          <AppPage slug={route.parts[1]} tab={route.parts[2] ?? 'settings'} sub={route.parts[3]} publicUrl={session.me.public_url} />
        {/key}
      {:else}
        <AppList />
      {/if}
    </main>
  </div>
{/if}
<Overlays />
