package main

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// addWorktree checks out a new branch in a worktree and returns its path as git
// spells it.
func addWorktree(t *testing.T, branch string) string {
	t.Helper()
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(parent, branch)
	git(t, "worktree", "add", "-b", branch, path)
	return path
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func answer(text string) *bufio.Reader {
	return bufio.NewReader(strings.NewReader(text))
}

func TestFindRemovableWorktrees(t *testing.T) {
	tests := []struct {
		name        string
		setup       func(t *testing.T, path string)
		wantKept    string // part of the reason; empty when removable
		wantIgnored string
	}{
		{
			name:  "in target and clean",
			setup: func(*testing.T, string) {},
		},
		{
			name: "squash-merged and clean",
			setup: func(t *testing.T, path string) {
				write(t, filepath.Join(path, "a.txt"), "a\n")
				git(t, "-C", path, "add", ".")
				git(t, "-C", path, "commit", "-m", "a")
				git(t, "merge", "--squash", "wt")
				git(t, "commit", "-m", "squash")
			},
		},
		{
			name: "folder is gone, branch unmerged",
			setup: func(t *testing.T, path string) {
				git(t, "-C", path, "commit", "--allow-empty", "-m", "work")
				if err := os.RemoveAll(path); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "ignored files are named",
			setup: func(t *testing.T, path string) {
				commitFile(t, ".gitignore", ".env\n")
				git(t, "-C", path, "merge", "--ff-only", "main")
				write(t, filepath.Join(path, ".env"), "local\n")
			},
			wantIgnored: ".env",
		},
		{
			name: "folder is gone, detached HEAD unmerged",
			setup: func(t *testing.T, path string) {
				git(t, "-C", path, "switch", "--detach")
				write(t, filepath.Join(path, "a.txt"), "a\n")
				git(t, "-C", path, "add", ".")
				git(t, "-C", path, "commit", "-m", "work")
				if err := os.RemoveAll(path); err != nil {
					t.Fatal(err)
				}
			},
			wantKept: "has commits main lacks",
		},
		{
			name: "detached HEAD, squash-merged",
			setup: func(t *testing.T, path string) {
				git(t, "-C", path, "switch", "--detach")
				write(t, filepath.Join(path, "a.txt"), "a\n")
				git(t, "-C", path, "add", ".")
				git(t, "-C", path, "commit", "-m", "a")
				commitFile(t, "a.txt", "a\n")
			},
			wantKept: "on no branch",
		},
		{
			name: "unmerged",
			setup: func(t *testing.T, path string) {
				write(t, filepath.Join(path, "a.txt"), "a\n")
				git(t, "-C", path, "add", ".")
				git(t, "-C", path, "commit", "-m", "a")
			},
			wantKept: "has commits main lacks",
		},
		{
			name: "untracked file, hidden by config",
			setup: func(t *testing.T, path string) {
				git(t, "config", "status.showUntrackedFiles", "no")
				write(t, filepath.Join(path, "notes.txt"), "notes\n")
			},
			wantKept: "uncommitted files",
		},
		{
			name: "modified file",
			setup: func(t *testing.T, path string) {
				write(t, filepath.Join(path, "base.txt"), "changed\n")
			},
			wantKept: "uncommitted files",
		},
		{
			name: "locked",
			setup: func(t *testing.T, path string) {
				git(t, "worktree", "lock", path)
			},
			wantKept: "locked",
		},
		{
			name: "gitclean runs in it",
			setup: func(t *testing.T, path string) {
				t.Chdir(path)
			},
			wantKept: "running in it",
		},
		{
			name: "link to the repository is broken",
			setup: func(t *testing.T, path string) {
				if err := os.Remove(filepath.Join(path, ".git")); err != nil {
					t.Fatal(err)
				}
			},
			wantKept: "broken",
		},
		{
			name: "target branch checked out",
			setup: func(t *testing.T, path string) {
				git(t, "switch", "-c", "elsewhere")
				git(t, "-C", path, "switch", "main")
			},
			wantKept: "target branch",
		},
		{
			name: "another worktree inside",
			setup: func(t *testing.T, path string) {
				git(t, "worktree", "add", "-b", "inner", filepath.Join(path, "inner"))
			},
			wantKept: "another worktree is inside it",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			newRepo(t)
			path := addWorktree(t, "wt")
			tt.setup(t, path)

			removable, kept, err := findRemovableWorktrees("main", "main")
			if err != nil {
				t.Fatal(err)
			}
			if tt.wantKept != "" {
				if !strings.Contains(kept[path], tt.wantKept) {
					t.Errorf("kept %q, want a reason with %q", kept, tt.wantKept)
				}
				return
			}
			if len(removable) != 1 || removable[0].path != path {
				t.Fatalf("got %+v, want %s; kept %v", removable, path, kept)
			}
			if ignored := strings.Join(removable[0].ignored, " "); ignored != tt.wantIgnored {
				t.Errorf("ignored files %q, want %q", ignored, tt.wantIgnored)
			}
		})
	}
}

func TestFindRemovableWorktreesKeepsCheckedOutSubmodules(t *testing.T) {
	newRepo(t)
	sub, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	git(t, "init", "-b", "main", sub)
	git(t, "-C", sub, "commit", "--allow-empty", "-m", "sub")
	git(t, "-c", "protocol.file.allow=always", "submodule", "add", sub, "sub")
	git(t, "commit", "-m", "add sub")
	plain := addWorktree(t, "plain")
	populated := addWorktree(t, "populated")
	git(t, "-C", populated, "-c", "protocol.file.allow=always", "submodule", "update", "--init")

	removable, kept, err := findRemovableWorktrees("main", "main")
	if err != nil {
		t.Fatal(err)
	}
	if len(removable) != 1 || removable[0].path != plain {
		t.Errorf("got %+v, want %s", removable, plain)
	}
	if !strings.Contains(kept[populated], "submodules") {
		t.Errorf("kept %v, want %s for its submodules", kept, populated)
	}
}

func TestCleanWorktrees(t *testing.T) {
	tests := []struct {
		name        string
		answer      string
		dryrun      bool
		wantRemoved bool
	}{
		{name: "yes", answer: "y\n", wantRemoved: true},
		{name: "no", answer: "n\n"},
		{name: "empty answer", answer: "\n"},
		{name: "no one to answer", answer: ""},
		{name: "dry run", answer: "y\n", dryrun: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			newRepo(t)
			idle := addWorktree(t, "idle")
			gone := addWorktree(t, "gone")
			if err := os.RemoveAll(gone); err != nil {
				t.Fatal(err)
			}
			busy := addWorktree(t, "busy")
			write(t, filepath.Join(busy, "notes.txt"), "notes\n")

			if err := cleanWorktrees(answer(tt.answer), "main", "main", tt.dryrun); err != nil {
				t.Fatal(err)
			}

			if removed := !exists(idle); removed != tt.wantRemoved {
				t.Errorf("idle removed: %v, want %v", removed, tt.wantRemoved)
			}
			listed := strings.Contains(git(t, "worktree", "list", "--porcelain"), gone)
			if listed == tt.wantRemoved {
				t.Errorf("gone still registered: %v, want %v", listed, !tt.wantRemoved)
			}
			if !exists(filepath.Join(busy, "notes.txt")) {
				t.Error("removed a worktree with uncommitted files")
			}
			git(t, "rev-parse", "--verify", "refs/heads/idle")
			git(t, "rev-parse", "--verify", "refs/heads/gone")
		})
	}
}

// workWhileAsked commits in a detached worktree before it answers, as someone
// working there would while the question waits.
type workWhileAsked struct {
	t      *testing.T
	path   string
	answer *strings.Reader
}

func (w workWhileAsked) Read(p []byte) (int, error) {
	if w.answer.Len() == 2 {
		write(w.t, filepath.Join(w.path, "a.txt"), "a\n")
		git(w.t, "-C", w.path, "add", ".")
		git(w.t, "-C", w.path, "commit", "-m", "late")
	}
	return w.answer.Read(p)
}

func TestCleanWorktreesChecksAgainAfterTheAnswer(t *testing.T) {
	newRepo(t)
	path := addWorktree(t, "wt")
	git(t, "-C", path, "switch", "--detach")

	in := bufio.NewReader(workWhileAsked{t: t, path: path, answer: strings.NewReader("y\n")})
	if err := cleanWorktrees(in, "main", "main", false); err != nil {
		t.Fatal(err)
	}
	if !exists(path) {
		t.Error("removed a worktree whose new commit is on no branch")
	}
}

func TestConfirmLeavesTheNextAnswer(t *testing.T) {
	in := answer("y\nn\n")
	if !confirm(in, "first") {
		t.Error("first answer was y")
	}
	if confirm(in, "second") {
		t.Error("second answer was n")
	}
}

func TestWorktreeDateSurvivesGitCleanup(t *testing.T) {
	newRepo(t)
	made := time.Now().Add(-48 * time.Hour) // recent enough for gc to keep it
	t.Setenv("GIT_COMMITTER_DATE", made.Format("2006-01-02T15:04:05"))
	path := addWorktree(t, "wt")
	git(t, "gc")

	removable, kept, err := findRemovableWorktrees("main", "main")
	if err != nil {
		t.Fatal(err)
	}
	if len(removable) != 1 {
		t.Fatalf("got %+v, want %s; kept %v", removable, path, kept)
	}
	if !strings.Contains(removable[0].reason, made.Format("2006-01-02 15:04")) {
		t.Errorf("got %q, want the date the worktree was made", removable[0].reason)
	}
}
