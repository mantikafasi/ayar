<script lang="ts">
  import { toasts, dialog, closeDialog } from '../lib/ui.svelte'
  import Icon from './Icon.svelte'

  let text = $state('')
  let inputEl = $state<HTMLInputElement | null>(null)
  let okEl = $state<HTMLButtonElement | null>(null)

  $effect(() => {
    const o = dialog.open
    if (!o) return
    text = o.input?.value ?? ''
    queueMicrotask(() => (inputEl ?? okEl)?.focus())
  })

  const okDisabled = $derived(!!dialog.open?.input?.mustEqual && text !== dialog.open.input.mustEqual)

  function ok(e?: SubmitEvent) {
    e?.preventDefault()
    if (okDisabled) return
    closeDialog(dialog.open?.input ? text : true)
  }
  function cancel() {
    closeDialog(dialog.open?.input ? null : false)
  }
  function key(e: KeyboardEvent) {
    if (e.key === 'Escape' && dialog.open) cancel()
  }
</script>

<svelte:window onkeydown={key} />

{#if dialog.open}
  {@const d = dialog.open}
  <div class="backdrop" role="presentation" onclick={(e) => e.target === e.currentTarget && cancel()}>
    <div class="dialog" role="dialog" aria-modal="true" aria-labelledby="dlg-title"><form onsubmit={ok}>
      <h2 id="dlg-title">{d.title}</h2>
      {#if d.body}<p>{d.body}</p>{/if}
      {#if d.input}
        <label class="stack"><span class="lbl">{d.input.label}</span>
          <input id="dlg-input" bind:this={inputEl} bind:value={text} placeholder={d.input.placeholder ?? ''}
            type={d.input.type ?? 'text'} autocomplete="off" class:mono={!!d.input.mustEqual} /></label>
      {/if}
      <div class="actions">
        <button type="button" onclick={cancel}>Cancel</button>
        <button bind:this={okEl} class={d.danger ? 'danger' : 'primary'} disabled={okDisabled}>{d.confirm ?? 'OK'}</button>
      </div>
    </form></div>
  </div>
{/if}

<div class="toasts" aria-live="polite">
  {#each toasts as t (t.id)}
    <div class="toast {t.kind}"><Icon name={t.kind === 'error' ? 'circle_x' : t.kind === 'info' ? 'info' : 'circle_ok'} /><span>{t.text}</span></div>
  {/each}
</div>
