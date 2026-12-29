// SPDX-License-Identifier: GPL-2.0-only

package slots

import "testing"

func TestPlan(t *testing.T) {
	const block = 253952 // GL-RMQ1
	s, err := plan(block, 1600)
	if err != nil || len(s) != len(layout) {
		t.Fatal(s, err)
	}
	var sum int64
	for i, n := range s {
		if n%block != 0 || n < layout[i].size {
			t.Errorf("volume %d: %d bytes", i, n)
		}
		sum += n
	}
	if sum != 1600*block {
		t.Errorf("%d of %d bytes used", sum, 1600*block)
	}
	if _, err := plan(block, 1000); err == nil {
		t.Error("too small a flash accepted")
	}
	// The kernels name the root volumes by number.
	if layout[3].name != "skvm_root_a" || layout[4].name != "skvm_root_b" || layout[5].name != "skvm_data" || layout[6].name != "skvm_start" {
		t.Error("volume numbers changed")
	}
}
