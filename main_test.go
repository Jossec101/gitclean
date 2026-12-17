package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func git(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func write(t *testing.T, file, content string) {
	t.Helper()
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func commitFile(t *testing.T, file, content string) {
	t.Helper()
	write(t, file, content)
	git(t, "add", file)
	git(t, "commit", "-m", "change "+file)
}

// newRepo makes a repository with one commit on main and moves the test into it.
func newRepo(t *testing.T) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, role := range []string{"AUTHOR", "COMMITTER"} {
		t.Setenv("GIT_"+role+"_NAME", "test")
		t.Setenv("GIT_"+role+"_EMAIL", "test@example.com")
	}
	t.Chdir(t.TempDir())
	git(t, "init", "-b", "main")
	commitFile(t, "base.txt", "base\n")
}

func TestBranchMergeStatus(t *testing.T) {
	const hexName = "0123456789abcdef0123456789abcdef01234567"

	tests := []struct {
		name   string
		branch string
		setup  func(t *testing.T, branch string)
		want   mergeStatus
	}{
		{
			name:   "contained in target",
			branch: "feature",
			setup: func(t *testing.T, branch string) {
				git(t, "branch", branch)
				commitFile(t, "main.txt", "main\n")
			},
			want: merged,
		},
		{
			name:   "squash-merged",
			branch: "feature",
			setup: func(t *testing.T, branch string) {
				git(t, "switch", "-c", branch)
				commitFile(t, "a.txt", "a\n")
				commitFile(t, "b.txt", "b\n")
				git(t, "switch", "main")
				git(t, "merge", "--squash", branch)
				git(t, "commit", "-m", "squash")
				commitFile(t, "main.txt", "main\n")
			},
			want: squashed,
		},
		{
			name:   "unmerged but merges cleanly",
			branch: "feature",
			setup: func(t *testing.T, branch string) {
				git(t, "switch", "-c", branch)
				commitFile(t, "a.txt", "a\n")
				git(t, "switch", "main")
				commitFile(t, "main.txt", "main\n")
			},
			want: notMerged,
		},
		{
			name:   "unmerged and conflicts",
			branch: "feature",
			setup: func(t *testing.T, branch string) {
				git(t, "switch", "-c", branch)
				commitFile(t, "base.txt", "branch\n")
				git(t, "switch", "main")
				commitFile(t, "base.txt", "main\n")
			},
			want: notMerged,
		},
		{
			name:   "named like a commit id",
			branch: hexName,
			setup: func(t *testing.T, branch string) {
				git(t, "update-ref", "refs/heads/"+branch, "HEAD")
				commitFile(t, "main.txt", "main\n")
			},
			want: merged,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			newRepo(t)
			tt.setup(t, tt.branch)

			got, err := branchMergeStatus(tt.branch, "main")
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("got status %d, want %d", got, tt.want)
			}
		})
	}
}

func TestBranchMergeStatusComparesWithTargetNotHEAD(t *testing.T) {
	newRepo(t)
	git(t, "switch", "-c", "feature")
	commitFile(t, "a.txt", "a\n")

	got, err := branchMergeStatus("feature", "main")
	if err != nil {
		t.Fatal(err)
	}
	if got != notMerged {
		t.Errorf("got status %d, want %d", got, notMerged)
	}
}

func TestBranchMergeStatusLeavesTheRepoAlone(t *testing.T) {
	newRepo(t)
	git(t, "switch", "-c", "feature")
	commitFile(t, "a.txt", "a\n")
	git(t, "switch", "main")
	write(t, "base.txt", "uncommitted\n")
	write(t, "staged.txt", "staged\n")
	git(t, "add", "staged.txt")
	state := func() string {
		return git(t, "status", "--porcelain") + "\n" + git(t, "reflog") + "\n" + git(t, "diff", "HEAD")
	}
	before := state()

	if _, err := branchMergeStatus("feature", "main"); err != nil {
		t.Fatal(err)
	}
	if after := state(); after != before {
		t.Errorf("repo changed\nbefore:\n%s\nafter:\n%s", before, after)
	}
}

func TestBranchMergeStatusErrorSaysWhatGitSaid(t *testing.T) {
	newRepo(t)

	status, err := branchMergeStatus("missing", "main")
	if err == nil {
		t.Fatal("want an error for a branch that does not exist")
	}
	if status != notMerged {
		t.Errorf("got status %d, want %d", status, notMerged)
	}
	if !strings.Contains(err.Error(), "refs/heads/missing") {
		t.Errorf("error does not carry git's message: %v", err)
	}
}

func TestGetLocalBranches(t *testing.T) {
	newRepo(t)
	git(t, "branch", "idle")
	worktree := filepath.Join(t.TempDir(), "wt")
	git(t, "worktree", "add", "-b", "busy", worktree)

	branches, err := getLocalBranches("main")
	if err != nil {
		t.Fatal(err)
	}
	if len(branches) != 2 {
		t.Fatalf("got %v, want busy and idle only", branches)
	}
	if busy := branches[0]; busy.name != "busy" || filepath.Base(busy.worktreePath) != "wt" {
		t.Errorf("got %+v, want busy in its worktree", busy)
	}
	if idle := branches[1]; idle.name != "idle" || idle.worktreePath != "" {
		t.Errorf("got %+v, want idle in no worktree", idle)
	}
}
