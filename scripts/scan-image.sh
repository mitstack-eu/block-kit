#!/usr/bin/env bash
# scan-image.sh — scan a local Docker image with Trivy 0.76.0, checked by
# sha256, and refuse every finding that has a fixed version, except the
# GO-2026-5932 findings go-2026-5932-exception.sh proves, and a vulnerability
# or secret a base image named after the image also carried.
#
# Usage: scripts/scan-image.sh <image> [<base image>...]
#
#   base image  a local image the base commit ran where this one runs now;
#               the image itself when it is unchanged. A vulnerability any
#               base image carried with the same ID, in the same package of
#               the same binary or of the operating system, or a secret it
#               carried under the same rule in the same file, is recorded
#               without stopping, while any other stops. A base Trivy cannot
#               scan carries nothing. Name base images only for an image
#               from another project, since its own binaries would carry too.
#
#   FINDINGS_FILE  when set, the path the scan's findings are written to, with
#                  the image's name, as securitygate judge writes them. They
#                  are its secrets and the vulnerabilities with a fixed
#                  version, so an empty list can hide an unfixed one. Each
#                  finding a base image carried is marked carried, and each the
#                  exception accepts is marked excepted. A scan Trivy did
#                  not finish leaves no file. The Go template's security
#                  report reads the file when its name ends in .findings.json
#                  and the run holds it in an artifact named findings-<name>.
#
#   exit 0  Trivy found nothing with a fixed version, or only findings the
#           exception accepts or a base image carried
#   exit 1  a finding is refused, naming it, Trivy or Docker failed, or the
#           findings file could not be written
#
# Why this exists. A repository installing another project's image scans it
# with this script in a job of its own, and cannot fix that image, so a
# change stops only on a finding its base images did not carry. The carry
# rule is this script's own, since securitygate's never carries a secret and
# needs the Go modules the repository builds.
set -euo pipefail

# No name here starts with TRIVY_, since every TRIVY_ variable is unset before
# the scan.
readonly SCANNER_VERSION=0.76.0
readonly SCANNER_SHA256=1f889576636db0623539cb339df7d06c40ebf39e7919489eafa1160e29808f19
readonly SCANNER_URL="https://github.com/aquasecurity/trivy/releases/download/v${SCANNER_VERSION}/trivy_${SCANNER_VERSION}_Linux-64bit.tar.gz"
# Trivy exits 1 on an error of its own, so its findings take a code of their own.
readonly FOUND=3
readonly PROVIDERS=/var/cache/tofu-plugins

# shellcheck source=scripts/template-lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/template-lib.sh"

work=""

# scan writes Trivy's JSON report on <image> to <report> and returns Trivy's exit code.
scan() {
  local trivy="$1" image="$2" report="$3" status=0
  # An empty directory and no TRIVY_ variable leave no file or setting that
  # could silence a finding. The databases come from the first mirror that
  # answers.
  (cd "$work/empty" && "$trivy" image --image-src docker --exit-code "$FOUND" --ignore-unfixed --no-progress \
    --db-repository mirror.gcr.io/aquasec/trivy-db:2,public.ecr.aws/aquasecurity/trivy-db:2,ghcr.io/aquasecurity/trivy-db:2 \
    --java-db-repository mirror.gcr.io/aquasec/trivy-java-db:1,public.ecr.aws/aquasecurity/trivy-java-db:1,ghcr.io/aquasecurity/trivy-java-db:1 \
    --format json --output "$report" "$image") || status=$?
  return "$status"
}

# The artifact a vulnerability or secret sits in, a secret's being its file, with the operating
# system's packages as one artifact, since a release changes that result's target name.
readonly ARTIFACT='(if .Class == "os-pkgs" then "os-pkgs" else .Target end)'

# carried_ids prints, as one JSON list, every vulnerability a base image carried
# as [artifact, ID, package] and every secret as [file, rule]; an image named
# as its own base carries every one it holds.
carried_ids() {
  local trivy="$1" image="$2" base i=0 status reports=()
  shift 2
  for base; do
    if [ "$base" = "$image" ]; then
      reports+=("$work/report.json")
      continue
    fi
    i=$((i + 1))
    status=0
    scan "$trivy" "$base" "$work/base-$i.json" > /dev/null || status=$?
    if [ "$status" -ne 0 ] && [ "$status" -ne "$FOUND" ] || [ ! -s "$work/base-$i.json" ]; then
      echo "scan-image: Trivy exited $status scanning the base image $base, so it carries no finding" >&2
      continue
    fi
    reports+=("$work/base-$i.json")
  done
  if [ "${#reports[@]}" -eq 0 ]; then
    echo '[]'
    return 0
  fi
  jq -cs "[.[].Results[]? | $ARTIFACT as \$a | (.Vulnerabilities[]? | [\$a, .VulnerabilityID, .PkgName]), (.Secrets[]? | [\$a, .RuleID])]
    | unique" "${reports[@]}"
}

# write_findings writes every finding of the scan to the findings file, none carried or excepted yet.
write_findings() {
  local image="$1" status=0
  # The judge exits 1 on a finding that stops, which this script refuses itself.
  securitygate judge -tool trivy-image -image "$image" -report "$work/report.json" -out "$FINDINGS_FILE" > "$work/judge.log" 2>&1 || status=$?
  if [ "$status" -gt 1 ] || [ ! -s "$FINDINGS_FILE" ]; then
    rm -f "$FINDINGS_FILE" || true
    cat "$work/judge.log" >&2
    echo "scan-image: the findings of $image could not be written to $FINDINGS_FILE" >&2
    return 1
  fi
}

# mark_findings sets <field> on each finding <keys>, a list as carried_ids prints it, names.
mark_findings() {
  jq --arg field "$1" --argjson keys "$2" '.findings |= map(
      (.rule | ltrimstr("trivy:")) as $id
      | (if .artifact then [.artifact, $id, (.object | sub("@[^@]*$"; ""))] else [.object, $id] end) as $key
      | if any($keys[]; . == $key) then .[$field] = true else . end)' "$FINDINGS_FILE" > "$work/marked.json"
  mv "$work/marked.json" "$FINDINGS_FILE"
}

# accepted_ids prints each finding the exception accepted as carried_ids would, the exception accepting one package alone.
accepted_ids() {
  jq -cRn '[inputs | capture("^accepted (?<id>[^ ]+) in (?<target>.*?): its Go function table names ") | [.target, .id, "golang.org/x/crypto"]]' "$1"
}

main() {
  local image="${1:?usage: scan-image.sh <image> [<base image>...]}" here trivy container status=0 ids carried
  local findings="${FINDINGS_FILE:-}"
  shift
  [ -z "$findings" ] || rm -f "$findings"
  here=$(dirname "${BASH_SOURCE[0]}")
  trivy=$(pinned_tool trivy "$SCANNER_VERSION" "$SCANNER_URL" trivy "$SCANNER_SHA256")
  work=$(mktemp -d)
  trap 'rm -rf "$work"' EXIT
  mkdir -p "$work/empty" "$work/root$(dirname "$PROVIDERS")"
  unset "${!TRIVY_@}"
  scan "$trivy" "$image" "$work/report.json" || status=$?
  if [ -s "$work/report.json" ]; then
    (cd "$work/empty" && "$trivy" convert --format table "$work/report.json")
  fi
  if [ "$status" -ne 0 ] && [ "$status" -ne "$FOUND" ]; then
    echo "scan-image: Trivy exited $status scanning $image, so the image is refused" >&2
    return 1
  fi
  [ -z "$findings" ] || write_findings "$image"
  if [ "$status" -eq 0 ]; then
    echo "scan-image: Trivy found nothing with a fixed version in $image"
    return 0
  fi
  if [ "$#" -gt 0 ]; then
    ids=$(carried_ids "$trivy" "$image" "$@")
    [ -z "$findings" ] || mark_findings carried "$ids"
    carried=$(jq -r --argjson ids "$ids" ".Results[]? | $ARTIFACT as \$a
      | (.Vulnerabilities[]? | select([\$a, .VulnerabilityID, .PkgName] as \$k | any(\$ids[]; . == \$k))
          | \"scan-image: carried \(.VulnerabilityID) on \(.PkgName) in \(\$a)\"),
        (.Secrets[]? | select([\$a, .RuleID] as \$k | any(\$ids[]; . == \$k)) | \"scan-image: carried secret \(.RuleID) in \(\$a)\")" \
      "$work/report.json")
    jq --argjson ids "$ids" ".Results |= map($ARTIFACT as \$a
      | if .Vulnerabilities then .Vulnerabilities |= map(select([\$a, .VulnerabilityID, .PkgName] as \$k | any(\$ids[]; . == \$k) | not)) else . end
      | if .Secrets then .Secrets |= map(select([\$a, .RuleID] as \$k | any(\$ids[]; . == \$k) | not)) else . end)" \
      "$work/report.json" > "$work/new.json"
    mv "$work/new.json" "$work/report.json"
    [ -z "$carried" ] || printf '%s\n' "$carried"
    echo "scan-image: $(grep -c . <<<"$carried") finding(s) $* carried as well, a vulnerability in the same package of the same artifact or a secret under the same rule in the same file, are recorded without stopping"
    if [ "$(jq '[.Results[]? | ((.Vulnerabilities // []) + (.Secrets // []))[]] | length' "$work/report.json")" -eq 0 ]; then
      echo "scan-image: no finding in $image is new"
      return 0
    fi
  fi
  # The exception reads the provider binaries themselves, so they leave the
  # image; an image with no provider directory leaves the exception nothing to
  # accept.
  container=$(docker create "$image" scan-image)
  docker cp "$container:$PROVIDERS" "$work/root$PROVIDERS" ||
    echo "scan-image: $image holds no $PROVIDERS, so no provider binary is copied"
  docker rm "$container" >/dev/null
  local judge=(bash "$here/go-2026-5932-exception.sh" "$work/report.json" "$work/root")
  if [ -z "$findings" ]; then
    "${judge[@]}"
    return
  fi
  status=0
  "${judge[@]}" | tee "$work/judged.log" || status=$?
  mark_findings excepted "$(accepted_ids "$work/judged.log")"
  return "$status"
}

main "$@"
