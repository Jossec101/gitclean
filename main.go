package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	log "github.com/sirupsen/logrus"
	cli "github.com/urfave/cli/v2"
)

var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

type localBranch struct {
	name         string
	worktreePath string
}

func getLocalBranches(target string) ([]localBranch, error) {
	out, _, err := runGit("for-each-ref", "--format=%(refname:lstrip=2)%00%(worktreepath)", "refs/heads")
	if err != nil {
		return nil, err
	}
	branches := []localBranch{}
	for _, line := range strings.Split(out, "\n") {
		name, worktreePath, found := strings.Cut(line, "\x00")
		if !found || name == target {
			continue
		}
		branches = append(branches, localBranch{name: name, worktreePath: worktreePath})
	}
	return branches, nil
}

// runGit returns git's trimmed stdout and its exit code. A non-zero exit is
// also an error, which carries git's stderr.
func runGit(args ...string) (string, int, error) {
	return runGitIn("", args...)
}

func runGitIn(dir string, args ...string) (string, int, error) {
	var stdout, stderr bytes.Buffer
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	// Keeps `git status` from locking the index under someone working there.
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	out := strings.TrimSpace(stdout.String())
	if err == nil {
		return out, 0, nil
	}
	code := -1
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		code = exitErr.ExitCode()
	}
	return out, code, fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
}

type mergeStatus int

const (
	notMerged mergeStatus = iota
	merged
	squashed
)

func (s mergeStatus) confidence() string {
	switch s {
	case merged:
		return "🟢 high (merged)"
	case squashed:
		return "🟡 medium (squashed)"
	default:
		return "🔴 not merged"
	}
}

func branchMergeStatus(branch, target string) (mergeStatus, error) {
	// The full ref name, because git reads a 40-hex branch name as a commit id.
	return mergeStatusOf("refs/heads/"+branch, target)
}

// mergeStatusOf reports whether target already holds everything on rev. The
// merge is computed in the object database, so the working tree, the index and
// HEAD are never touched.
func mergeStatusOf(rev, target string) (mergeStatus, error) {
	_, code, err := runGit("merge-base", "--is-ancestor", rev, target)
	if err == nil {
		return merged, nil
	}
	if code != 1 {
		return notMerged, err
	}

	mergedTree, code, err := runGit("merge-tree", "--write-tree", target, rev)
	if code == 1 {
		return notMerged, nil // conflicts, so rev has changes target lacks
	}
	if err != nil {
		return notMerged, err
	}
	targetTree, _, err := runGit("rev-parse", "--verify", target+"^{tree}")
	if err != nil {
		return notMerged, err
	}
	// A clean merge is not enough: only one that changes nothing in target
	// proves rev's work is already there.
	if mergedTree == targetTree {
		return squashed, nil
	}
	return notMerged, nil
}

func backupRepo() (string, error) {
	var backupDir string
	var globalBackupDir string
	if runtime.GOOS == "windows" {
		tmp := os.Getenv("TEMP")
		if tmp == "" {
			tmp = "C:\\Temp"
		}
		globalBackupDir = filepath.Join(tmp, "gitclean-backups")
	} else {
		globalBackupDir = "/tmp/gitclean-backups"
	}
	if err := os.MkdirAll(globalBackupDir, 0755); err != nil {
		return "", err
	}
	backupDir = filepath.Join(globalBackupDir, "active")
	// Remove any existing backup before copying
	if err := os.RemoveAll(backupDir); err != nil {
		return "", fmt.Errorf("failed to remove existing backup directory: %w", err)
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	if runtime.GOOS == "windows" {
		cmd := exec.Command("xcopy", cwd, backupDir, "/E", "/I", "/Q", "/Y", "/EXCLUDE:.gitignore")
		if err := cmd.Run(); err != nil {
			return "", err
		}
	} else {
		cmd := exec.Command("rsync", "-a", "--exclude=.gitignore", cwd+"/", backupDir)
		if err := cmd.Run(); err != nil {
			return "", err
		}
	}
	return backupDir, nil
}

// confirm takes the one reader every question shares, because a reader per
// question would swallow the answers piped in for the next one.
func confirm(in *bufio.Reader, question string) bool {
	log.Info(question)
	line, _ := in.ReadString('\n') // no answer is a no
	answer := strings.ToLower(strings.TrimSpace(line))
	return answer == "y" || answer == "yes"
}

func checkCLITool(tool string) bool {
	cmd := exec.Command(tool, "--version")
	if err := cmd.Run(); err != nil {
		return false
	}
	return true
}

func main() {
	log.SetFormatter(&log.TextFormatter{
		FullTimestamp:   true,
		TimestampFormat: "2006-01-02 15:04:05",
	})
	app := &cli.App{
		Name:    "gitclean",
		Usage:   "Clean up local git branches that have been merged or squashed into a target branch.",
		Version: version,
		Flags: []cli.Flag{
			&cli.BoolFlag{
				Name:  "dryrun",
				Usage: "Show what would be deleted, but do not delete anything.",
			},
			&cli.BoolFlag{
				Name:  "force",
				Usage: "Delete branches without asking for confirmation. Removing worktrees is always asked.",
			},
			&cli.StringFlag{
				Name:  "target",
				Usage: "Target branch to compare against (default: origin/main).",
				Value: "origin/main",
			},
			&cli.StringFlag{
				Name:  "log-level",
				Usage: "Set log level (debug, info, warn, error). Default: info.",
				Value: "info",
			},
		},
		Action: func(c *cli.Context) error {
			if !checkCLITool("git") {
				log.Error("🛑 'git' CLI not found. Please install git and ensure it is in your PATH.")
				return fmt.Errorf("git CLI not found")
			}
			if !checkCLITool("gh") {
				log.Error("🛑 'gh' CLI not found. Please install GitHub CLI and ensure it is in your PATH.")
				return fmt.Errorf("gh CLI not found")
			}
			levelStr := strings.ToLower(c.String("log-level"))
			logLevel := log.InfoLevel
			switch levelStr {
			case "debug":
				logLevel = log.DebugLevel
			case "info":
				logLevel = log.InfoLevel
			case "warn":
				logLevel = log.WarnLevel
			case "error":
				logLevel = log.ErrorLevel
			default:
				log.Warnf("Unknown log level: %s, defaulting to info", levelStr)
				logLevel = log.InfoLevel
			}
			log.SetLevel(logLevel)
			log.Debugf("Log level set to: %s", logLevel.String())

			target := c.String("target")
			branchName := strings.TrimPrefix(target, "origin/")
			if !strings.HasPrefix(target, "origin/") {
				target = "origin/" + target
			}
			dryrun := c.Bool("dryrun")
			force := c.Bool("force")

			log.Infof("🔄 Fetching latest changes for %s from origin...", branchName)
			fetchCmd := exec.Command("git", "fetch", "origin", branchName)
			if err := fetchCmd.Run(); err != nil {
				log.WithError(err).Warnf("🛑 git fetch origin %s failed, continuing with local refs.", branchName)
			}

			in := bufio.NewReader(os.Stdin)
			log.Debug("Looking for worktrees that are no longer needed...")
			if err := cleanWorktrees(in, target, branchName, dryrun); err != nil {
				log.WithError(err).Warn("🛑 Error checking worktrees, leaving them as they are")
			}

			log.Debug("Listing local branches...")
			branches, err := getLocalBranches(branchName)
			if err != nil {
				log.WithError(err).Error("🛑 Error listing branches")
				return err
			}
			log.Debugf("Detected local branches: %v", branches)
			log.Infof("%d local branches detected", len(branches))

			log.Debug("Selecting candidate branches for deletion...")
			candidates := []struct {
				name       string
				confidence string
			}{}
			inWorktree := 0
			for _, localBranch := range branches {
				branch := localBranch.name
				if localBranch.worktreePath != "" {
					log.Debugf("Branch %s: checked out in %s, skipping", branch, localBranch.worktreePath)
					inWorktree++
					continue
				}
				// Check if branch has a PR using gh pr view
				cmd := exec.Command("gh", "pr", "view", branch, "--json", "mergedAt,title,body,state")
				out, err := cmd.Output()
				if err == nil {
					var pr struct {
						MergedAt *string `json:"mergedAt"`
						State    string  `json:"state"`
					}
					err = json.Unmarshal(out, &pr)
					if err == nil {
						if pr.MergedAt != nil {
							log.Debugf("Branch %s: merged PR detected", branch)
							candidates = append(candidates, struct {
								name       string
								confidence string
							}{branch, "🟢 high (merged PR)"})
							continue
						} else if pr.State == "OPEN" {
							log.Infof("Branch %s: open PR detected, skipping", branch)
							continue
						}
					}
				}
				log.Debugf("Checking if branch %s is merged or squashed...", branch)
				status, err := branchMergeStatus(branch, target)
				if err != nil {
					log.WithError(err).Warnf("🛑 Error checking if branch %s is merged or squashed, keeping it", branch)
					continue
				}
				if status == notMerged {
					log.Debugf("Branch %s: has changes %s lacks, keeping it", branch, target)
					continue
				}
				log.Debugf("Branch %s: %s", branch, status.confidence())
				candidates = append(candidates, struct {
					name       string
					confidence string
				}{branch, status.confidence()})
			}
			if inWorktree > 0 {
				log.Infof("%d branches checked out in a worktree, skipping", inWorktree)
			}

			log.Infof("Branches that would be deleted (%d):", len(candidates))
			if len(branches) > 0 {
				percent := float64(len(candidates)) / float64(len(branches)) * 100
				log.Infof("%.1f%% of local branches are candidates for deletion", percent)
			}
			for _, c := range candidates {
				log.Infof("- %s [%s]", c.name, c.confidence)
			}

			if dryrun {
				log.Info("🧹 Dry run: no branches deleted.")
				return nil
			}

			log.Debug("Backing up repository before deletion...")
			backupPath, err := backupRepo()
			if err != nil {
				log.WithError(err).Error("🛑 Backup failed, aborting deletion.")
				return err
			}
			log.Infof("💾 Backup created at: %s", backupPath)
			log.Info("💾 A backup of your repository has been created before deletion.")

			if !force {
				if len(branches) > 0 {
					percent := float64(len(candidates)) / float64(len(branches)) * 100
					log.Infof("About to delete %.1f%% of local branches", percent)
				}
				if !confirm(in, "Proceed with deletion? (y/N): ") {
					log.Info("Aborted.")
					return nil
				}
			}

			deleted := 0
			for _, c := range candidates {
				log.Debugf("Deleting branch: %s", c.name)
				cmd := exec.Command("git", "branch", "-D", c.name)
				if err := cmd.Run(); err == nil {
					deleted++
					log.Infof("🗑️ Deleted branch: %s", c.name)
				} else {
					log.WithError(err).Errorf("🛑 Failed to delete branch %s", c.name)
				}
			}
			log.Infof("Total branches deleted: %d", deleted)
			return nil
		},
	}
	if err := app.Run(os.Args); err != nil {
		log.WithError(err).Fatal("Application error")
	}
}
