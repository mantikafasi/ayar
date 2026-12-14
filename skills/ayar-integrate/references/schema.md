# Schema reference

```json
{
  "app": "my-bot",
  "name": "My bot",
  "scope": { "label": "Server", "plural": "Servers", "help": "Discord servers the bot is in" },
  "sections": [
    {
      "id": "general", "label": "General", "description": "Shown under the title", "collapsed": false,
      "fields": [
        { "key": "prefix", "type": "string", "label": "Command prefix", "default": "!", "max_len": 5, "required": true, "scoped": true }
      ]
    }
  ],
  "actions": [ { "id": "restart", "label": "Restart", "confirm": "Restart the bot?", "danger": true } ],
  "dashboard": { "panels": [ { "title": "Players", "metric": "players", "type": "area" } ] }
}
```

At least one section is required. `app` is optional and must match the app id if present; `name` is
optional. Unknown properties anywhere are an error.

Sections have `id`, `label`, `description`, `collapsed` (start folded), `scoped` (every field in it
can be overridden per scope) and `fields`. Section ids must be unique; a missing one becomes
`section1`, `section2`, and so on.

## Fields

Keys are unique and match `^[a-z][a-z0-9_-]{0,62}$`.

| Property | Meaning |
| --- | --- |
| `key` | required; the name the app reads |
| `type` | required; see below |
| `label`, `help` | text on the page |
| `default` | value until someone changes it; must pass the field's own checks |
| `required` | strings: not empty; multiselect: at least one |
| `restart` | shows a badge saying the app applies it only after a restart |
| `readonly` | shown, but only the app can change it |
| `placeholder` | hint inside an empty input |
| `unit` | shown after numbers, e.g. `ms`, `%`, `MB` |
| `widget` | another way to draw the field; see below |
| `show_if` | `{"key": "other_field", "equals": value}`: show only while the other field has that value |
| `scoped` | can be overridden per scope; needs a top-level `scope` |
| `validate` | `"app"` is accepted but not enforced yet |

## Types

| Type | JSON value | Options |
| --- | --- | --- |
| `string` | string | `min_len`, `max_len`, `pattern` (Go regexp, checked when not empty) |
| `text` | multi-line string | `min_len`, `max_len` |
| `secret` | string, never shown back in the dashboard, encrypted at rest | `max_len` |
| `int` | whole number | `min`, `max`, `step` |
| `float` | number | `min`, `max`, `step` |
| `bool` | `true` / `false` | |
| `enum` | one of `options` | `options` (required) |
| `multiselect` | list of `options`, kept in option order | `options` (required), `max_items` |
| `list` | list of `item` (`string`, `int`, `float` or `bool`) | `item`, `max_items`, and the item type's limits |
| `map` | object of string keys to `item` values | `item`, `max_items` |
| `duration` | Go duration string: `"500ms"`, `"30s"`, `"1h30m"` | `min`, `max` as duration strings |
| `color` | `"#rrggbb"`; `#abc` and uppercase are accepted and normalized | |
| `url` | `http://` or `https://` URL with a host | |
| `email` | email address | |
| `time` | `"HH:MM"`, 24-hour | |
| `date` | `"YYYY-MM-DD"` | |
| `json` | any JSON | |

Empty strings are allowed for `string`, `url`, `email`, `time`, `date` and `color` unless `required`.

## Widgets

| Widget | For | Looks like |
| --- | --- | --- |
| `slider` | `int`, `float`; needs `min` and `max` | a range slider with the value and unit |
| `segmented` | `enum` | a row of buttons |
| `radio` | `enum` | same as segmented |
| `textarea` | `string` | a multi-line box |
| `tags` | `list` | chips added with Enter |
| `checkbox` | `bool` | a checkbox instead of a switch |
| `checkboxes` | `multiselect` | toggle pills (the default look) |

## Dashboard

`dashboard.panels` lays out the Stats tab. Without it every metric gets its own chart.

| Property | Meaning |
| --- | --- |
| `title` | defaults to the metric names |
| `metric` or `metrics` | one series, or several on one chart |
| `type` | `line` (default), `area`, `bar`, `stat` (big number with a sparkline), `gauge` (half circle from `min` to `max`, default 0 to 100) |
| `agg` | how points in a time bucket combine: `avg` (default), `min`, `max`, `sum`, `count`, `last`, `rate` (sum per second) |
| `unit` | shown after values |
| `min`, `max` | fix the y axis or the gauge range |
| `width` | 1 to 3 grid columns |

Use `sum` or `rate` for counters and `last` for stat and gauge panels.

## Scope

```json
"scope": { "label": "Server", "plural": "Servers", "help": "Shown on the scope tab" }
```

Names what settings can be overridden per: a Discord server, a host, a tenant. `label` is required;
`plural` defaults to `label` + "s" and names the tab. Fields with `"scoped": true`, or in a section
with `"scoped": true`, can then have a different value per scope. A scoped field without a `scope` in
the schema is an error. Overrides are checked with the field's own rules; unscoped fields can't be
overridden, and if a field later loses `scoped`, its overrides stop applying.

Scope ids are chosen by the app (a guild id, a hostname): 1-128 characters of `A-Z a-z 0-9 _ . : @ -`.
The app reports the ones it knows, with names, and people can also add them by hand.

## Actions

```json
"actions": [
  { "id": "restart", "label": "Restart", "help": "Restarts the bot process",
    "confirm": "Restart the bot?", "danger": true, "access": "manage", "timeout": "90s" },
  { "id": "say", "label": "Say something", "scoped": true, "target": "all",
    "fields": [ { "key": "text", "type": "string", "label": "Text", "required": true, "max_len": 200 } ] }
]
```

| Property | Meaning |
| --- | --- |
| `id` | required, unique, `^[a-z][a-z0-9_-]{0,62}$`; the app registers its handler under it |
| `label`, `help` | button text and the text under it; `label` defaults to the id |
| `confirm` | question asked before running |
| `danger` | red button |
| `scoped` | asks which scope to run it for and passes the scope id to the app; needs a `scope` |
| `target` | `one` (default): the longest-connected instance; `all`: every connected instance |
| `access` | `edit` (default) or `manage`: the access level needed to press it |
| `timeout` | how long to wait for answers; default `"60s"`, at most `"10m"` |
| `fields` | inputs asked for when pressed: setting fields of any type, without `scoped`, `readonly` or `show_if` |

Inputs are validated like settings before the app sees them: missing optional ones get their
`default`, and missing required or unknown ones are refused with 422 and errors per key.
