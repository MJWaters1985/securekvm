// SPDX-License-Identifier: GPL-2.0-only

package main

import (
	"strings"
	"testing"

	"skvmd/slots"
)

func TestStartResult(t *testing.T) {
	for phase, want := range map[string]string{
		slots.ReplaceDone: "start_program_replaced", slots.ReplaceFailed: "start_program_failed",
		slots.ReplaceReady: "start_program_failed", slots.ReplaceTried: "start_program_failed",
	} {
		ev, detail := startResult(&slots.Replacement{Phase: phase, Number: 7, Version: "v1", Note: "why"})
		if ev != want || !strings.Contains(detail, "number 7") {
			t.Errorf("%s: %s %s", phase, ev, detail)
		}
	}
}
