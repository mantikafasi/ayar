// Package skills embeds the agent skill that explains how to connect an app.
package skills

import "embed"

// FS holds ayar-integrate/SKILL.md and its reference files.
//
//go:embed ayar-integrate
var FS embed.FS
