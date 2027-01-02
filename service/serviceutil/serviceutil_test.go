package serviceutil

import (
	"os"
	"path/filepath"
	"testing"
)

func TestGitRelWorkdir(t *testing.T) {
	cwd, _ := os.Getwd()
	defer os.Chdir(cwd)

	// Move to root dir.
	if err := os.Chdir("../.."); err != nil {
		t.Fatal(err)
	}

	wd, err := GitRelWorkdir()
	if err != nil {
		t.Fatal(err)
	}
	if wd != "" {
		t.Fatalf("gitRelWorkdir() = %q, want empty", wd)
	}
	subDir := "cmd/"
	if err := os.Chdir(subDir); err != nil {
		t.Fatal(err)
	}
	// GitRelWorkdir uses the OS-specific path separator.
	want := filepath.FromSlash(subDir)
	if wd, _ := GitRelWorkdir(); wd != want {
		t.Fatalf("gitRelWorkdir() = %q, want %q", wd, want)
	}
}

// In a linked worktree or a submodule, .git is a file pointing to the git dir.
func TestGitRelWorkdir_gitFile(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".git"), []byte("gitdir: ../.git/modules/sub\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	subDir := filepath.Join(root, "cmd")
	if err := os.Mkdir(subDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(subDir)

	wd, err := GitRelWorkdir()
	if err != nil {
		t.Fatal(err)
	}
	if want := "cmd" + string(filepath.Separator); wd != want {
		t.Fatalf("GitRelWorkdir() = %q, want %q", wd, want)
	}
}
