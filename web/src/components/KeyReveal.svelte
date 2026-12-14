<script lang="ts">
  import Icon from './Icon.svelte'

  let { slug, keyValue, publicUrl }: { slug: string; keyValue: string; publicUrl?: string } = $props()
  let copied = $state(false)
  const base = $derived(publicUrl || location.origin)
  const wsUrl = $derived(base.replace(/^http/, 'ws') + '/v1/ws')

  async function copy() {
    await navigator.clipboard?.writeText(keyValue)
    copied = true
    setTimeout(() => (copied = false), 1500)
  }
</script>

<div class="notice success">
  <p><strong>API key for {slug}.</strong> Shown once; copy it now.</p>
  <div class="row nowrap"><div class="keybox grow">{keyValue}</div><button onclick={copy}><Icon name={copied ? 'check' : 'copy'} />{copied ? 'Copied' : 'Copy'}</button></div>
  <p class="small muted">Go:</p>
  <pre>cli, err := ayarclient.Connect(ctx, ayarclient.Options&#123;
    URL:       "{wsUrl}",
    Key:       os.Getenv("AYAR_KEY"),
    CacheFile: "settings-cache.json",
&#125;)
cfg := ayarclient.Bind[BotSettings](cli)</pre>
  <p class="small muted">HTTP:</p>
  <pre>curl -H "Authorization: Bearer $AYAR_KEY" {base}/v1/settings</pre>
</div>
