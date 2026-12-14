<script lang="ts">
  // The mark: a knob on a 270° scale. Same drawing as the favicon in index.html.
  let { size = 22 }: { size?: number } = $props()
</script>

<svg class="logo" width={size} height={size} viewBox="0 0 24 24" aria-hidden="true">
  <path d="M5.64 18.36A9 9 0 1 1 18.36 18.36" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" />
  <circle cx="12" cy="12" r="5.5" fill="currentColor" />
  <path d="M12 12l2.9-2.9" stroke="var(--logo-notch, #fff)" stroke-width="1.8" stroke-linecap="round" />
</svg>
