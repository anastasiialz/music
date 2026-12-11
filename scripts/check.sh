#!/usr/bin/env bash
set -euo pipefail

run() {
  if command -v rtk >/dev/null; then
    rtk proxy "$@"
  else
    "$@"
  fi
}

if [[ ${1:-} == --mutation-test ]]; then
  # Go embed needs real directories in Mutator's disposable test workers.
  if [[ $(pwd -P) == */target/mutation-workers/run-*/worker-* ]]; then
    for directory in migrations web; do
      if [[ -L "$directory" ]]; then
        original=$(readlink "$directory")
        unlink "$directory"
        cp -R "$original" "$directory"
      fi
    done
  fi
  run go test -count=1 .
  exit
fi

cd -- "$(dirname -- "$0")/.."

go_sources=()
js_sources=()
for source in "$@"; do
  if [[ ! -f "$source" ]]; then
    printf 'Source file not found: %s\n' "$source" >&2
    exit 1
  fi
  if [[ "$source" != /* ]]; then
    source="$PWD/$source"
  fi
  case "$source" in
    *_test.go) ;;
    *.go) go_sources+=("$source") ;;
    *.js) js_sources+=("$source") ;;
    *) printf 'Expected a Go or JavaScript source file: %s\n' "$source" >&2; exit 1 ;;
  esac
done

if [[ ${#go_sources[@]} -gt 0 ]]; then
  coverage=target/coverage/go/coverage.out
  mkdir -p -- "$(dirname -- "$coverage")"
  run go test -race -coverprofile="$coverage" ./...
else
  run go test -race ./...
fi
run go vet ./...
for source in web/*.js; do
  run node --check "$source"
done

if [[ ${#go_sources[@]} -eq 0 && ${#js_sources[@]} -eq 0 ]]; then
  exit 0
fi

tool_dir=${UB_MODE_BIN:-${CODEX_HOME:-$HOME/.codex}/ub-mode/.venv/bin}
export PATH="$tool_dir:$PATH"
for tool in crapper dryer mutator; do
  if ! command -v "$tool" >/dev/null; then
    printf 'Missing %s. Install the ub-mode tools or set UB_MODE_BIN.\n' "$tool" >&2
    exit 1
  fi
done

quality_failed=0
if [[ ${#js_sources[@]} -gt 0 ]]; then
  run crapper --no-coverage "${js_sources[@]}" || quality_failed=1
fi
if [[ ${#go_sources[@]} -gt 0 ]]; then
  run crapper --use-existing-coverage "${go_sources[@]}" || quality_failed=1
  run dryer --threshold 0.8 || quality_failed=1
  run mutator --use-existing-coverage --max-workers 2 \
    --test-command 'bash scripts/check.sh --mutation-test' "${go_sources[@]}" || quality_failed=1
fi
exit "$quality_failed"
