package app

import "testing"

func TestRun(t *testing.T) {
	if Run() != 6 {
		t.Fatal("run")
	}
}
