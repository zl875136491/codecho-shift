package shift

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/zl875136491/codecho-shift/store"
)

const maxHandoffFiles = 64
const maxHandoffFileBytes = 4 << 20
const maxCheckoutReadBytes = 16 << 20

func localGit(ctx context.Context, dir string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-c", "core.fsmonitor=false", "--no-optional-locks", "-C", dir}, args...)...)
	for _, value := range cmd.Environ() {
		name, _, _ := strings.Cut(value, "=")
		switch name {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_PREFIX":
			continue
		}
		cmd.Env = append(cmd.Env, value)
	}
	return cmd.Output()
}

func checkoutAt(ctx context.Context, workDir, repoID string) store.CheckoutSnapshot {
	if workDir == "" {
		return store.CheckoutSnapshot{}
	}
	rev := func(args ...string) string {
		out, err := localGit(ctx, workDir, args...)
		if err != nil {
			return ""
		}
		return strings.TrimSuffix(string(out), "\n")
	}
	c := store.CheckoutSnapshot{Root: workDir, RepoID: repoID}
	if top := rev("rev-parse", "--show-toplevel"); top != "" {
		c.Root = CanonicalWorkDir(top)
		c.Branch = rev("symbolic-ref", "--quiet", "--short", "HEAD")
		c.Head = rev("rev-parse", "--verify", "HEAD")
		if common := rev("rev-parse", "--path-format=absolute", "--git-common-dir"); common != "" {
			c.Family = checkoutFamily(common)
		}
	}
	return c
}

func checkoutFamily(commonDir string) string {
	digest := sha256.Sum256([]byte(CanonicalWorkDir(commonDir)))
	return hex.EncodeToString(digest[:])
}

func repoFamilyAt(ctx context.Context, dir string) string {
	common := filepath.Join(dir, ".git")
	info, err := os.Stat(common)
	if err != nil {
		return ""
	}
	if info.IsDir() {
		return checkoutFamily(common)
	}
	return checkoutAt(ctx, dir, "").Family
}

func collectCheckout(ctx context.Context, c store.CheckoutSnapshot) (store.CheckoutSnapshot, error) {
	if c.Family == "" {
		return c, errors.New("publishing a handoff requires a bound Git checkout")
	}
	raw, err := localGit(ctx, c.Root, "status", "--porcelain=v1", "-z", "--no-renames", "--untracked-files=all")
	if err != nil {
		return c, err
	}
	root, err := os.OpenRoot(c.Root)
	if err != nil {
		return c, err
	}
	defer root.Close()
	remaining := int64(maxCheckoutReadBytes)
	for record := range bytes.SplitSeq(raw, []byte{0}) {
		if len(record) < 4 {
			continue
		}
		if len(c.Files) == maxHandoffFiles {
			c.FilesOmitted = true
			break
		}
		name, status := string(record[3:]), string(record[:2])
		if !utf8.ValidString(name) || !fs.ValidPath(name) || name == "." || len(name) > 512 {
			c.FilesOmitted = true
			continue
		}
		file := store.HandoffFile{Path: name, Status: status, Digest: fingerprint(root, name, &remaining)}
		if file.Digest == "" {
			c.FilesOmitted = true
		}
		if status[0] != ' ' && status[0] != '?' {
			file.Index = indexRecord(ctx, c.Root, name)
		}
		c.Files = append(c.Files, file)
	}
	// A concurrent commit can invalidate the baseline captured before status.
	if latest := checkoutAt(ctx, c.Root, c.RepoID); latest.Head != c.Head || latest.Branch != c.Branch || latest.Family != c.Family {
		return c, errors.New("checkout changed while capturing handoff; retry after Git operations finish")
	}
	return c, nil
}

func indexRecord(ctx context.Context, root, name string) string {
	out, err := localGit(ctx, root, "--literal-pathspecs", "ls-files", "--stage", "-z", "--", name)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(out)
	return hex.EncodeToString(sum[:])
}

func fingerprint(root *os.Root, name string, remaining *int64) string {
	info, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return "absent"
	}
	if err != nil {
		return ""
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := root.Readlink(name)
		if err != nil {
			return ""
		}
		sum := sha256.Sum256([]byte(target))
		return "link:" + hex.EncodeToString(sum[:])
	}
	if !info.Mode().IsRegular() || info.Size() > maxHandoffFileBytes || info.Size() > *remaining {
		return ""
	}
	f, err := root.Open(name)
	if err != nil {
		return ""
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return ""
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, info.Size()+1))
	*remaining -= n
	if err != nil || n != info.Size() {
		return ""
	}
	if info.Mode()&0o111 != 0 {
		return "exec:" + hex.EncodeToString(h.Sum(nil))
	}
	return "file:" + hex.EncodeToString(h.Sum(nil))
}

type CheckoutComparison struct {
	Status         string   `json:"status"`
	CommitRelation string   `json:"commit_relation"`
	MissingFiles   []string `json:"missing_files,omitempty"`
	DifferentFiles []string `json:"different_files,omitempty"`
	DifferentIndex []string `json:"different_index,omitempty"`
	UnknownFiles   []string `json:"unknown_files,omitempty"`
	Incomplete     bool     `json:"incomplete,omitempty"`
}

func compareCheckout(ctx context.Context, published, current store.CheckoutSnapshot) CheckoutComparison {
	c := CheckoutComparison{Status: "unknown", CommitRelation: "unknown", Incomplete: published.FilesOmitted}
	if published.Family == "" || current.Family == "" {
		return c
	}
	if published.Family != current.Family {
		// A clone may share the same history without sharing Git's common directory.
		if published.Head == "" || current.Head == "" {
			c.Status = "different_repository"
			return c
		}
		if _, err := localGit(ctx, current.Root, "cat-file", "-e", published.Head+"^{commit}"); err != nil {
			c.Status = "different_repository"
			return c
		}
	}
	switch {
	case published.Head == current.Head && published.Head != "":
		c.CommitRelation = "same"
	case published.Head != "" && current.Head != "":
		if _, err := localGit(ctx, current.Root, "merge-base", "--is-ancestor", published.Head, current.Head); err == nil {
			c.CommitRelation = "contains_published_head"
		} else {
			var exit *exec.ExitError
			if errors.As(err, &exit) && exit.ExitCode() == 1 {
				c.CommitRelation = "missing_published_head"
			}
		}
	}
	root, err := os.OpenRoot(current.Root)
	if err != nil {
		return c
	}
	defer root.Close()
	remaining := int64(maxCheckoutReadBytes)
	for _, file := range published.Files {
		actual := fingerprint(root, file.Path, &remaining)
		switch {
		case actual == "" || file.Digest == "":
			c.UnknownFiles = append(c.UnknownFiles, file.Path)
		case actual == file.Digest:
		case actual == "absent":
			c.MissingFiles = append(c.MissingFiles, file.Path)
		default:
			c.DifferentFiles = append(c.DifferentFiles, file.Path)
		}
		if file.Index != "" && indexRecord(ctx, current.Root, file.Path) != file.Index {
			c.DifferentIndex = append(c.DifferentIndex, file.Path)
		}
	}
	switch {
	case c.CommitRelation == "missing_published_head" || len(c.MissingFiles)+len(c.DifferentFiles)+len(c.DifferentIndex) > 0:
		c.Status = "changes_missing_or_different"
	case c.Incomplete || len(c.UnknownFiles) != 0 || c.CommitRelation == "unknown":
		c.Status = "partial"
	default:
		c.Status = "published_changes_present"
	}
	return c
}
