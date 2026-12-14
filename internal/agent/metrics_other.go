//go:build !linux

package agent

import "errors"

type procReader struct{}

var errNoProc = errors.New("host metrics need Linux (/proc)")

func (procReader) ReadFile(string) (string, error)         { return "", errNoProc }
func (procReader) DiskUsedPercent(string) (float64, error) { return 0, errNoProc }

const metricsSupported = false
