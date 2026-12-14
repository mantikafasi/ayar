//go:build !unix

package agent

import (
	"fmt"
	"os"
)

func checkConfigPerms(path string) error {
	if _, err := os.Stat(path); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	return nil
}
