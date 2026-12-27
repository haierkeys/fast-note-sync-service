package util

import (
	"encoding/json"
	"errors"
	"reflect"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Split only on complete delimiter lines. Keep the original line endings.
func frontmatterParts(s string) (open, raw, close, body string) {
	for _, prefix := range []string{"---\n", "---\r\n"} {
		if !strings.HasPrefix(s, prefix) {
			continue
		}
		for pos := len(prefix); pos < len(s); {
			line, rest, found := strings.Cut(s[pos:], "\n")
			end := len(s) - len(rest)
			if strings.TrimSuffix(line, "\r") == "---" {
				return prefix, s[len(prefix):pos], s[pos:end], rest
			}
			if !found {
				break
			}
			pos = end
		}
	}
	return "", "", "", s
}

// PrependAfterFrontmatter inserts text without re-encoding the header.
func PrependAfterFrontmatter(s, text string) string {
	if text == "" {
		return s
	}
	open, _, close, body := frontmatterParts(s)
	prefix := s[:len(s)-len(body)]
	if close != "" && !strings.HasSuffix(close, "\n") {
		prefix += open[3:]
	}
	return prefix + text + body
}

var errUnsafeEdit = errors.New("cannot edit frontmatter without changing unrelated YAML")

// EditFrontmatter changes only complete top-level entries. Refuse edits that
// cannot be verified instead of silently rewriting or dropping the header.
func EditFrontmatter(s string, updates map[string]interface{}, remove []string) (string, error) {
	open, raw, close, body := frontmatterParts(s)
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(raw), &doc); err != nil {
		return "", err
	}
	values := map[string]interface{}{}
	var entries []*yaml.Node
	if len(doc.Content) != 0 {
		root := doc.Content[0]
		if root.Kind != yaml.MappingNode {
			return "", errUnsafeEdit
		}
		if err := root.Decode(&values); err != nil {
			return "", err
		}
		entries = root.Content
	}
	// Normalize only incoming JSON values, including integral float64s.
	encoded, err := yaml.Marshal(updates)
	if err != nil {
		return "", err
	}
	var normalized map[string]interface{}
	if err := yaml.Unmarshal(encoded, &normalized); err != nil {
		return "", err
	}
	want := MergeFrontmatter(values, normalized, remove)
	if reflect.DeepEqual(values, want) {
		return s, nil
	}
	if open == "" {
		open, close = "---\n", "---\n"
	}
	lines := strings.SplitAfter(raw, "\n")
	for i := 0; i < len(entries); i += 2 {
		key, value := entries[i], entries[i+1]
		next, keep := want[key.Value]
		if keep && reflect.DeepEqual(values[key.Value], next) {
			continue
		}
		if key.Column != 1 || key.Line != value.Line || value.Anchor != "" ||
			value.Style&(yaml.LiteralStyle|yaml.FoldedStyle|yaml.TaggedStyle) != 0 {
			return "", errUnsafeEdit
		}
		line := lines[key.Line-1]
		if !keep {
			lines[key.Line-1] = ""
			continue
		}
		runes := []rune(line)
		if value.Column < 1 || value.Column-1 > len(runes) {
			return "", errUnsafeEdit
		}
		start := len(string(runes[:value.Column-1]))
		end := len(strings.TrimRight(line, "\r\n"))
		if value.LineComment != "" {
			end = strings.LastIndex(line, value.LineComment)
		}
		if end < start {
			return "", errUnsafeEdit
		}
		end = start + len(strings.TrimRight(line[start:end], " \t"))
		replacement, err := json.Marshal(next)
		if err != nil {
			return "", err
		}
		text := string(replacement)
		if str, ok := next.(string); ok && value.Style == yaml.SingleQuotedStyle && !strings.ContainsAny(str, "\r\n") {
			text = "'" + strings.ReplaceAll(str, "'", "''") + "'"
		}
		if start > 0 && line[start-1] == ':' {
			text = " " + text
		}
		lines[key.Line-1] = line[:start] + text + line[end:]
	}
	var added []string
	for key := range want {
		if _, exists := values[key]; !exists {
			added = append(added, key)
		}
	}
	sort.Strings(added)
	var result strings.Builder
	result.WriteString(strings.Join(lines, ""))
	for _, key := range added {
		pair, err := yaml.Marshal(map[string]interface{}{key: want[key]})
		if err != nil {
			return "", err
		}
		result.WriteString(strings.ReplaceAll(string(pair), "\n", open[3:]))
	}
	// An anchor, multiline value or merge key can affect other entries.
	var check map[string]interface{}
	if err := yaml.Unmarshal([]byte(result.String()), &check); err != nil {
		return "", err
	}
	if !(len(check) == 0 && len(want) == 0) && !reflect.DeepEqual(check, want) {
		return "", errUnsafeEdit
	}
	return open + result.String() + close + body, nil
}
