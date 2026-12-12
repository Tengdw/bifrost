#!/usr/bin/env bash
set -euo pipefail

acceptance_dir=$(cd "$(dirname "$0")" && pwd)
repo=$(cd "$acceptance_dir/../../.." && pwd)
cd "$repo"

tools_dir=${TOOLS:-/private/tmp/bifrost-113e-07a/tools}
baseline_dir=${BASELINE_DIR:-/private/tmp/bifrost-113e-07a/baseline}
evidence_dir=${EVIDENCE_DIR:-/private/tmp/bifrost-113e-07a/evidence}
export PGBIN=${PGBIN:-"$tools_dir/postgres18/native/bin"}
export PATH="${BIFROST_GO_BIN_DIR:-$HOME/.local/share/mise/installs/go/1.25.7/bin}:$PATH"
export GOCACHE=${GOCACHE:-"$tools_dir/go-cache"}
export GOMODCACHE=${GOMODCACHE:-"$tools_dir/go-mod"}
export GOPROXY=off GOTOOLCHAIN=local BIFROST_PORT=${BIFROST_PORT:-18775}
unset BIFROST_SMOKE_URL BIFROST_SMOKE_PASSWORD_FILE BIFROST_SMOKE_USERNAME
unset BIFROST_SMOKE_KEY_A BIFROST_SMOKE_KEY_B BIFROST_REPLAY_REFERENCE
unset BIFROST_LISTEN_ADDR BIFROST_LOG_FILE BIFROST_EXPECT_DATABASE

mkdir -p "$evidence_dir"
evidence_dir=$(cd "$evidence_dir" && pwd)
run_dir=$(mktemp -d "$evidence_dir/run-$(date +%Y%m%d-%H%M%S)-XXXXXX")
mkdir -p "$run_dir/logs" "$run_dir/baseline" "$run_dir/formal" "$run_dir/preview"
printf 'check\texit\tseconds\n' > "$run_dir/checks.tsv"
{
  printf 'HEAD %s\n' "$(git rev-parse HEAD)"
  printf 'Integration %s\n' "$(git rev-parse codex/web-ui-redesign-07a)"
  printf 'UTC %s\n' "$(date -u +%FT%TZ)"
  git status --short --untracked-files=no
  node --version
  npm --version
  go version
  "$PGBIN/postgres" --version
  "${CHROME_BIN:-/Applications/Google Chrome.app/Contents/MacOS/Google Chrome}" --version
} > "$run_dir/environment.txt" 2>&1

failed=0
run() {
  local name=$1 elapsed=0 code=0 started=$SECONDS
  shift
  printf '运行 %s\n' "$name"
  "$@" > "$run_dir/logs/$name.log" 2>&1 || code=$?
  elapsed=$((SECONDS - started))
  printf '%s\t%s\t%s\n' "$name" "$code" "$elapsed" >> "$run_dir/checks.tsv"
  if (( code != 0 )); then
    failed=1
    tail -35 "$run_dir/logs/$name.log"
  fi
  return "$code"
}

copy_baseline() {
  for page in dashboard holdings positions replay accounts security login; do
    for width in 1440 1280 768 390; do
      cp "$baseline_dir/$page-$width.png" "$run_dir/baseline/" || return
    done
  done
  awk '{sub(/^.*\//, "", $2); print $1 "  " $2}' "$baseline_dir/SHA256SUMS" > "$run_dir/baseline/SHA256SUMS" || return
  [[ $(wc -l < "$run_dir/baseline/SHA256SUMS") -eq 28 ]] || return
  (cd "$run_dir/baseline" && shasum -a 256 -c SHA256SUMS)
}

printf '本轮证据 %s\n' "$run_dir"
run baseline copy_baseline || true
run web-lint npm --prefix web run lint || true
run web-format npm --prefix web run format:check || true
run web-unit npm --prefix web test || true
web_built=0
preview_built=0
run web-build npm --prefix web run build && web_built=1
run preview-build npm --prefix ui-preview run build && preview_built=1

if (( web_built && preview_built )); then
  run build-isolation node "$acceptance_dir/check-build.mjs" || true

  export BIFROST_OVERVIEW_SCREENSHOTS="$run_dir/formal/overview"
  export BIFROST_HISTORY_SCREENSHOTS="$run_dir/formal/history"
  export BIFROST_COLLECTION_SCREENSHOTS="$run_dir/formal/holdings"
  export BIFROST_POSITIONS_SCREENSHOTS="$run_dir/formal/positions"
  export BIFROST_REPLAY_SCREENSHOTS="$run_dir/formal/replay"
  export BIFROST_ACCOUNT_SCREENSHOTS="$run_dir/formal/accounts"
  export BIFROST_ACCOUNT_REPLAY_SCREENSHOTS="$run_dir/formal/account-replay"
  export BIFROST_SECURITY_SCREENSHOTS="$run_dir/formal/security"
  export BIFROST_LOGIN_SCREENSHOTS="$run_dir/formal/login"
  export BIFROST_SHELL_SCREENSHOTS="$run_dir/formal/shell"

  for test_file in web/tests/*.browser.mjs; do
    test_name=$(basename "$test_file" .browser.mjs)
    case "$test_name" in
      dashboard) run "$test_name" npm --prefix web run test:browser:dashboard || true ;;
      display-precision) run "$test_name" npm --prefix web run test:browser:precision || true ;;
      *) run "$test_name" node "$test_file" || true ;;
    esac
  done

  # verify-browser 启动一次性数据库与 Go synthetic 服务，再运行正式 smoke。
  run workspace-smoke bash scripts/workspace-demo.sh verify-browser || true
fi

if (( preview_built )); then
  if run preview-browser npm --prefix ui-preview run test:browser; then
    cp ui-preview/screenshots/*.png "$run_dir/preview/"
  fi
fi

# 失败的运行保留独立日志，不覆盖上一次完整的对照入口。
if (( ! failed )); then
  run gallery node "$acceptance_dir/gallery.mjs" "$run_dir" || true
fi
if (( failed )); then
  printf '验收失败，详见 %s/checks.tsv\n' "$run_dir" >&2
  exit 1
fi
printf '自动化通过，逐档视觉对照入口 %s/index.html\n' "$evidence_dir"
