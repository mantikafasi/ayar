// A tiny hash router: #/ , #/new , #/apps/<slug>/<tab>
function parse(): string[] {
  return location.hash.replace(/^#\/?/, '').split('/').filter(Boolean).map(decodeURIComponent)
}

export const route = $state({ parts: parse() })

window.addEventListener('hashchange', () => {
  route.parts = parse()
})

export function go(path: string) {
  location.hash = '#' + path
}
