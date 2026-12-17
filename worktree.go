package main

import (
	"bufio"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	log "github.com/sirupsen/logrus"
)

type worktree struct {
	path   string
	head   string
	branch string // empty when HEAD is detached
	locked bool
	broken bool // git cannot follow its link to the folder
}

// removableWorktree is a worktree whose removal loses no commit and no
// uncommitted change.
type removableWorktree struct {
	worktree
	reason  string
	ignored []string // ignored files, which git deletes without asking
}

// listLinkedWorktrees returns every worktree but the main one.
func listLinkedWorktrees() ([]worktree, error) {
	out, _, err := runGit("worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil, err
	}
	worktrees := []worktree{}
	for _, record := range strings.Split(out, "\x00\x00") {
		var wt worktree
		for _, field := range strings.Split(record, "\x00") {
			key, value, _ := strings.Cut(field, " ")
			switch key {
			case "worktree":
				wt.path = value
			case "HEAD":
				wt.head = value
			case "branch":
				wt.branch = strings.TrimPrefix(value, "refs/heads/")
			case "locked":
				wt.locked = true
			case "prunable":
				wt.broken = true
			}
		}
		if wt.path != "" {
			worktrees = append(worktrees, wt)
		}
	}
	if len(worktrees) == 0 {
		return nil, nil
	}
	return worktrees[1:], nil // git always lists the main worktree first
}

// findRemovableWorktrees returns the worktrees that can go, and why each of the
// others stays, by path.
func findRemovableWorktrees(target, targetBranch string) ([]removableWorktree, map[string]string, error) {
	worktrees, err := listLinkedWorktrees()
	if err != nil {
		return nil, nil, err
	}
	removable := []removableWorktree{}
	kept := map[string]string{}
	for _, wt := range worktrees {
		candidate, keepReason, err := inspectWorktree(wt, worktrees, target, targetBranch)
		switch {
		case err != nil:
			kept[wt.path] = err.Error()
		case keepReason != "":
			kept[wt.path] = keepReason
		default:
			removable = append(removable, candidate)
		}
	}
	return removable, kept, nil
}

// inspectWorktree returns either a removable worktree or the reason to keep it.
func inspectWorktree(wt worktree, all []worktree, target, targetBranch string) (removableWorktree, string, error) {
	keep := func(reason string) (removableWorktree, string, error) {
		return removableWorktree{}, reason, nil
	}
	if wt.locked {
		return keep("locked")
	}
	if wt.branch == targetBranch {
		return keep("has the target branch checked out")
	}

	_, err := os.Stat(wt.path)
	missing := errors.Is(err, fs.ErrNotExist)
	if err != nil && !missing {
		return removableWorktree{}, "", err
	}
	if missing && wt.branch != "" {
		return removableWorktree{worktree: wt, reason: "👻 folder is gone"}, "", nil
	}

	status, err := mergeStatusOf(wt.head, target)
	if err != nil {
		return removableWorktree{}, "", err
	}
	if status == notMerged {
		return keep("has commits " + target + " lacks")
	}
	// No branch would keep a detached HEAD's commits, so the target itself must.
	if wt.branch == "" && status != merged {
		return keep("detached HEAD whose commits are on no branch")
	}
	if missing {
		return removableWorktree{worktree: wt, reason: "👻 folder is gone"}, "", nil
	}
	if wt.broken {
		return keep("its link to the repository is broken")
	}
	if isCurrentWorktree(wt) {
		return keep("gitclean is running in it")
	}
	for _, other := range all {
		if strings.HasPrefix(other.path, wt.path+"/") {
			return keep("another worktree is inside it: " + other.path)
		}
	}

	ignored, dirty, err := worktreeFiles(wt.path)
	if err != nil {
		return removableWorktree{}, "", err
	}
	if dirty {
		return keep("has uncommitted files")
	}
	gitDir, _, err := runGitIn(wt.path, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return removableWorktree{}, "", err
	}
	if _, err := os.Stat(filepath.Join(gitDir, "modules")); err == nil {
		return keep("has submodules checked out")
	}

	reason := status.confidence()
	if moved := lastHeadMove(wt.path); moved != "" {
		reason += ", last commit or checkout " + moved
	}
	return removableWorktree{worktree: wt, reason: reason, ignored: ignored}, "", nil
}

// lastHeadMove returns when HEAD last moved, or "" when git no longer knows. It
// reads the reflog entry, not the file's time, which every `git gc` resets.
func lastHeadMove(path string) string {
	out, _, err := runGitIn(path, "reflog", "show", "-1", "--format=%gd", "--date=format-local:%Y-%m-%d %H:%M", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSuffix(strings.TrimPrefix(out, "HEAD@{"), "}")
}

func isCurrentWorktree(wt worktree) bool {
	top, _, err := runGit("rev-parse", "--show-toplevel")
	if err != nil {
		return false
	}
	current, err := os.Stat(top)
	if err != nil {
		return false
	}
	candidate, err := os.Stat(wt.path)
	return err == nil && os.SameFile(current, candidate)
}

func worktreeFiles(path string) (ignored []string, dirty bool, err error) {
	// Every option is spelled out, because config can hide untracked files.
	out, _, err := runGitIn(path, "status", "--porcelain", "-z", "--ignored",
		"--untracked-files=normal", "--ignore-submodules=none")
	if err != nil {
		return nil, false, err
	}
	for _, entry := range strings.Split(out, "\x00") {
		if entry == "" {
			continue
		}
		name, isIgnored := strings.CutPrefix(entry, "!! ")
		if !isIgnored {
			return nil, true, nil
		}
		ignored = append(ignored, name)
	}
	return ignored, false, nil
}

// cleanWorktrees offers to remove the worktrees that are no longer needed. It
// always asks, and never deletes a branch.
func cleanWorktrees(in *bufio.Reader, target, targetBranch string, dryrun bool) error {
	removable, kept, err := findRemovableWorktrees(target, targetBranch)
	if err != nil {
		return err
	}
	for path, reason := range kept {
		log.Debugf("Worktree %s: %s, keeping it", path, reason)
	}
	if len(kept) > 0 {
		log.Infof("%d worktrees still needed, keeping them (--log-level=debug says why)", len(kept))
	}
	if len(removable) == 0 {
		return nil
	}

	log.Infof("Worktrees that would be removed (%d):", len(removable))
	for _, wt := range removable {
		log.Infof("- %s [%s]", wt.path, wt.reason)
		if len(wt.ignored) > 0 {
			log.Warnf("  also deletes its ignored files: %s", strings.Join(wt.ignored, ", "))
		}
	}
	if dryrun {
		log.Info("🧹 Dry run: no worktrees removed, so their branches are skipped below.")
		return nil
	}
	if !confirm(in, "Remove these worktrees? Their branches are checked afterwards. (y/N): ") {
		log.Info("Keeping the worktrees.")
		return nil
	}

	// Work may have started in one of them while the question waited.
	stillRemovable, _, err := findRemovableWorktrees(target, targetBranch)
	if err != nil {
		return err
	}
	unchanged := map[string]bool{}
	for _, wt := range stillRemovable {
		unchanged[wt.path] = true
	}
	removed := 0
	for _, wt := range removable {
		if !unchanged[wt.path] {
			log.Warnf("🛑 Worktree %s changed since it was listed, keeping it", wt.path)
			continue
		}
		// Without --force, so git checks for uncommitted files once more.
		if _, _, err := runGit("worktree", "remove", wt.path); err != nil {
			log.WithError(err).Errorf("🛑 Failed to remove worktree %s", wt.path)
			continue
		}
		removed++
		log.Infof("🗑️ Removed worktree: %s", wt.path)
	}
	log.Infof("Total worktrees removed: %d", removed)
	return nil
}
