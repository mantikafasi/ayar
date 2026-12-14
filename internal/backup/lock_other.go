//go:build !unix

package backup

import "os"

// flock is a no-op where flock(2) is missing; restore then relies on the
// /healthz check alone.
func flock(*os.File) error { return nil }
