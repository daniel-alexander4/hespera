package pathguard

import (
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
)

func ResolveExistingUnderRoot(root, target string) (string, error) {
	root = filepath.Clean(strings.TrimSpace(root))
	target = filepath.Clean(strings.TrimSpace(target))
	if root == "" || target == "" {
		return "", fmt.Errorf("invalid path input")
	}

	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	resolvedTarget, err := filepath.EvalSymlinks(target)
	if err != nil {
		return "", err
	}
	if !WithinRoot(resolvedTarget, resolvedRoot) {
		return "", fmt.Errorf("path is outside root")
	}
	return resolvedTarget, nil
}

func WithinRoot(target, root string) bool {
	target = filepath.Clean(strings.TrimSpace(target))
	root = filepath.Clean(strings.TrimSpace(root))
	if target == "" || root == "" {
		return false
	}
	if target == root {
		return true
	}
	return strings.HasPrefix(target+string(os.PathSeparator), root+string(os.PathSeparator))
}

// ResolveLibraryRoot resolves a library root and the media root through any
// symlinks and checks the one lies under the other. Scanners walk and filter
// by the RESOLVED root because every row stores a symlink-resolved path
// (ResolveExistingUnderRoot): a prefix filter built from an unresolved root
// matches no row, so relink and prune would never run — and filepath.WalkDir
// does not descend a symlinked root at all.
func ResolveLibraryRoot(mediaRoot, root string) (resolvedRoot, resolvedMedia string, err error) {
	resolvedMedia, err = filepath.EvalSymlinks(filepath.Clean(strings.TrimSpace(mediaRoot)))
	if err != nil {
		return "", "", fmt.Errorf("media root: %w", err)
	}
	resolvedRoot, err = filepath.EvalSymlinks(filepath.Clean(strings.TrimSpace(root)))
	if err != nil {
		return "", "", fmt.Errorf("library root: %w", err)
	}
	if !WithinRoot(resolvedRoot, resolvedMedia) {
		return "", "", fmt.Errorf("root_path must be under %s (got %s)", resolvedMedia, resolvedRoot)
	}
	return resolvedRoot, resolvedMedia, nil
}

// WithinAny reports whether target lies at or under any of dirs.
func WithinAny(target string, dirs []string) bool {
	for _, d := range dirs {
		if WithinRoot(target, d) {
			return true
		}
	}
	return false
}

// WalkErrSkip is the scanners' shared response to a filepath.WalkDir error.
// An error on the walk root itself (d == nil, or p == root) aborts the walk —
// nothing under it can be enumerated. An error anywhere below is logged, the
// path is recorded in *skipped, and the walk continues past it: files under a
// directory that could not be read are UNKNOWN, not missing, so callers must
// pass skipped to their relink/prune passes (WithinAny) rather than let one
// unreadable folder either abort the scan or prune everything beneath it.
func WalkErrSkip(root, p string, d fs.DirEntry, walkErr error, skipped *[]string) error {
	if d == nil || filepath.Clean(p) == filepath.Clean(root) {
		return walkErr
	}
	slog.Warn("scan: unreadable path skipped", "path", p, "err", walkErr)
	*skipped = append(*skipped, filepath.Clean(p))
	if d.IsDir() {
		return fs.SkipDir
	}
	return nil
}
