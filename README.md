# gitclean

A tool to clean up local git branches that have already been merged or squashed into a target branch (default: `main`).

## Requirements
- `git` 2.38 or newer (command-line tool)
- GitHub CLI (`gh`)

## Features
- Deletes local branches that have been merged or squashed into the target branch. "Squashed" means that merging the branch would change nothing in the target; a branch with changes of its own is kept
- Compares branches without touching your working tree, and skips branches checked out in a worktree
- Offers to remove worktrees you no longer need, as a separate question before any branch is checked (see [Worktrees](#worktrees))
- Checks each branch for a merged pull request using GitHub CLI (`gh pr view`); skips branches with open PRs
- Backs up your repository before deleting any branches
- Dry-run mode: preview branches that would be deleted without making changes
- Force mode: delete branches without confirmation
- Specify any target branch to compare against (default: origin/main)
- Configurable log level (debug, info, warn, error) with emoji and timestamped logs
- Fast: only fetches the target branch from origin

## Installation

### Homebrew (macOS/Linux)

```sh
# Add the tap (one-time setup)
brew tap Jossec101/gitclean

# Install gitclean
brew install gitclean
```

### Go Install

```sh
go install github.com/jossec101/gitclean@latest
```

## Development

This project uses [Just](https://github.com/casey/just) as a command runner for development tasks:

```sh
just build          # Build the binary
just test           # Run tests
just release-test   # Test release process
just --list         # Show all available commands
```

## Usage

```sh
gitclean --dryrun           # Show what would be deleted, but do not delete anything
gitclean --force            # Delete branches without asking (worktrees are still asked)
gitclean --target=main      # Use a different target branch (default: origin/main)
gitclean --log-level=debug  # Set log level (debug, info, warn, error)
```

### Worktrees

Before it looks at branches, gitclean lists the worktrees that can go and asks once whether to remove them. It always asks, even with `--force`. Removing a worktree never deletes its branch: the branch is then checked like any other.

A worktree is listed when:
- its folder is gone, or
- its commits are already in the target branch and it has no uncommitted files

It is kept when it is locked, has submodules checked out, contains another worktree, or is the one you run gitclean in. One with a detached HEAD is kept unless the target branch contains its commits. `--log-level=debug` says why each one was kept.

Git deletes ignored files, such as `.env`, along with the worktree, so gitclean names them before it asks. A new worktree with no commits yet looks unused too, so check the date of the last commit or checkout.

## License
MIT
