<script lang="ts">
  // A dialog with a form in it, for edits that need more than one box.
  import type { Snippet } from 'svelte'

  let {
    title,
    onclose,
    onsubmit,
    wide = false,
    children,
    actions,
  }: {
    title: string
    onclose: () => void
    onsubmit: () => void
    wide?: boolean
    children: Snippet
    actions: Snippet
  } = $props()

  let box = $state<HTMLDivElement | null>(null)
  $effect(() => {
    queueMicrotask(() => (box?.querySelector('input:not([disabled]), select, textarea, button.primary') as HTMLElement | null)?.focus())
  })

  function key(e: KeyboardEvent) {
    if (e.key === 'Escape') onclose()
  }
</script>

<svelte:window onkeydown={key} />

<div class="backdrop" role="presentation" onclick={(e) => e.target === e.currentTarget && onclose()}>
  <div class="dialog" class:wide bind:this={box} role="dialog" aria-modal="true" aria-label={title}>
    <form onsubmit={(e) => { e.preventDefault(); onsubmit() }}>
      <h2>{title}</h2>
      {@render children()}
      <div class="actions">{@render actions()}</div>
    </form>
  </div>
</div>
