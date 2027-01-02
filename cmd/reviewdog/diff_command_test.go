package main

import "testing"

func TestDiffServiceSingleGitCommand(t *testing.T) {
	for _, relative := range []bool{false, true} {
		if _, err := diffService("git", 1, relative); err != nil {
			t.Fatalf("diffService() error = %v", err)
		}
	}
}
