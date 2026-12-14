<script lang="ts">
  import { download } from '../lib/api'
  import { toast } from '../lib/ui.svelte'
  import Icon from '../components/Icon.svelte'

  let busy = $state(false)

  async function get() {
    busy = true
    try {
      const n = await download('/admin/backup', 'ayar-backup.db')
      toast(`Backup downloaded (${n < 1024 * 1024 ? Math.max(1, Math.round(n / 1024)) + ' KB' : (n / 1024 / 1024).toFixed(1) + ' MB'})`)
    } catch (e: any) {
      toast(e.message, 'error')
    } finally {
      busy = false
    }
  }
</script>

<div class="page-head">
  <div>
    <h1>Backup</h1>
    <div class="sub">A copy of the database, taken while the server runs.</div>
  </div>
</div>

<div class="card">
  <div class="card-head">
    <h2><Icon name="database" />Database</h2>
    <button class="primary" disabled={busy} onclick={get}><Icon name="download" />{busy ? 'Preparing…' : 'Download backup'}</button>
  </div>
  <p>One SQLite file with apps, settings and history, overrides, users, stats, alert rules and channels.</p>
  <div class="notice"><Icon name="key" /><span>
    The secret key is <strong>not</strong> in the backup. Secret settings and channel URLs are encrypted with it, so keep a separate copy of
    <span class="mono">AYAR_SECRET_KEY</span> or of <span class="mono">secret.key</span> from the data directory.
  </span></div>
  <p class="muted">Restore: stop the server, then run <span class="mono">ayar restore &lt;file&gt;</span> with the same secret key in place.
    Scheduled backups: <span class="mono">backup_every</span> in the config.</p>
</div>
