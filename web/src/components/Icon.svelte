<script module lang="ts">
  // Line icons on a 24px grid, drawn with a 1.5px stroke at any size.
  const paths = {
    menu: 'M4 6h16M4 12h16M4 18h16',
    chevron: 'M6 9l6 6 6-6',
    x: 'M18 6 6 18M6 6l12 12',
    apps: 'M4 4h6.5v6.5H4zM13.5 4H20v6.5h-6.5zM4 13.5h6.5V20H4zM13.5 13.5H20V20h-6.5z',
    users: 'M9 11a3.5 3.5 0 1 0 0-7 3.5 3.5 0 0 0 0 7zM2.5 20c0-3.6 2.9-6 6.5-6s6.5 2.4 6.5 6M15.5 4.3a3.5 3.5 0 0 1 0 6.4M18 14.5c2 .8 3.5 2.8 3.5 5.5',
    account: 'M12 12a4 4 0 1 0 0-8 4 4 0 0 0 0 8zM4.5 20.5c.6-3.6 3.7-6 7.5-6s6.9 2.4 7.5 6',
    bell: 'M6 16.5V11a6 6 0 0 1 12 0v5.5l1.5 1.5h-15zM10 21h4',
    database: 'M4 6c0-1.7 3.6-3 8-3s8 1.3 8 3-3.6 3-8 3-8-1.3-8-3zM4 6v12c0 1.7 3.6 3 8 3s8-1.3 8-3V6M4 12c0 1.7 3.6 3 8 3s8-1.3 8-3',
    sliders: 'M3 7h9M18 7h3M3 17h3M12 17h9M12 7a3 3 0 1 0 6 0 3 3 0 1 0-6 0M6 17a3 3 0 1 0 6 0 3 3 0 1 0-6 0',
    layers: 'M12 3 3 8l9 5 9-5zM3 12.5l9 5 9-5M3 17l9 5 9-5',
    zap: 'M13 2.5 4.5 13.5H11l-1 8 8.5-11H12z',
    chart: 'M3.5 20.5h17M6.5 17v-5M11 17V7M15.5 17v-8M20 17V4',
    alert: 'M12 3.5 2.5 20h19zM12 9.5v4.5M12 17h.01',
    history: 'M3.5 12a8.5 8.5 0 1 0 2.5-6M3.5 3.5V8H8M12 7.5V12l3 2',
    plug: 'M9 2.5V7M15 2.5V7M6 7h12v4a6 6 0 0 1-12 0zM12 17v4.5',
    code: 'M8.5 4C6.5 4 6 5 6 7v2.5C6 11 5 12 3.5 12 5 12 6 13 6 14.5V17c0 2 .5 3 2.5 3M15.5 4c2 0 2.5 1 2.5 3v2.5c0 1.5 1 2.5 2.5 2.5-1.5 0-2.5 1-2.5 2.5V17c0 2-.5 3-2.5 3',
    plus: 'M12 5v14M5 12h14',
    trash: 'M4 7h16M9.5 7V4.5h5V7M6 7l1 13h10l1-13M10 11v5.5M14 11v5.5',
    copy: 'M8.5 8.5h11v11h-11zM15.5 8.5v-4h-11v11h4',
    refresh: 'M19.5 12a7.5 7.5 0 1 1-2.2-5.3M19.5 4v4.5H15',
    play: 'M7.5 5v14L19 12z',
    edit: 'M4 20h4L19 9l-4-4L4 16zM13 7l4 4',
    check: 'M5 12.5 9.5 17 19 7.5',
    undo: 'M9 14 4 9l5-5M4 9h10.5a5.5 5.5 0 0 1 0 11H11',
    logout: 'M9.5 4H5v16h4.5M15 8l4 4-4 4M19 12H9.5',
    key: 'M3.5 15.5a4.5 4.5 0 1 0 9 0 4.5 4.5 0 1 0-9 0M11 12.5l8.5-8.5M16.5 7l2.5 2.5M14.5 9l2 2',
    search: 'M4 10.5a6.5 6.5 0 1 0 13 0 6.5 6.5 0 1 0-13 0M15.5 15.5 20 20',
    download: 'M12 4v11M7.5 10.5 12 15l4.5-4.5M4.5 20h15',
    upload: 'M12 15.5V4M7.5 8.5 12 4l4.5 4.5M4.5 20h15',
    external: 'M14 4h6v6M20 4l-9 9M18 14v6H4V6h6',
    send: 'M20.5 3.5 3.5 10l7 3.5 3.5 7zM10.5 13.5l10-10',
    info: 'M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18zM12 11v5.5M12 7.5h.01',
    lock: 'M6 11h12v9.5H6zM8.5 11V8a3.5 3.5 0 0 1 7 0v3',
    inbox: 'M3.5 13.5h5l1.5 2.5h4l1.5-2.5h5M6 5h12l2.5 8.5V19h-17v-5.5z',
    circle_ok: 'M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18zM8 12.5l2.5 2.5L16 9.5',
    circle_x: 'M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18zM9 9l6 6M15 9l-6 6',
  }
  export type IconName = keyof typeof paths
</script>

<script lang="ts">
  let { name, size = 16 }: { name: IconName; size?: number } = $props()
</script>

<svg class="icon" width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5"
  stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d={paths[name]} vector-effect="non-scaling-stroke" /></svg>
