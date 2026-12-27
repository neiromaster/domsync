package domainlist

import (
	"bytes"
	"errors"
	"strings"
)

func ParseRemote(data []byte, filename string) ([]string, error) {
	patterns, _, err := parseRemote(data, filename)
	return patterns, err
}

func parseRemote(data []byte, filename string) ([]string, map[string]struct{}, error) {
	data = bytes.TrimPrefix(data, utf8BOM)
	patterns := make([]string, 0)
	seen := make(map[string]struct{})
	lineNo := 0

	for raw := range strings.SplitSeq(string(data), "\n") {
		lineNo++
		line := strings.TrimSuffix(raw, "\r")
		trimmed := strings.TrimSpace(line)

		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "//") {
			continue
		}

		if line != trimmed {
			return nil, nil, &ValidationError{File: filename, Line: lineNo, Text: line, Err: errors.New("line has leading or trailing whitespace: start the pattern at the beginning of its line")}
		}

		pattern, err := NormalizePattern(line)
		if err != nil {
			return nil, nil, &ValidationError{File: filename, Line: lineNo, Text: line, Err: err}
		}
		if _, ok := seen[pattern]; ok {
			continue
		}
		seen[pattern] = struct{}{}
		patterns = append(patterns, pattern)
	}

	return patterns, seen, nil
}
