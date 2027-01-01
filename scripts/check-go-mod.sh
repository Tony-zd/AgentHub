#!/usr/bin/env bash
# scripts/check-go-mod.sh — Go 版本与模块一致性门禁（本地与 CI 共用）
#
# 检查项：
#   1. go.mod 存在，且 go 指令版本格式合法
#   2. 当前 Go 工具链 >= go.mod 声明的版本（GOTOOLCHAIN=local 下不会自动升级，必须显式失败）
#   3. go.mod 无本地路径 replace（本地路径替换会破坏可复现构建）
#   4. go.sum 与已下载模块校验通过（go mod verify）
#   5. go.mod / go.sum 与源码一致（go mod tidy -diff 为空）
#   6. gofmt 干净
#   7. go vet 通过
#   8. 本机与 linux/amd64 构建通过（纯 Go，CGO_ENABLED=0）
#
# 用法：
#   bash scripts/check-go-mod.sh
#
# 退出码：0 全部通过；1 任一检查失败（失败原因输出到 stderr）。
set -euo pipefail

fail() {
  printf 'FAIL: %s\n' "$*" >&2
  exit 1
}

info() {
  printf '==> %s\n' "$*"
}

# ver_key 把版本号（可带 go/v 前缀与 -rc1 之类后缀）转成可比较的零填充键。
# 例：go1.27.5 -> 0001.0027.0005；1.26 -> 0001.0026.0000
ver_key() {
  local v="${1#go}"
  v="${v#v}"
  v="${v%%[a-zA-Z]*}"
  awk -F. 'BEGIN { OFS = "." } { a = $1 + 0; b = $2 + 0; c = $3 + 0; printf "%04d.%04d.%04d", a, b, c }' <<<"$v"
}

cd "$(dirname "$0")/.."

# --- 1. go.mod 与 go 指令 -----------------------------------------------------
[ -f go.mod ] || fail "go.mod not found (cwd=$(pwd))"

go_directive=$(awk '/^go[[:space:]]/ { print $2; exit }' go.mod)
[ -n "$go_directive" ] || fail "go.mod has no 'go' directive"
printf '%s' "$go_directive" | grep -Eq '^1\.[0-9]+(\.[0-9]+)?$' \
  || fail "malformed go directive in go.mod: $go_directive"
info "go.mod requires go >= $go_directive"

# --- 2. 工具链版本下限 ---------------------------------------------------------
toolchain=$(go env GOVERSION 2>/dev/null || true)
[ -n "$toolchain" ] || fail "go toolchain not found in PATH"
tool_ver="${toolchain#go}"
if [[ "$(ver_key "$tool_ver")" < "$(ver_key "$go_directive")" ]]; then
  fail "Go toolchain $tool_ver is older than the go.mod requirement $go_directive (set GOTOOLCHAIN=local and install a newer toolchain)"
fi
info "toolchain $tool_ver satisfies go.mod ($go_directive)"

# --- 3. 禁止本地路径 replace --------------------------------------------------
if grep -Eq '^[[:space:]]*replace[[:space:]]' go.mod; then
  if grep -E '^[[:space:]]*replace[[:space:]]' go.mod | grep -Eq '=>[[:space:]]*([.~]|[A-Za-z]:[\\/]|/)'; then
    grep -nE '^[[:space:]]*replace[[:space:]]' go.mod >&2
    fail "go.mod contains a local-path replace (breaks reproducible builds and CI)"
  fi
fi

# --- 4. 模块校验 ---------------------------------------------------------------
[ -f go.sum ] || fail "go.sum is missing"
go mod verify >/dev/null || fail "go mod verify failed (corrupted module cache or go.sum mismatch)"
info "go mod verify passed"

# --- 5. go.mod / go.sum 与源码一致 --------------------------------------------
if ! tidy_diff=$(go mod tidy -diff 2>&1); then
  printf '%s\n' "$tidy_diff" >&2
  fail "go.mod / go.sum are not tidy (run: go mod tidy)"
fi
info "go.mod / go.sum are tidy"

# --- 6. gofmt ------------------------------------------------------------------
unformatted=$(gofmt -l ./cmd ./internal)
if [ -n "$unformatted" ]; then
  printf '%s\n' "$unformatted" >&2
  fail "files not gofmt-formatted (run: gofmt -w cmd internal)"
fi
info "gofmt clean"

# --- 7. go vet -----------------------------------------------------------------
GOFLAGS=-mod=readonly go vet ./... || fail "go vet reported problems"
info "go vet passed"

# --- 8. 构建（本机 + 交叉） ----------------------------------------------------
GOFLAGS=-mod=readonly go build ./... || fail "host build failed"
info "host build passed"
GOOS=linux GOARCH=amd64 GOFLAGS=-mod=readonly go build ./... || fail "linux/amd64 cross build failed"
info "linux/amd64 build passed"

printf '\nAll go.mod / Go version / module checks passed.\n'
