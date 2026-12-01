package filter

import (
	"fmt"
	"strings"
)

// selfDataDirRulePriority keeps the self-exclusion rule ahead of user rules that
// carry the default priority, so a broad whitelist cannot pull the daemon's own
// data directory back into the index.
const selfDataDirRulePriority = 100

// SelfDataDirRules derives the hard-exclusion rules that keep the daemon's own
// data directory out of the index.
//
// The exclusion is expressed as a volume-relative path_prefix user rule so the
// existing rule pipeline enforces it at every collection entry point (top-down
// scan, unordered skeleton, and live interception) without a second classifier.
// Only the deepest volume root containing dataDir receives a rule: a nested
// mount point owns the path, and the outer volume never reaches it. Paths that
// are not inside any enumerated volume, or that equal a volume root, produce no
// rule.
//
// Volume roots and dataDir are compared by path shape rather than by the host
// platform, so the Windows drive-root and POSIX mount-point forms both resolve
// the same way on any build.
func SelfDataDirRules(dataDir string, volRoots map[uint16]string) []UserRule {
	if strings.TrimSpace(dataDir) == "" || len(volRoots) == 0 {
		return nil
	}

	bestVol := uint16(0)
	bestRootLen := -1
	bestRel := ""
	for volID, root := range volRoots {
		rel, ok := volumeRelative(dataDir, root)
		if !ok {
			continue
		}
		rootLen := len(slashPath(root))
		if rootLen > bestRootLen {
			bestVol, bestRootLen, bestRel = volID, rootLen, rel
		}
	}
	if bestRootLen < 0 {
		return nil
	}
	// A data directory that *is* the volume root has no relative prefix; excluding
	// it would exclude the whole volume, so it is left alone.
	if bestRel == "" || bestRel == "." || strings.HasPrefix(bestRel, "..") {
		return nil
	}

	return []UserRule{{
		ID:       fmt.Sprintf("xift-self-data-dir-%d", bestVol),
		Kind:     RuleKindPathPrefix,
		Pattern:  bestRel,
		Action:   ActionHardExclude,
		Enabled:  true,
		Priority: selfDataDirRulePriority,
	}}
}

// volumeRelative reports dataDir's path below root, using forward-slash
// semantics. The returned rel never has leading or trailing separators.
func volumeRelative(dataDir, root string) (string, bool) {
	data := slashPath(dataDir)
	r := slashPath(root)

	if isDriveRoot(r) {
		drive := r[:2]
		if len(data) < 2 || data[1] != ':' || !strings.EqualFold(data[:2], drive) {
			return "", false
		}
		return strings.TrimPrefix(strings.TrimPrefix(data[2:], "/"), "/"), true
	}

	r = strings.TrimSuffix(r, "/")
	if r == "" {
		// Filesystem root: every absolute path is below it.
		return strings.TrimPrefix(data, "/"), true
	}
	if !strings.HasPrefix(data, r) {
		return "", false
	}
	if len(data) == len(r) {
		return "", true
	}
	if data[len(r)] != '/' {
		return "", false
	}
	return data[len(r)+1:], true
}

// isDriveRoot reports whether p is a Windows drive root in either "C:" or "C:/"
// form.
func isDriveRoot(p string) bool {
	if len(p) == 2 {
		return p[1] == ':'
	}
	return len(p) == 3 && p[1] == ':' && p[2] == '/'
}

// slashPath converts a filesystem path to the forward-slash form the rule engine
// compares against, collapsing repeated separators.
func slashPath(p string) string {
	p = strings.ReplaceAll(p, "\\", "/")
	return collapseSlashes(p)
}
