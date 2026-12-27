package sshclient

import "strings"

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
`
