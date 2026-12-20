#!/bin/bash
# Isolated, exact-source releases. No caller files or refs are changed.
set -euo pipefail
umask 077
export GOENV=off GOWORK=off GIT_ALLOW_PROTOCOL=https:file GIT_NO_REPLACE_OBJECTS=1
for signing_key in commit.gpgSign tag.gpgSign push.gpgSign; do
  n=${GIT_CONFIG_COUNT:-0}
  export "GIT_CONFIG_KEY_$n=$signing_key" "GIT_CONFIG_VALUE_$n=false"
  export GIT_CONFIG_COUNT=$((n+1))
done
unset n signing_key MAKEFLAGS MAKEOVERRIDES MFLAGS MAKEFILES GNUMAKEFLAGS MODULES GOFLAGS
export PATH="$(go env GOROOT)/bin:$PATH"
git() {
  command git -c commit.gpgSign=false -c tag.gpgSign=false -c push.gpgSign=false \
    -c push.followTags=false -c core.hooksPath=/dev/null -c http.followRedirects=false "$@"
}
fail() { echo "release: $*" >&2; exit 1; }
for key in GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_COMMON_DIR GIT_OBJECT_DIRECTORY GIT_ALTERNATE_OBJECT_DIRECTORIES GIT_NAMESPACE GIT_CONFIG; do
  [[ -z ${!key:-} ]] || fail "unsupported repository selector: $key"
done
repo=$(git rev-parse --show-toplevel)
cd "$repo"
common=$(git rev-parse --git-common-dir)
[[ "$common" = /* ]] || common="$repo/$common"
base="$common/library-releases"
[[ ! -L "$base" ]] || fail 'state directory must not be a symlink'
mkdir -p "$base"
for legacy in "$common"/*-releases; do
  [[ "$legacy" == "$base" ]] && continue
  [[ ! -e "$legacy/active" && ! -e "$legacy/shell-active" ]] || fail "legacy active release at $legacy; inspect/finish with the previous tooling revision"
done
active="$base/active"
lock="$base/lock"
mkdir "$lock" 2>/dev/null || fail "another release is running; inspect stale lock manually: $lock"
preflight=
cleanup() {
  if [[ -n "$preflight" && -d "$preflight" && ! -L "$preflight" ]]; then
    python3 -c 'import shutil,sys; shutil.rmtree(sys.argv[1])' "$preflight" || echo "failed to clean preflight" >&2
  fi
  rmdir "$lock" 2>/dev/null || true
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
put() {
  [[ ! -L "$active/$1" && ! -L "$active/$1.tmp" ]] || fail "record must not be a symlink: $1"
  printf '%s\n' "$2" > "$active/$1.tmp"; mv "$active/$1.tmp" "$active/$1"
}
get() { [[ -f "$active/$1" && ! -L "$active/$1" ]] || fail "invalid record $1"; cat "$active/$1"; }
clean() {
  local changes
  changes=$(git status --porcelain --untracked-files=no) || fail 'source git status failed'
  [[ -z "$changes" ]] || fail 'tracked files and index must be clean'
}
candidate_clean() {
  local changes
  changes=$(git -C "$checkout" status --porcelain --untracked-files=all --ignored) || fail 'candidate git status failed'
  [[ -z "$changes" ]] || fail "$1"
}
main_source() {
  [[ $(git symbolic-ref --quiet HEAD) == refs/heads/main ]] || fail 'release requires local main checkout'
  git merge-base --is-ancestor "$source" refs/heads/main || fail 'source must belong to local main'
}
destination() {
  local url push
  url=$(git config --get-all remote.origin.url) || fail 'origin is required'
  push=$(git config --get-all remote.origin.pushurl || true)
  [[ -n "$url" && "$url" != *$'\n'* && ( -z "$push" || "$push" == "$url" ) ]] || fail 'single origin required'
  local remote="$url"
  check_url "$repo" || return 1
  case "$url" in
    https://github.com/skosovsky/contexty.git|git@github.com:skosovsky/contexty.git|ssh://git@github.com/skosovsky/contexty.git)
      printf '%s\n' https://github.com/skosovsky/contexty.git;;
    /*)
      [[ "$url" != //* && -d "$url" && $(git -C "$url" rev-parse --is-bare-repository) == true ]] || fail 'expected local bare origin'
      (cd "$url" && pwd -P);;
    *) fail 'unsupported origin';;
  esac
}
check_url() {
  local dir=$1
  [[ $(git -C "$dir" ls-remote --get-url -- "$remote") == "$remote" ]] || fail 'fetch URL rewrite'
  python3 "$repo/scripts/release_graph.py" url "$dir" "$remote" || fail "push URL rewrite"
}
graph() {
  (cd "$checkout" && python3 "$repo/scripts/release_graph.py" "$1" "$active")
}
remote=$(destination)
check_url "$repo"
remote_main() {
  [[ $(destination) == "$remote" ]] || fail 'destination changed'
  check_url "$repo"; check_url "$checkout"
  local rows
  rows=$(git ls-remote --refs -- "$remote" refs/heads/main) || return 1
  remote_oid=$(printf '%s\n' "$rows" | awk '$2=="refs/heads/main" {print $1}')
  [[ "$remote_oid" =~ ^[0-9a-f]{40}$ ]] || return 1
  git -C "$checkout" fetch --quiet --no-tags -- "$remote" "$remote_oid" || return 1
}
fast_forward() {
  remote_main || fail 'cannot read existing remote main'
  git -C "$checkout" merge-base --is-ancestor "$remote_oid" "$source" || fail 'remote main cannot fast-forward to selected source'
  if [[ -e "$active/attempted" ]]; then
    [[ "$remote_oid" == "$(get remote-main)" ]] || fail 'main changed since publication attempt'
  else
    put remote-main "$remote_oid"
  fi
}
observe() {
  local rows ref oid found count=0 total=0 delivered=0
  if ! remote_main; then put status unknown; return 1; fi
  if git -C "$checkout" merge-base --is-ancestor "$source" "$remote_oid"; then delivered=1; fi
  if ! rows=$(git ls-remote --refs -- "$remote" 'refs/tags/*'); then put status unknown; return 1; fi
  observed_tags=$rows
  while IFS=' ' read -r ref oid; do
    [[ -n "$ref" ]] || continue
    total=$((total+1))
    found=$(printf '%s\n' "$rows" | awk -v r="$ref" '$2==r {print $1}')
    if [[ -n "$found" && "$found" != "$oid" ]]; then put status collision; return 1; fi
    [[ -z "$found" ]] || count=$((count+1))
  done < "$active/refs"
  if (( total == 0 )); then put status unknown; return 1
  elif (( count == total && delivered == 1 )); then put status complete
  elif [[ -f "$active/attempted" && "$remote_oid" != "$(get remote-main)" ]]; then put status partial
  elif (( count == 0 )); then put status none
  else put status partial; fi
}
load() {
  [[ -d "$active" && ! -L "$active" ]] || fail 'no active shell release'
  [[ $(get format) == 3 ]] || fail 'unsupported active record format; recover using its original tooling revision'
  [[ $(get branch) == refs/heads/main ]] || fail 'release branch record changed'
  local recorded
  recorded=$(get remote)
  [[ "$recorded" == "$remote" ]] || fail 'origin destination changed'
  source=$(get source); version=$(get version); kind=$(get kind)
  [[ "$source" =~ ^[0-9a-f]{40}$ && "$version" =~ ^v[01]\.[0-9]+\.[0-9]+$ ]] || fail 'invalid source/version record'
  [[ "$kind" == patch || "$kind" == break ]] || fail 'invalid release kind'
  checkout="$active/checkout"
  [[ -d "$checkout/.git" && ! -L "$checkout" && ! -L "$checkout/.git" ]] || fail 'invalid candidate checkout'
}
validate() {
  local candidate parent changed path expected module ref allowed
  for path in modules refs files module-paths; do get "$path" >/dev/null; done
  candidate=$(get candidate)
  [[ "$candidate" =~ ^[0-9a-f]{40}$ && $(git -C "$checkout" rev-parse HEAD) == "$candidate" ]] || fail 'candidate identity changed'
  candidate_clean 'candidate is dirty'
  graph inventory
  if [[ "$candidate" != "$source" ]]; then
    parent=$(git -C "$checkout" rev-list --parents -n 1 HEAD)
    [[ "$parent" == "$candidate $source" ]] || fail 'candidate ancestry changed'
  fi
  expected=$(while IFS= read -r module; do
    ref="refs/tags/$version"; [[ "$module" == . ]] || ref="refs/tags/$module/$version"
    printf '%s %s\n' "$ref" "$candidate"
  done < "$active/modules")
  printf '%s\n' "$expected" | cmp -s - "$active/refs" || fail 'ref inventory record changed'
  allowed=$(while IFS= read -r module; do
    if [[ "$module" == . ]]; then printf 'go.mod\ngo.sum\n'; else printf '%s/go.mod\n%s/go.sum\n' "$module" "$module"; fi
  done < "$active/modules")
  printf '%s\n' "$allowed" | cmp -s - "$active/files" || fail 'manifest allowlist record changed'
  changed=$(git -C "$checkout" diff --no-renames --name-only "$source" "$candidate")
  while IFS= read -r path; do
    [[ -z "$path" ]] || grep -Fxq -- "$path" "$active/files" || fail "unexpected candidate file: $path"
  done <<< "$changed"
  (cd "$checkout" && make --no-print-directory -s modules) | cmp -s - "$active/modules" || fail 'module inventory record changed'
  while IFS=' ' read -r ref oid; do
    [[ "$oid" == "$candidate" ]] || fail 'ref record changed'
    [[ $(git -C "$checkout" rev-parse "$ref") == "$candidate" ]] || fail 'candidate tag changed'
  done < "$active/refs"
}
seal() {
  local module ref oid existing
  : > "$active/refs"
  while IFS= read -r module; do
    ref="refs/tags/$version"; [[ "$module" == . ]] || ref="refs/tags/$module/$version"
    oid=$(get candidate)
    existing=$(git -C "$checkout" show-ref --verify --hash "$ref" 2>/dev/null || true)
    [[ -z "$existing" || "$existing" == "$oid" ]] || fail "isolated tag collision: $ref"
    [[ -n "$existing" ]] || git -C "$checkout" update-ref "$ref" "$oid" "$(printf '%040d' 0)"
    printf '%s %s\n' "$ref" "$oid" >> "$active/refs"
  done < "$active/modules"
}
source_checkout() {
  git init --quiet "$checkout"
  check_url "$checkout"
  [[ $(git -C "$checkout" ls-remote --get-url -- "$repo") == "$repo" ]] || fail 'source URL rewrite'
  git -C "$checkout" fetch --quiet --no-tags "$repo" "$source"
  git -C "$checkout" config core.autocrlf input
  git -C "$checkout" config core.eol lf
  git -C "$checkout" -c core.autocrlf=input -c core.eol=lf checkout --quiet --detach "$source"
  git -C "$checkout" config core.hooksPath /dev/null
}
prepare() {
  local module modpath dependency canonical file
  # Rebuild incomplete preparation from the same immutable source in the owned checkout.
  [[ $(git -C "$checkout" rev-parse HEAD) == "$source" ]] || fail 'preparation source changed'
  candidate_clean 'interrupted preparation modified checkout; inspect and abandon if safe'
  graph inventory
  (cd "$checkout" && make lint && make test && make test-integration && make test-e2e)
  candidate_clean 'source gate modified checkout'
  : > "$active/files"
  while IFS= read -r module; do
    [[ "$module" == . || "$module" =~ ^[a-zA-Z0-9_-]+(/[a-zA-Z0-9_-]+)*$ ]] || fail "invalid module: $module"
    [[ "$module" != *..* ]] || fail 'invalid module traversal'
    modpath="$checkout/$module/go.mod"
    [[ -f "$modpath" && ! -L "$modpath" ]] || fail "invalid manifest: $module"
    canonical=$(cd "$checkout/$module" && go mod edit -print)
    while IFS= read -r dependency; do
      [[ -n "$dependency" ]] || continue
      if printf '%s\n' "$canonical" | awk -v p="$dependency" '$1=="require" && $2==p {found=1} $1=="require" && $2=="(" {block=1;next} block && $1==")" {block=0} block && $1==p {found=1} END {exit !found}'; then
        (cd "$checkout/$module" && go mod edit "-require=$dependency@$version")
      fi
      (cd "$checkout/$module" && go mod edit "-dropreplace=$dependency")
    done < "$active/module-paths"
    file=go.mod; [[ "$module" == . ]] || file="$module/go.mod"
    printf '%s\n' "$file" >> "$active/files"
    if [[ "$module" == . ]]; then printf 'go.sum\n' >> "$active/files"; else printf '%s/go.sum\n' "$module" >> "$active/files"; fi
  done < "$active/modules"
  graph prepare
  while IFS= read -r file; do
    [[ ! -L "$checkout/$file" ]] || fail "manifest must not be a symlink: $file"
    if [[ -f "$checkout/$file" ]]; then git -C "$checkout" add -- "$file"; fi
  done < "$active/files"
  if ! git -C "$checkout" diff --cached --quiet; then git -C "$checkout" commit --no-gpg-sign --quiet -m "chore: release $version"; fi
  put candidate "$(git -C "$checkout" rev-parse HEAD)"
  seal
  put phase prepared
}
next_version() {
    local rows=$1 versions
    versions=$(printf '%s\n' "$rows" | python3 "$repo/scripts/release_graph.py" version "$kind")
    read -r latest version <<< "$versions"
}
notice() {
  local file="docs/releases/$version/NOTICE.md"
  if [[ "$kind" == break ]]; then
    [[ $(git ls-tree "$source" -- "$file" | awk '{print $1}') == 100644 ]] || fail 'missing tracked release NOTICE'
    local title
    title=$(git show "$source:$file" | sed -n '1p')
    [[ "$title" == "# $version" || "$title" == "# contexty $version" ||
       "$title" == "# contexty v${latest:-0.0.0} → $version" ]] || fail 'NOTICE version mismatch'
  fi
}
local_tag_available() {
  if git show-ref --verify --quiet "$1"; then
    fail "local tag collision: $1"
  else
    [[ $? == 1 ]] || fail "cannot inspect local tag: $1"
  fi
}
check_local_tags() {
  local ref oid
  while IFS=' ' read -r ref oid; do
    local_tag_available "$ref"
  done < "$active/refs"
}
current_version() {
  local saved=$version
  [[ $(destination) == "$remote" ]] || fail 'destination changed'
  check_url "$repo"; check_url "$checkout"
  # Reuse the same tag listing that proved absence of delivery.
  next_version "$observed_tags"
  [[ "$version" == "$saved" ]] || fail 'remote release version changed'
  notice
}
receipt() {
  get source; get candidate; get version; get kind; get remote; get modules; get module-paths
}
verify_candidate() {
  if [[ ! -e "$active/verified" ]]; then
    [[ ! -e "$active/attempted" ]] || fail 'missing verification after delivery attempt'
    graph verify
    validate
    put verified "$(receipt)"
  fi
  [[ $(get verified) == "$(receipt)" ]] || fail 'candidate verification mismatch'
}
operation=${1:-}
case "$operation" in
 inspect)
  load
  if [[ $(get phase) == prepared ]]; then
    put status unknown
    validate
    observe || true
  elif [[ $(get phase) != preparing || -e "$active/attempted" ]]; then
    fail 'inconsistent publication phase'
  fi
  for field in format branch remote-main source version kind phase candidate status; do [[ ! -f "$active/$field" ]] || printf '%s: %s\n' "$field" "$(get "$field")"; done
  exit 0;;
 abandon)
  load
  [[ ! -e "$active/attempted" && $(get status) == none ]] || fail 'cannot discard attempted or uncertain publication'
  remote_main || fail 'unknown remote main'
  [[ "$remote_oid" == "$(get initial-main)" ]] || fail 'remote main changed'
  rows=$(git ls-remote --refs -- "$remote" 'refs/tags/*')
  # Preserve a damaged preparation for inspection. Derive the complete tag
  # inventory from the recorded source without running its damaged copy.
  preflight=$(mktemp -d "$base/preflight.XXXXXXXX")
  checkout="$preflight/checkout"
  source_checkout
  graph inventory
  (cd "$checkout" && make -s --no-print-directory modules) | cmp -s - "$active/modules" || fail 'inventory changed'
  while IFS= read -r module; do
    ref="refs/tags/$version"; [[ "$module" == . ]] || ref="refs/tags/$module/$version"
    [[ -z $(printf '%s\n' "$rows" | awk -v r="$ref" '$2==r') ]] || fail 'remote tag exists'
  done < "$active/modules"
  mkdir -p "$base/history"
  archive=$(mktemp -d "$base/history/abandoned.XXXXXXXX")
  mv "$active" "$archive/transaction"; exit 0;;
 finish)
  load; clean; validate; observe || fail 'cannot confirm publication'
  [[ $(get status) == complete ]] || fail 'publication is not complete'
  [[ $(get verified) == "$(receipt)" ]] || fail 'unverified candidate'
  mkdir -p "$base/history"; mv "$active" "$base/history/$version-$(get candidate)-shell"; exit 0;;
 resume)
  load; clean; main_source
  [[ $(get status) != unknown && $(get status) != collision ]] || fail 'run inspect before resuming an unknown/colliding publication';;
 patch|break)
  clean
  [[ "$operation" != break || -n ${2:-} ]] || fail 'break requires RELEASE_SOURCE'
  [[ -z ${2:-} || "$2" =~ ^[0-9a-f]{40}$ ]] || fail 'RELEASE_SOURCE must be a full commit SHA'
  requested=$(git rev-parse --verify "${2:-HEAD}^{commit}")
  source="$requested"; main_source
  if [[ -e "$active" || -L "$active" ]]; then
    load
    [[ "$source" == "$requested" && "$kind" == "$operation" ]] || fail 'finish or resume the existing candidate first'
    [[ $(get status) != unknown && $(get status) != collision ]] || fail 'run inspect before retry'
  else
    kind="$operation"
    rows=$(git ls-remote --refs -- "$remote" 'refs/tags/*')
    next_version "$rows"
    notice
    preflight=$(mktemp -d "$base/preflight.XXXXXXXX")
    active=$preflight
    put format 3; put branch refs/heads/main
    put source "$source"; put version "$version"; put kind "$kind"; put remote "$remote"; put phase preparing; put status none
    checkout="$active/checkout"
    source_checkout
    for key in user.name user.email; do
      value=$(git config --get "$key" || true); [[ -z "$value" ]] || git -C "$checkout" config "$key" "$value"
    done
    (cd "$checkout" && unset MAKEFLAGS MAKEOVERRIDES MODULES && make --no-print-directory -s modules) > "$active/modules"
    [[ $(head -n 1 "$active/modules") == . && $(sort "$active/modules" | uniq -d | wc -l | tr -d ' ') == 0 ]] || fail 'invalid release module inventory'
    : > "$active/module-paths"
    while IFS= read -r module; do
      [[ "$module" == . || "$module" =~ ^[a-zA-Z0-9_-]+(/[a-zA-Z0-9_-]+)*$ ]] || fail 'invalid module directory'
      [[ "$module" != *..* ]] || fail 'invalid module traversal'
      file=go.mod; [[ "$module" == . ]] || file="$module/go.mod"
      mode=$(git -C "$checkout" ls-tree "$source" -- "$file" | awk '{print $1}')
      [[ "$mode" == 100644 || "$mode" == 100755 ]] || fail "manifest must be a tracked regular file: $file"
      path=$(cd "$checkout/$module" && go list -m -f '{{.Path}}')
      [[ "$module" == . || "$path" == "$(head -n 1 "$active/module-paths")/$module" ]] || fail "unexpected module path: $path"
      printf '%s\n' "$path" >> "$active/module-paths"
      ref="refs/tags/$version"; [[ "$module" == . ]] || ref="refs/tags/$module/$version"
      local_tag_available "$ref"
      [[ -z $(printf '%s\n' "$rows" | awk -v r="$ref" '$2==r') ]] || fail "remote tag collision: $ref"
    done < "$active/modules"
    graph inventory
    if [[ "$remote" == https:* ]]; then
      [[ $(head -n 1 "$active/module-paths") == github.com/skosovsky/contexty ]] || fail 'wrong root module'
    fi
    fast_forward
    put initial-main "$remote_oid"
    mv "$active" "$base/active"
    preflight=
    active="$base/active"
    checkout="$active/checkout"
  fi;;
 *) fail 'usage: release.sh patch|break [SOURCE] | inspect|resume|finish|abandon';;
esac
if [[ $(get phase) != prepared ]]; then
  [[ $(get phase) == preparing && ! -e "$active/attempted" ]] || fail 'invalid preparation phase'
  if [[ -f "$active/candidate" ]]; then
    [[ $(git -C "$checkout" rev-parse HEAD) == "$(get candidate)" ]] || fail 'interrupted candidate identity changed'
    candidate_clean 'interrupted candidate is dirty'
    seal; validate; put phase prepared
  else prepare; fi
fi
validate
observe || fail "publication $(get status); inspect before retry"
if [[ $(get status) == complete ]]; then
  [[ $(get verified) == "$(receipt)" ]] || fail 'unverified delivery'
else
  [[ $(get status) == none ]] || fail 'partial publication'
  current_version
  check_local_tags
  fast_forward
  verify_candidate
  validate
  observe || fail 'cannot confirm remote state before approval'
  [[ $(get status) == none ]] || fail 'publication state changed during checks'
  current_version
  check_local_tags
  approved_candidate=$(get candidate)
  approved_refs=$(get refs)
  approved_receipt=$(receipt)
  refs=("$source:refs/heads/main")
  while IFS=' ' read -r ref oid; do
    [[ "$oid" == "$approved_candidate" ]] || fail 'approval ref changed'
    refs+=("$oid:$ref")
  done <<< "$approved_refs"
  printf 'Source: %s\nCandidate: %s\nVersion: %s\nDestination: %s\n' "$source" "$approved_candidate" "$version" "$remote"
  printf 'refs/heads/main %s\n%s\n' "$source" "$approved_refs"
  read -r -p 'Publish these exact refs? [y/N] ' answer
  [[ "$answer" == y || "$answer" == Y ]] || fail 'aborted; candidate retained'
  clean; main_source; validate
  [[ $(get verified) == "$(receipt)" ]] || fail "verification changed"
  fast_forward
  observe || fail 'publication state changed'
  [[ $(get status) == none ]] || fail 'publication state changed'
  validate
  [[ $(get refs) == "$approved_refs" && $(receipt) == "$approved_receipt" &&
     $(get verified) == "$approved_receipt" ]] || fail 'approved refs changed'
  current_version
  check_local_tags
  put attempted yes
  put status unknown
  git -C "$checkout" push --atomic --no-signed -- "$remote" "${refs[@]}" || true
  observe || fail 'publication unknown/collision; run inspect'
  [[ $(get status) == complete ]] || fail "publication $(get status); candidate retained"
fi
printf 'Published and verified remote refs for %s (%s). Run release.sh finish to archive the record.\n' "$version" "$(get candidate)"
