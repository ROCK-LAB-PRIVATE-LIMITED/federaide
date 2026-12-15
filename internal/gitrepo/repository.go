package gitrepo

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/i18n"
	"github.com/rock-lab/fedlite/internal/teamgit"
)

const HistoryPage = 80

type Repository struct {
	Root      string
	CommonDir string
	TeamPaths *config.Paths
	lowMemory bool
}

type File struct {
	Path, OldPath string
	Status        byte
	Staged        bool
}

func (f File) paths() []string {
	if f.OldPath != "" {
		return []string{f.OldPath, f.Path}
	}
	return []string{f.Path}
}

type Commit struct {
	ID, ShortID, Date, Author, Subject, Tags string
}

type Branch struct {
	Name    string
	Current bool
}

type Snapshot struct {
	Branch          string
	Head            string
	Files           []File
	Branches        []Branch
	Commits         []Commit
	MoreHistory     bool
	FilesTruncated  bool
	Remote          string
	Ahead, Behind   int
	HasRemoteCounts bool
	MergeInProgress bool
	LastSubject     string
}

type Diff struct {
	Text      string
	Truncated bool
}

// TrackedFiles reads the index, including staged additions. The status
// snapshot lists only working tree changes and cannot identify clean files.
func (r Repository) TrackedFiles(ctx context.Context) ([]string, bool, error) {
	out, limited, err := r.run(ctx, "ls-files", "-z", "--cached", "--deduplicate")
	if err != nil {
		return nil, false, gitError(out, err)
	}
	paths := strings.Split(out, "\x00")
	return paths[:len(paths)-1], limited, nil
}

func Open(ctx context.Context, dir string, lowMemory bool) (Repository, error) {
	if _, err := exec.LookPath("git"); err != nil {
		return Repository{}, errors.New(i18n.T("ide_git_missing", "Git is unavailable. This view requires the git executable on PATH."))
	}
	repo := Repository{Root: dir, lowMemory: lowMemory}
	out, _, err := repo.run(ctx, "rev-parse", "--show-toplevel")
	if err != nil {
		if ctx.Err() == nil && strings.Contains(out, "not a git repository") {
			return Repository{}, nil
		}
		return Repository{}, gitError(out, err)
	}
	repo.Root = strings.TrimSuffix(out, "\n")
	common, err := repo.read(ctx, "rev-parse", "--git-common-dir")
	if err != nil {
		return Repository{}, err
	}
	repo.CommonDir = filepath.FromSlash(strings.TrimSuffix(common, "\n"))
	if !filepath.IsAbs(repo.CommonDir) {
		repo.CommonDir = filepath.Join(repo.Root, repo.CommonDir)
	}
	if resolved, err := filepath.EvalSymlinks(repo.CommonDir); err == nil {
		repo.CommonDir = resolved
	}
	return repo, nil
}

func Init(ctx context.Context, dir string) error {
	return (Repository{Root: dir}).Do(ctx, "init")
}

func (r Repository) run(ctx context.Context, args ...string) (string, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"--no-pager", "--literal-pathspecs", "-c", "core.fsmonitor=false", "-c", "color.ui=false"}, args...)...)
	cmd.Dir = r.Root
	for _, kv := range cmd.Environ() {
		key, _, _ := strings.Cut(kv, "=")
		switch key {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_INDEX_FILE", "GIT_PREFIX",
			"GIT_NAMESPACE", "LC_ALL", "GIT_TERMINAL_PROMPT":
			continue
		}
		cmd.Env = append(cmd.Env, kv)
	}
	cmd.Env = append(cmd.Env, "LC_ALL=C", "GIT_TERMINAL_PROMPT=0")
	buf := &boundedOutput{limit: r.outputLimit()}
	stderr := &boundedOutput{limit: 16 << 10}
	cmd.Stdout, cmd.Stderr = buf, stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil && stderr.buf.Len() != 0 {
		return buf.buf.String() + stderr.buf.String(), buf.truncated, err
	}
	return buf.buf.String(), buf.truncated, err
}

func (r Repository) outputLimit() int {
	if r.lowMemory {
		return 256 << 10
	}
	return 2 << 20
}

type boundedOutput struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (b *boundedOutput) Write(p []byte) (int, error) {
	n := min(len(p), b.limit-b.buf.Len())
	b.truncated = b.truncated || n < len(p)
	_, err := b.buf.Write(p[:n])
	return len(p), err
}

func gitError(out string, err error) error {
	if out = strings.TrimSpace(out); out != "" {
		return errors.New(out[:min(4096, len(out))])
	}
	return err
}

func (r Repository) read(ctx context.Context, args ...string) (string, error) {
	out, _, err := r.run(ctx, args...)
	if err != nil {
		return "", gitError(out, err)
	}
	return out, nil
}

func (r Repository) Do(ctx context.Context, args ...string) error {
	_, err := r.read(ctx, args...)
	return err
}

func (r Repository) Commit(ctx context.Context, ks *config.Keystore, message string, amend bool) error {
	if !ks.ManagedSecretsConfigured() && r.TeamPaths == nil {
		args := []string{"commit"}
		if amend {
			args = append(args, "--amend")
		}
		return r.Do(ctx, append(args, "-m", message)...)
	}
	return teamgit.CommitStaged(ctx, r.Root, ks, r.TeamPaths != nil, amend, message)
}

func (r Repository) Snapshot(ctx context.Context, page int) (Snapshot, error) {
	var s Snapshot
	head, _, _ := r.run(ctx, "rev-parse", "--verify", "HEAD")
	if id := strings.TrimSpace(head); isCommitID(id) {
		s.Head = id
	}
	branch, _, err := r.run(ctx, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err == nil {
		s.Branch = strings.TrimSpace(branch)
	}
	out, limited, err := r.run(ctx, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		return s, gitError(out, err)
	}
	s.Files, s.FilesTruncated = parseStatus(out), limited
	if out, err = r.read(ctx, "for-each-ref", "--format=%(HEAD)%00%(refname:short)", "refs/heads"); err != nil {
		return s, err
	}
	for line := range strings.SplitSeq(strings.TrimSuffix(out, "\n"), "\n") {
		flag, name, ok := strings.Cut(line, "\x00")
		if ok {
			s.Branches = append(s.Branches, Branch{Name: name, Current: flag == "*"})
		}
	}
	historyArgs := []string{"log", "--all", "--decorate=short", "--decorate-refs=refs/tags/*",
		"--max-count=" + strconv.Itoa(HistoryPage+1), "--skip=" + strconv.Itoa(page*HistoryPage),
		"--format=%H%x00%h%x00%as%x00%an%x00%s%x00%D", "-z"}
	if s.Head != "" {
		historyArgs = append(historyArgs, "HEAD")
	}
	if out, _, err = r.run(ctx, historyArgs...); err != nil {
		return s, gitError(out, err)
	}
	fields := strings.Split(out, "\x00")
	for len(fields) >= 7 && isCommitID(fields[0]) {
		s.Commits = append(s.Commits, Commit{fields[0], fields[1], fields[2], fields[3], fields[4], fields[5]})
		fields = fields[6:]
	}
	if len(s.Commits) > HistoryPage {
		s.MoreHistory = true
		s.Commits = s.Commits[:HistoryPage]
	}
	if s.Head != "" {
		subject, _, _ := r.run(ctx, "show", "-s", "--format=%s", s.Head)
		s.LastSubject = strings.TrimSuffix(subject, "\n")
	}
	_, _, err = r.run(ctx, "rev-parse", "--verify", "--quiet", "MERGE_HEAD")
	s.MergeInProgress = err == nil
	s.Remote = r.remoteURL(ctx)
	if s.Remote != "" && s.Branch != "" && s.Head != "" {
		out, _, err = r.run(ctx, "rev-list", "--left-right", "--count", "HEAD...refs/remotes/origin/"+s.Branch)
		if parts := strings.Fields(out); err == nil && len(parts) == 2 {
			s.Ahead, _ = strconv.Atoi(parts[0])
			s.Behind, _ = strconv.Atoi(parts[1])
			s.HasRemoteCounts = true
		}
	}
	return s, ctx.Err()
}

func parseStatus(raw string) []File {
	fields := strings.Split(raw, "\x00")
	// The final field is either empty or an incomplete record.
	fields = fields[:len(fields)-1]
	var files []File
	for len(fields) > 0 {
		record := fields[0]
		fields = fields[1:]
		if len(record) < 4 {
			continue
		}
		x, y, p := record[0], record[1], record[3:]
		var old string
		if x == 'R' || x == 'C' || y == 'R' || y == 'C' {
			if len(fields) == 0 {
				break
			}
			old, fields = fields[0], fields[1:]
		}
		if x == '?' || x == 'U' || y == 'U' || x == 'A' && y == 'A' || x == 'D' && y == 'D' {
			status := byte('U')
			if x == '?' {
				status = '?'
			}
			files = append(files, File{Path: p, Status: status})
			continue
		}
		if x != ' ' {
			files = append(files, File{Path: p, OldPath: old, Status: x, Staged: true})
		}
		if y != ' ' {
			files = append(files, File{Path: p, OldPath: old, Status: y})
		}
	}
	return files
}

func isCommitID(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for _, c := range s {
		if !strings.ContainsRune("0123456789abcdef", c) {
			return false
		}
	}
	return true
}

func (r Repository) commitDiffArgs(ctx context.Context, id string, flags ...string) ([]string, error) {
	if !isCommitID(id) {
		return nil, errors.New(i18n.T("ide_git_invalid_commit", "Select a commit from the history."))
	}
	parents, err := r.read(ctx, "rev-list", "--parents", "-n1", id)
	if err != nil {
		return nil, err
	}
	fields := strings.Fields(parents)
	if len(fields) > 1 {
		args := append([]string{"diff"}, flags...)
		return append(args, fields[1], id), nil
	}
	args := append([]string{"diff-tree", "--root", "--no-commit-id", "-r"}, flags...)
	return append(args, id), nil
}

func (r Repository) CommitFiles(ctx context.Context, id string) ([]File, bool, error) {
	args, err := r.commitDiffArgs(ctx, id, "--name-status", "-z", "-M")
	if err != nil {
		return nil, false, err
	}
	out, truncated, err := r.run(ctx, args...)
	if err != nil {
		return nil, false, gitError(out, err)
	}
	fields := strings.Split(out, "\x00")
	fields = fields[:len(fields)-1]
	var files []File
	for len(fields) >= 2 && len(fields[0]) != 0 {
		status, file := fields[0][0], fields[1]
		fields = fields[2:]
		entry := File{Status: status, Path: file}
		if status == 'R' || status == 'C' {
			if len(fields) == 0 {
				break
			}
			entry.OldPath, entry.Path = file, fields[0]
			fields = fields[1:]
		}
		files = append(files, entry)
	}
	return files, truncated, nil
}

func (r Repository) Diff(ctx context.Context, id string, staged bool, file *File) (Diff, error) {
	flags := []string{"--no-ext-diff", "--no-textconv", "--no-color", "-p", "-M"}
	var args []string
	if id != "" {
		var err error
		args, err = r.commitDiffArgs(ctx, id, flags...)
		if err != nil {
			return Diff{}, err
		}
	} else {
		args = append([]string{"diff"}, flags...)
		if staged {
			args = append(args, "--cached")
		}
	}
	args = append(args, "--")
	if file != nil {
		if id == "" && file.Status == '?' {
			args = append([]string{"diff", "--no-index", "--no-ext-diff", "--no-textconv", "--"}, os.DevNull, file.Path)
			out, limited, err := r.run(ctx, args...)
			var state *exec.ExitError
			if err != nil && !(errors.As(err, &state) && state.ExitCode() == 1) {
				return Diff{}, gitError(out, err)
			}
			return Diff{out, limited}, nil
		}
		args = append(args, file.paths()...)
	}
	out, limited, err := r.run(ctx, args...)
	if err != nil {
		return Diff{}, gitError(out, err)
	}
	return Diff{out, limited}, nil
}

// WorktreeDiff appends previews for untracked files, which git diff omits.
func (r Repository) WorktreeDiff(ctx context.Context, files []File) (Diff, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	diff, err := r.Diff(ctx, "", false, nil)
	if err != nil || diff.Truncated {
		return diff, err
	}
	var full strings.Builder
	full.WriteString(diff.Text)
	for _, file := range files {
		if file.Status != '?' {
			continue
		}
		preview, err := r.Diff(ctx, "", false, &file)
		if err != nil {
			return Diff{Text: full.String()}, err
		}
		remaining := r.outputLimit() - full.Len()
		full.WriteString(preview.Text[:min(remaining, len(preview.Text))])
		if preview.Truncated || len(preview.Text) >= remaining {
			return Diff{Text: full.String(), Truncated: true}, nil
		}
	}
	return Diff{Text: full.String()}, nil
}

func (r Repository) SetAllStaged(ctx context.Context, stage bool, head string) error {
	out, err := r.read(ctx, "diff", "--name-only", "--diff-filter=U", "-z")
	if err != nil {
		return err
	}
	if out != "" {
		return errors.New(i18n.T("ide_git_resolve_before_bulk", "Resolve conflicts individually before staging or unstaging all files."))
	}
	switch {
	case stage:
		return r.Do(ctx, "add", "-A")
	case head != "":
		return r.Do(ctx, "reset", "-q", "HEAD", "--", ".")
	default:
		return r.Do(ctx, "rm", "-r", "-q", "-f", "--cached", "--ignore-unmatch", "--", ".")
	}
}

func (r Repository) StageResolution(ctx context.Context, path string) error {
	out, err := r.read(ctx, "diff", "--name-only", "--diff-filter=U", "-z", "--", path)
	if err != nil {
		return err
	}
	if out != path+"\x00" {
		return errors.New(i18n.T("ide_git_conflict_stale", "This file is no longer listed as conflicted."))
	}
	out, truncated, err := r.run(ctx, "-c", "core.whitespace=-blank-at-eol,-blank-at-eof,-space-before-tab,-indent-with-non-tab,-tab-in-indent", "diff", "--no-ext-diff", "--no-textconv", "--check", "--", path)
	if strings.Contains(out, "leftover conflict marker") {
		return errors.New(i18n.T("ide_git_conflict_markers", "Remove the conflict markers and save before staging this resolution."))
	}
	if err != nil {
		return gitError(out, err)
	}
	if truncated {
		return errors.New(i18n.T("ide_git_conflict_check_incomplete", "Git could not finish checking this resolution."))
	}
	return r.Stage(ctx, []File{{Path: path}})
}

func (r Repository) Stage(ctx context.Context, files []File) error {
	args := []string{"add", "-A", "--"}
	for _, file := range files {
		args = append(args, file.paths()...)
	}
	if len(files) == 0 {
		return nil
	}
	return r.Do(ctx, args...)
}

func (r Repository) Unstage(ctx context.Context, head string, files []File) error {
	if len(files) == 0 {
		return nil
	}
	args := []string{"reset", "-q", "HEAD", "--"}
	if head == "" {
		args = []string{"rm", "-q", "-f", "--cached", "--ignore-unmatch", "--"}
	}
	for _, file := range files {
		args = append(args, file.paths()...)
	}
	return r.Do(ctx, args...)
}

func (r Repository) Discard(ctx context.Context, files []File) error {
	var tracked, untracked []string
	for _, file := range files {
		if file.Status == '?' {
			untracked = append(untracked, file.Path)
		} else {
			tracked = append(tracked, file.Path)
		}
	}
	if len(tracked) != 0 {
		if err := r.Do(ctx, append([]string{"checkout", "--"}, tracked...)...); err != nil {
			return err
		}
	}
	if len(untracked) != 0 {
		return r.Do(ctx, append([]string{"clean", "-f", "--"}, untracked...)...)
	}
	return nil
}
