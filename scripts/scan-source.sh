#!/usr/bin/env bash
# scan-source.sh runs one source scanner of the Go CI template over a repository with the kit's own config,
# and judges its report by the security standard's stop rule.
#
# Usage: scan-source.sh <gitleaks|osv-scanner|zizmor|trivy-config|semgrep> <repository> <out dir>
#
#   SCAN_RANGE        the commits gitleaks scans, such as <base>..<head>, when both ends are in the clone
#   SCAN_DEFAULT_REF  the default branch, such as origin/main; without a usable range gitleaks scans the
#                     commits since the head left it, or the head commit alone, and never the whole tree
#   REFUSE_FIXABLE_EXCEPTIONS  true refuses an exception for a vulnerability that has a fixed version
#   THIRD_PARTY_FILES a command run in the base commit of SCAN_RANGE, printing one per line the settings files
#                     the repository takes from another project; a finding the same file held at the base is
#                     recorded without stopping, and every other file stays strict
#
#   exit 0  no finding stops the run
#   exit 1  a finding stops it, or an exception is invalid
#   exit 2  the scanner wrote no report, read nothing where files exist, or is unknown
#
# It writes <out>/<tool>.json, the scanner's report, and <out>/<tool>.findings.json, the judged findings.
#
# Why this exists. Every config and ignore path the scanners take is the kit's, and refuse-silencers.sh
# fails a repository tracking a file a scanner would read in its place, so no file a pull request adds can
# loosen a scan, and a scanner that read nothing is not read as clean. The settings scan skips every folder
# named testdata or tests at any depth.
set -uo pipefail

# shellcheck source=scripts/template-lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/template-lib.sh"

# Test fixtures hold settings written to fail on purpose, so the settings scan reads no folder named for them.
readonly FIXTURE_DIRS_GLOB='**/testdata' TEST_DIRS_GLOB='**/tests' FIXTURE_DIRS='(^|/)(testdata|tests)/'

# A uses: value, as written, calling block-kit at a release tag; the release-tags ruleset keeps such a tag from moving.
readonly KIT_RELEASE_CALL="^[\"']?mitstack-eu/block-kit(/[A-Za-z0-9._/-]+)?@v[0-9]+[.][0-9]+[.][0-9]+[\"']?\$"

usage() {
  echo "Usage: scan-source.sh <gitleaks|osv-scanner|zizmor|trivy-config|semgrep> <repository> <out dir>" >&2
  exit 2
}

has_commit() {
  [ -n "$2" ] && git -C "$1" cat-file -e "$2^{commit}" 2>/dev/null
}

# A force-push, new branch or manual run names no usable range, so those scan from where the head left the default branch, since a tree scan would report every fixture the history already carried.
gitleaks_range() {
  local repo="$1" given="${SCAN_RANGE:-}" head base parent
  local start="${given%%..*}" end="${given##*..}"
  if [[ "$given" == *..* ]] && has_commit "$repo" "$start" && has_commit "$repo" "$end"; then
    echo "$given"
    return 0
  fi
  if [[ "$given" == *..* ]] && has_commit "$repo" "$end"; then
    head=$(git -C "$repo" rev-parse --verify "$end^{commit}") || return 2
  else
    head=$(git -C "$repo" rev-parse --verify HEAD) || return 2
  fi
  if [ -n "${SCAN_DEFAULT_REF:-}" ]; then
    if ! base=$(git -C "$repo" merge-base "$SCAN_DEFAULT_REF" "$head" 2>/dev/null); then
      echo "ERROR: where $head left the default branch $SCAN_DEFAULT_REF cannot be found, so the commits to scan are unknown" >&2
      return 2
    fi
    if [ "$base" != "$head" ]; then
      echo "$base..$head"
      return 0
    fi
  fi
  if parent=$(git -C "$repo" rev-parse --verify -q "$head^"); then
    echo "$parent..$head"
  else
    echo "$head"
  fi
}

scan_gitleaks() {
  local repo="$1" report="$2" bin noignore range
  range=$(gitleaks_range "$repo") || return 2
  echo "gitleaks scans the commits $range"
  bin=$(template_tool gitleaks) || return 2
  noignore=$(mktemp -d)
  "$bin" git --config "$TEMPLATE_KIT/security/gitleaks.toml" --gitleaks-ignore-path "$noignore" --ignore-gitleaks-allow \
    --redact --no-banner --exit-code 0 --report-format json --report-path "$report" "--log-opts=$range" "$repo"
}

scan_osv() {
  local repo="$1" report="$2" bin
  bin=$(template_tool osv-scanner) || return 2
  # govulncheck's own job judges whether a vulnerable Go function is called, and osv-scanner's call analysis
  # fails on a module holding no package, so osv-scanner reports every vulnerable module it requires.
  "$bin" scan --recursive --all-packages --allow-no-lockfiles --no-ignore --no-call-analysis=go --format json \
    --config "$TEMPLATE_KIT/security/osv-scanner-config.toml" --output-file "$report" "$repo"
}

run_zizmor() {
  local bin="$1" config="$2" repo="$3"
  # zizmor by default skips a file .gitignore hides and one it cannot parse, though GitHub may run both.
  # It names each file by the path it was handed, so it reads the repository as . for an exception's relative path to match.
  (cd "$repo" && "$bin" --config "$TEMPLATE_KIT/security/$config" --no-ignores --collect=all --strict-collection --offline \
    --format json --no-exit-codes .)
}

# zizmor's policies match no ref pattern, so its settings cannot tell a release tag from a branch.
scan_zizmor() {
  local repo="$1" report="$2" bin kit_calls status=0
  bin=$(template_tool zizmor) || return 2
  run_zizmor "$bin" zizmor-config.yml "$repo" > "$report" || return $?
  kit_calls=$(mktemp) || return 2
  run_zizmor "$bin" zizmor-kit-refs.yml "$repo" > "$kit_calls" || status=$?
  # Only the first run's exit 3 may read as a repository holding nothing zizmor reads.
  if [ "$status" -eq 3 ]; then
    status=2
  fi
  if [ "$status" -eq 0 ]; then
    add_untagged_kit_calls "$report" "$kit_calls" || status=$?
  fi
  rm -f "$kit_calls"
  return "$status"
}

add_untagged_kit_calls() {
  local report="$1" kit_calls="$2" joined
  joined=$(jq -s --arg tagged "$KIT_RELEASE_CALL" 'if length != 2 then error("want one report from each zizmor run") else . end
    | .[0] + [.[1][] | select(.ident == "unpinned-uses")
    | select(any(.locations[]; .symbolic.kind == "Primary" and (.concrete.feature | test($tagged))) | not)]' \
    "$report" "$kit_calls") || return 2
  printf '%s\n' "$joined" > "$report"
}

scan_trivy_config() {
  local repo="$1" report="$2" bin
  bin=$(template_tool trivy) || return 2
  "$bin" config --config "" --ignorefile "" --include-non-failures --skip-dirs "$FIXTURE_DIRS_GLOB" \
    --skip-dirs "$TEST_DIRS_GLOB" --format json --output "$report" "$repo"
}

# config_baseline scans the base commit's files the same way, filling BASELINE with the judge flags that record
# a finding a third-party settings file held there. The listing command runs in the base commit's files, so a file
# the change adds is never listed, though the command itself comes from the caller's workflow at the head. Any
# failure leaves BASELINE empty, so every finding is judged as new.
config_baseline() {
  local repo="$1" base status=0
  BASELINE=()
  [ -n "${THIRD_PARTY_FILES:-}" ] || return 0
  base=$(base_commit "$repo")
  [ -n "$base" ] || return 0
  if ! BASE_WORK=$(mktemp -d); then
    echo "no folder for the base commit's files, so every finding is judged as new"
    return 0
  fi
  trap 'rm -rf "$BASE_WORK"' EXIT
  if ! commit_files "$repo" "$BASE_WORK" "$base"; then
    echo "the base commit's files cannot be read, so every finding is judged as new"
    return 0
  fi
  scan_trivy_config "$BASE_WORK/tree" "$BASE_WORK/trivy-config.json" || status=$?
  if [ "$status" -ne 0 ]; then
    echo "trivy exited $status on the base commit, so every finding is judged as new"
    return 0
  fi
  judge_base trivy-config "$BASE_WORK/trivy-config.json" "$BASE_WORK/base.findings.json" || return 0
  if ! (cd "$BASE_WORK/tree" && bash -o pipefail -c "$THIRD_PARTY_FILES") < /dev/null > "$BASE_WORK/third-party"; then
    echo "the command naming the third-party settings files failed in the base commit, so every finding is judged as new"
    return 0
  fi
  BASELINE=(-baseline "$BASE_WORK/base.findings.json" -third-party "$BASE_WORK/third-party")
  echo "a finding a third-party settings file held at the base commit $base is recorded without stopping"
}

scan_semgrep() {
  local repo="$1" report="$2" image
  image=$(template_tool semgrep) || return 2
  docker run --rm --network none -v "$repo:/src:ro" -v "$TEMPLATE_KIT:/kit:ro" -w /src "$image" \
    semgrep scan --config /kit/security/semgrep/go --config /kit/security/semgrep/shell \
    --disable-nosem --no-git-ignore --metrics=off --json . > "$report"
}

# A directory git cannot list would count no files, which reads as nothing to scan.
count_or_stop() {
  tracked_count "$1" "$2" "${3:-}" && return 0
  echo "ERROR: git cannot list the files of $1, so what the scanner must read is unknown" >&2
  return 2
}

main() {
  [ "$#" -eq 3 ] || usage
  local tool="$1" repo out="$3" expect=-1 status=0 readable
  BASELINE=()
  repo=$(cd "$2" && pwd) || usage
  mkdir -p "$out" || exit 2
  out=$(cd "$out" && pwd)
  local report="$out/$tool.json"
  rm -f "$report"
  case "$tool" in
    gitleaks) scan_gitleaks "$repo" "$report" || status=$? ;;
    osv-scanner)
      expect=$(count_or_stop "$repo" '(^|/)(go\.mod|package-lock\.json|yarn\.lock|pnpm-lock\.yaml|composer\.lock|Cargo\.lock|Gemfile\.lock|poetry\.lock|requirements\.txt)$') || exit 2
      scan_osv "$repo" "$report" || status=$?
      ;;
    zizmor)
      readable=$(count_or_stop "$repo" '^\.github/(workflows/[^/]+|dependabot)\.ya?ml$|(^|/)action\.ya?ml$|^\.pre-commit-(config|hooks)\.yaml$') || exit 2
      scan_zizmor "$repo" "$report" || status=$?
      # zizmor exits 3 when it collected no file, which is a pass only where git tracks none it reads.
      if [ "$status" -eq 3 ] && [ "$readable" -eq 0 ]; then
        echo '[]' > "$report"
        status=0
      fi
      ;;
    trivy-config)
      expect=$(count_or_stop "$repo" '(^|/)(Dockerfile|Containerfile)[^/]*$|\.tf$' "$FIXTURE_DIRS") || exit 2
      scan_trivy_config "$repo" "$report" || status=$?
      [ "$status" -ne 0 ] || config_baseline "$repo"
      ;;
    semgrep)
      expect=$(count_or_stop "$repo" '\.(go|sh|bash)$') || exit 2
      scan_semgrep "$repo" "$report" || status=$?
      ;;
    *)
      echo "scan-source.sh: $tool is no scanner the template runs" >&2
      usage
      ;;
  esac
  judge_scan "$tool" "$report" "$out" "$repo" "$expect" "$status" "${BASELINE[@]}"
}

main "$@"
