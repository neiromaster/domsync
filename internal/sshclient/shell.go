package sshclient

import (
	"bytes"
	"errors"
	"strconv"
	"strings"
)

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// BSD readlink -f requires an existing leaf. Resolve the parent when creating a file.
const resolveScript = `resolve() {
  if [ -e "$1" ] || [ -L "$1" ]; then
    readlink -f "$1"
  else
    dir=$(cd -P "$(dirname "$1")" && pwd -P) || return 1
    printf '%s/%s\n' "${dir%/}" "${1##*/}"
  fi
}
resolve_backup() {
  if [ -L "$1" ] || { [ -e "$1" ] && [ ! -f "$1" ]; }; then
    echo "invalid backup path" >&2
    return 1
  fi
  resolve "$1"
}
`

// The outer substitution captures diagnostics on fd 3; valid records bypass it on fd 4.
const resolveBatchScript = resolveScript + `resolve_nl='
'
resolve_cr=$(printf '\r')
resolve_success() {
  if output=$("$2" "$3" 2>&3; code=$?; printf .; exit "$code"); then
    case "$output" in
      /*"$resolve_nl".)
        output=${output%"$resolve_nl".}
        case "$output" in
          *"$resolve_cr"*|*"$resolve_nl"*) return 1 ;;
          *) printf '%s +%s\000' "$1" "$output" >&4; return $? ;;
        esac ;;
    esac
  fi
  return 1
}
resolve_record() {
  if diagnostic=$(resolve_success "$@" 3>&1); then
    return 0
  fi
  printf '%s -%s\000' "$1" "$diagnostic"
} 4>&1
`

func parsePathRecords(output string, paths []PathRequest, interrupted bool) ([]PathResolution, error) {
	invalid := errors.New("malformed SSH path resolution response")
	results := make([]PathResolution, 0, len(paths))
	// Ordinals detect duplicate or reordered records; NUL cannot occur in a path.
	for i, path := range paths {
		record, rest, complete := strings.Cut(output, "\x00")
		if !complete {
			if interrupted {
				return results, nil
			}
			return nil, invalid
		}
		result, ok := parsePathRecord(record, path.Path, i)
		if !ok {
			return nil, invalid
		}
		results = append(results, result)
		output = rest
	}
	if output != "" {
		return nil, invalid
	}
	return results, nil
}

func parsePathRecord(record, path string, index int) (PathResolution, bool) {
	payload, ok := strings.CutPrefix(record, strconv.Itoa(index)+" ")
	if !ok || payload == "" {
		return PathResolution{}, false
	}
	switch payload[0] {
	case '+':
		real := payload[1:]
		return PathResolution{Real: real}, validResolvedPath(real)
	case '-':
		return PathResolution{Err: pathResolutionError(path, payload[1:])}, true
	default:
		return PathResolution{}, false
	}
}

func watchPathProgress(paths []PathRequest, progress func()) func([]byte) {
	start, scanned, index := 0, 0, 0
	return func(output []byte) {
		// The last path's budget includes waiting for the SSH exit status.
		for index < len(paths)-1 && scanned < len(output) {
			end := bytes.IndexByte(output[scanned:], 0)
			if end < 0 {
				scanned = len(output)
				return
			}
			end += scanned
			if _, ok := parsePathRecord(string(output[start:end]), paths[index].Path, index); !ok {
				index = len(paths)
				return
			}
			index++
			scanned, start = end+1, end+1
			progress()
		}
	}
}

func validResolvedPath(real string) bool {
	return strings.HasPrefix(real, "/") && !strings.ContainsAny(real, "\x00\r\n")
}
