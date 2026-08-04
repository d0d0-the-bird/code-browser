package gitrepo

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var hunkPattern = regexp.MustCompile(`^@@ -\d+(?:,\d+)? \+(\d+)(?:,\d+)? @@`)

func statusKind(indexStatus, worktreeStatus string) string {
	if indexStatus == "?" && worktreeStatus == "?" {
		return "untracked"
	}
	if indexStatus == "U" || worktreeStatus == "U" || (indexStatus == "A" && worktreeStatus == "A") || (indexStatus == "D" && worktreeStatus == "D") {
		return "conflict"
	}
	statuses := indexStatus + worktreeStatus
	for _, candidate := range []struct{ code, label string }{
		{"R", "renamed"}, {"C", "copied"}, {"D", "deleted"}, {"A", "added"},
		{"T", "type changed"}, {"M", "modified"},
	} {
		if strings.Contains(statuses, candidate.code) {
			return candidate.label
		}
	}
	return "changed"
}

func makeDiffResult(relative, diff string, entry *StatusEntry) DiffResult {
	additions, deletions := diffLineCounts(diff)
	result := DiffResult{Path: relative, Diff: diff, Additions: additions, Deletions: deletions}
	if entry == nil {
		return result
	}
	kind := entry.Kind
	status := strings.TrimSpace(entry.WorktreeStatus)
	if status == "" {
		status = strings.TrimSpace(entry.IndexStatus)
	}
	if status == "?" || status == "??" || kind == "untracked" {
		status = "U"
	} else if status != "" {
		status = strings.ToUpper(status[:1])
	}
	result.Status = &status
	result.Kind = &kind
	return result
}

func makeCommitDiffResult(relative, diff string, file *CommitFile) DiffResult {
	additions, deletions := diffLineCounts(diff)
	result := DiffResult{Path: relative, Diff: diff, Additions: additions, Deletions: deletions}
	if file != nil {
		status := strings.ToUpper(file.Status[:1])
		kind := statusKind(status, " ")
		result.Status = &status
		result.Kind = &kind
	}
	return result
}

func diffLineCounts(diff string) (int, int) {
	additions := 0
	deletions := 0
	inHunk := false
	for _, line := range strings.Split(diff, "\n") {
		switch {
		case strings.HasPrefix(line, "diff --git "):
			inHunk = false
		case strings.HasPrefix(line, "@@ "):
			inHunk = true
		case inHunk && strings.HasPrefix(line, "+"):
			additions++
		case inHunk && strings.HasPrefix(line, "-"):
			deletions++
		}
	}
	return additions, deletions
}

func DiffLineChanges(diff string, lineCount int) []LineChange {
	changes := []LineChange{}
	newLine := 0
	deletedCount := 0
	addedLines := []int{}
	inHunk := false
	flush := func() {
		paired := min(deletedCount, len(addedLines))
		for _, line := range addedLines[:paired] {
			changes = append(changes, LineChange{Line: line, Kind: "modified"})
		}
		for _, line := range addedLines[paired:] {
			changes = append(changes, LineChange{Line: line, Kind: "added"})
		}
		if deletedCount > paired {
			anchor := min(max(1, newLine), max(1, lineCount))
			changes = append(changes, LineChange{Line: anchor, Kind: "deleted"})
		}
		deletedCount = 0
		addedLines = addedLines[:0]
	}
	for _, line := range strings.Split(diff, "\n") {
		if match := hunkPattern.FindStringSubmatch(line); match != nil {
			flush()
			newLine, _ = strconv.Atoi(match[1])
			inHunk = true
			continue
		}
		switch {
		case strings.HasPrefix(line, "diff --git "):
			flush()
			inHunk = false
		case !inHunk || strings.HasPrefix(line, `\`):
		case strings.HasPrefix(line, "-"):
			deletedCount++
		case strings.HasPrefix(line, "+"):
			addedLines = append(addedLines, newLine)
			newLine++
		default:
			flush()
			newLine++
		}
	}
	flush()
	order := map[string]int{"deleted": 0, "modified": 1, "added": 2}
	sort.Slice(changes, func(left, right int) bool {
		if changes[left].Line != changes[right].Line {
			return changes[left].Line < changes[right].Line
		}
		return order[changes[left].Kind] < order[changes[right].Kind]
	})
	return changes
}

func newFileDiff(relative, content string) string {
	if content == "" {
		return ""
	}
	lines := splitLinesKeepEnds(content)
	rangeValue := fmt.Sprintf("1,%d", len(lines))
	if len(lines) == 1 {
		rangeValue = "1"
	}
	var result strings.Builder
	result.WriteString("--- /dev/null\n")
	result.WriteString("+++ b/" + relative + "\n")
	result.WriteString("@@ -0,0 +" + rangeValue + " @@\n")
	for _, line := range lines {
		result.WriteByte('+')
		result.WriteString(line)
	}
	return result.String()
}

func splitLinesKeepEnds(content string) []string {
	var lines []string
	for len(content) > 0 {
		index := strings.IndexByte(content, '\n')
		if index < 0 {
			lines = append(lines, content)
			break
		}
		lines = append(lines, content[:index+1])
		content = content[index+1:]
	}
	return lines
}
