package github

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var (
	prURLRe = regexp.MustCompile(`https://github\.com/([^/\s]+)/([^/\s]+)/pull/(\d+)`)
	prRefRe = regexp.MustCompile(`^([^/\s]+)/([^/#\s]+)#(\d+)$`)
)

// ParsePR normalizes a PR URL or "owner/repo#N" into the key "owner/repo#N",
// the PR identity used everywhere.
func ParsePR(ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	m := prURLRe.FindStringSubmatch(ref)
	if m == nil {
		m = prRefRe.FindStringSubmatch(ref)
	}
	if m == nil {
		return "", fmt.Errorf("not a GitHub PR reference: %q (use a PR URL or owner/repo#N)", ref)
	}
	n, _ := strconv.Atoi(m[3])
	return fmt.Sprintf("%s/%s#%d", m[1], m[2], n), nil
}

// SplitKey splits "owner/repo#N".
func SplitKey(key string) (owner, repo string, number int, err error) {
	m := prRefRe.FindStringSubmatch(key)
	if m == nil {
		return "", "", 0, fmt.Errorf("invalid PR key %q", key)
	}
	number, _ = strconv.Atoi(m[3])
	return m[1], m[2], number, nil
}

func sortStrings(s []string) { sort.Strings(s) }
