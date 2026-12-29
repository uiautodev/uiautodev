package update

import (
	"regexp"
	"strconv"
	"strings"
)

func isNewer(latest, current string) bool {
	cmp, ok := compareVersions(latest, current)
	return ok && cmp > 0
}

func compareVersions(a, b string) (int, bool) {
	av, ok := parseVersion(NormalizeVersion(a))
	if !ok {
		return 0, false
	}
	bv, ok := parseVersion(NormalizeVersion(b))
	if !ok {
		return 0, false
	}
	for i := 0; i < 3; i++ {
		if av.nums[i] != bv.nums[i] {
			if av.nums[i] > bv.nums[i] {
				return 1, true
			}
			return -1, true
		}
	}
	if av.pre == bv.pre {
		return 0, true
	}
	if av.pre == "" {
		return 1, true
	}
	if bv.pre == "" {
		return -1, true
	}
	if av.pre > bv.pre {
		return 1, true
	}
	return -1, true
}

func isSemver(value string) bool {
	_, ok := parseVersion(NormalizeVersion(value))
	return ok
}

var gitDescribePattern = regexp.MustCompile(`-\d+-g[0-9a-f]+$`)

// stripGitDescribe turns versions produced by `git describe` (for example
// 1.0.4-2-gabc123-dirty) into their base release version for comparison.
func stripGitDescribe(value string) string {
	value = strings.TrimSuffix(value, "-dirty")
	if match := gitDescribePattern.FindStringIndex(value); match != nil {
		return value[:match[0]]
	}
	return value
}

// NormalizeVersion turns a version produced by `git describe` into the release
// version it derives from: "1.0.4-2-gabc123-dirty" becomes "1.0.4". Values from
// other version namespaces, such as the independently versioned npm-1.2.3
// registry tag, lose only the derived suffix and stay unrecognized instead of
// being compared as if they were app versions.
func NormalizeVersion(value string) string {
	return stripGitDescribe(strings.TrimSpace(value))
}

func isDevVersion(value string) bool {
	value = strings.TrimSpace(value)
	if !isSemver(value) {
		return true
	}
	return strings.Contains(value, "-dirty") || gitDescribePattern.MatchString(value)
}

type version struct {
	nums [3]int
	pre  string
}

func parseVersion(value string) (version, bool) {
	value = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(value), "v"))
	if value == "" {
		return version{}, false
	}
	if i := strings.IndexByte(value, '+'); i >= 0 {
		value = value[:i]
	}
	pre := ""
	if i := strings.IndexByte(value, '-'); i >= 0 {
		pre = value[i+1:]
		value = value[:i]
	}
	parts := strings.Split(value, ".")
	if len(parts) == 0 || len(parts) > 3 {
		return version{}, false
	}
	var out version
	for i, part := range parts {
		if part == "" {
			return version{}, false
		}
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return version{}, false
		}
		out.nums[i] = n
	}
	out.pre = pre
	return out, true
}
