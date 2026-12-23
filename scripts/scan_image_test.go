package scripts_test

// scan-image.sh runs Trivy from an empty directory with no TRIVY_ variable and its fixed flags, passes a clean image, refuses one Trivy fails on, hands Trivy's findings and the image's providers to the exception, and writes what it judged to the findings file it is given.

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const (
	stubTrivy = `#!/usr/bin/env bash
if [ "$1" = convert ]; then exit 0; fi
{ pwd; ls -A; env | grep '^TRIVY_'; } > "$STUB_LOG/trivy-env"
printf '%s\n' "$@" > "$STUB_LOG/trivy-args"
while [ $# -gt 0 ]; do [ "$1" = --output ] && out=$2; shift; done
[ -z "$STUB_REPORT" ] || cp "$STUB_REPORT" "$out"
exit "$STUB_TRIVY_EXIT"
`
	stubDocker = `#!/usr/bin/env bash
echo "docker $1" >> "$STUB_LOG/docker"
echo "docker $*" >> "$STUB_LOG/docker-calls"
[ "$1" != "${STUB_FAIL:-}" ] || exit 1
case "$1" in
  create) echo c0ffee ;;
  cp) cp -R "$STUB_IMAGE/${2#*:}" "$3" ;;
  save) echo "saved image" > "$3" ;;
esac
for arg; do [ "${flag:-}" != --iidfile ] || echo sha256:feed > "$arg"; flag=$arg; done
`
	scanned = "block:test"
)

// scanStubs puts the stub trivy in the pinned tool's cache and, on PATH, a stub Docker and a sha256sum that accepts that Trivy.
func scanStubs(t *testing.T, trivy string) (env []string, log string) {
	t.Helper()
	cache, bin, log := t.TempDir(), t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(cache, "block-kit", "trivy-0.76.0", "trivy"), trivy)
	writeFile(t, filepath.Join(bin, "docker"), stubDocker)
	writeFile(t, filepath.Join(bin, "sha256sum"), "#!/usr/bin/env bash\ncat >/dev/null\n")
	writeFile(t, filepath.Join(bin, "uname"), "#!/usr/bin/env bash\necho Linux x86_64\n")
	return []string{"PATH=" + bin + ":" + os.Getenv("PATH"), "XDG_CACHE_HOME=" + cache, "STUB_LOG=" + log}, log
}

// readsFrom answers the exception's registry and go.mod reads from url, and govulncheck's from the test database.
func readsFrom(t *testing.T, url string) []string {
	t.Helper()
	db, err := filepath.Abs(filepath.Join("testdata", "vulndb"))
	if err != nil {
		t.Fatal(err)
	}
	return []string{"PROVIDER_REGISTRY_URL=" + url, "PROVIDER_SOURCE_URL=" + url, "GOVULNCHECK_DB_URL=file://" + db}
}

// scanImage runs scan-image.sh on scanned with a Trivy that writes report and exits trivyExit.
func scanImage(t *testing.T, trivyExit, report, image, url string, env ...string) (out string, exit int, log string) {
	t.Helper()
	stubs, log := scanStubs(t, stubTrivy)
	env = slices.Concat(stubs, []string{"STUB_TRIVY_EXIT=" + trivyExit, "STUB_REPORT=" + report, "STUB_IMAGE=" + image}, readsFrom(t, url), env)
	out, exit = runBash(t, env, "scan-image.sh", scanned)
	return out, exit, log
}

// scannedImages joins the findings files under dir as the template's report job does, and returns each finding the security report lists per image.
func scannedImages(t *testing.T, dir string) map[string][]string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "security-report.json")
	text, exit := runBash(t, nil, "-c", `. ./template-lib.sh && securitygate report -findings "$1" -tools ../security/tools.pin -out "$2"`, "report", dir, out)
	var report struct {
		Images []struct {
			Image    string
			Findings []struct {
				Rule, Object             string
				Stops, Excepted, Carried bool
			}
		} `json:"scanned_images"`
	}
	if err := json.Unmarshal([]byte(readLog(t, out)), &report); err != nil {
		t.Fatalf("securitygate report = %d, %v:\n%s", exit, err, text)
	}
	images := map[string][]string{}
	for _, i := range report.Images {
		images[i.Image] = []string{}
		for _, f := range i.Findings {
			images[i.Image] = append(images[i.Image], fmt.Sprintf("%s %s stops=%t excepted=%t carried=%t", f.Rule, f.Object, f.Stops, f.Excepted, f.Carried))
		}
	}
	return images
}

func stubbedDocker(t *testing.T) (env []string, log string) {
	t.Helper()
	bin, log := t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(bin, "docker"), stubDocker)
	return []string{"PATH=" + bin + ":" + os.Getenv("PATH"), "STUB_LOG=" + log}, log
}

func dockerCalls(t *testing.T, log string) string {
	return strings.TrimSpace(readLog(t, filepath.Join(log, "docker-calls")))
}

func readLog(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(raw)
}

func TestScanImage_RunsTrivyFromAnEmptyDirectoryWithNoVariableAndItsFixedFlags(t *testing.T) {
	out, exit, log := scanImage(t, "0", "", t.TempDir(), "", "TRIVY_SEVERITY=CRITICAL", "TRIVY_IGNOREFILE=/tmp/ignore")

	wantOutput(t, out, exit, 0, []string{"scan-image: Trivy found nothing with a fixed version in " + scanned}, "")
	if lines := strings.Split(strings.TrimSpace(readLog(t, filepath.Join(log, "trivy-env"))), "\n"); len(lines) != 1 {
		t.Errorf("Trivy's directory, its entries and TRIVY_ variables = %q; want the directory alone, empty and with no variable", lines)
	}
	args := strings.Split(strings.TrimSpace(readLog(t, filepath.Join(log, "trivy-args"))), "\n")
	if i := slices.Index(args, "--output"); i >= 0 && i+1 < len(args) {
		args = slices.Delete(args, i+1, i+2)
	}
	want := []string{"image", "--image-src", "docker", "--exit-code", "3", "--ignore-unfixed", "--no-progress",
		"--db-repository", "mirror.gcr.io/aquasec/trivy-db:2,public.ecr.aws/aquasecurity/trivy-db:2,ghcr.io/aquasecurity/trivy-db:2",
		"--java-db-repository", "mirror.gcr.io/aquasec/trivy-java-db:1,public.ecr.aws/aquasecurity/trivy-java-db:1,ghcr.io/aquasecurity/trivy-java-db:1",
		"--format", "json", "--output", scanned}
	if !slices.Equal(args, want) {
		t.Errorf("Trivy args, its report path left out =\n%s\nwant\n%s", strings.Join(args, "\n"), strings.Join(want, "\n"))
	}
	if docker := readLog(t, filepath.Join(log, "docker")); docker != "" {
		t.Errorf("a clean image ran %q; want no docker call", docker)
	}
}

func TestScanImage_RefusesAnImageTrivyFailedOn(t *testing.T) {
	out, exit, log := scanImage(t, "1", "", t.TempDir(), "")

	wantOutput(t, out, exit, 1, []string{"scan-image: Trivy exited 1 scanning " + scanned + ", so the image is refused"}, "")
	if docker := readLog(t, filepath.Join(log, "docker")); docker != "" {
		t.Errorf("a failed scan ran %q; want no docker call", docker)
	}
}

func TestScanImage_HandsTrivysFindingsAndTheImagesProvidersToTheException(t *testing.T) {
	plain := fixtureBinary(t, fixtureModule, "")
	url := serve(t, fixtureNewest("1.0.0", "v0.58.0"))
	netFinding := finding{"vuln", fixtureTarget, "CVE-2026-78669", "golang.org/x/net", "v0.59.0", "0.60.0"}
	cases := []struct {
		name     string
		findings []finding
		exit     int
		want     string
	}{
		{"GO-2026-5932 in a provider binary copied out of the image is accepted", []finding{advisoryIn(fixtureTarget)}, 0,
			"accepted GO-2026-5932 in " + fixtureTarget + ": its Go function table names "},
		{"any other finding is refused", []finding{advisoryIn(fixtureTarget), netFinding}, 1,
			"refused CVE-2026-78669 in " + fixtureTarget},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out, exit, log := scanImage(t, "3", trivyReport(t, c.findings...), imageRoot(t, map[string]string{fixtureTarget: plain}), url)

			wantOutput(t, out, exit, c.exit, []string{c.want}, "")
			if docker := readLog(t, filepath.Join(log, "docker")); docker != "docker create\ndocker cp\ndocker rm\n" {
				t.Errorf("docker calls = %q; want create, cp and rm", docker)
			}
		})
	}
}

func TestScanImage_WritesEachFindingToTheFindingsFileAsTheScanJudgedItAndPrintsTheSame(t *testing.T) {
	const keyFile = "/etc/ssl/private/ssl-cert-snakeoil.key"
	kept := []finding{{"vuln", "usr/bin/app", "CVE-2026-1", "stdlib", "v1.26.0", "1.26.1"}, {"vuln", "app/node_modules", "CVE-2026-3", "@acme/lib", "1.0.0", "1.0.1"},
		{"secret", keyFile, "private-key", "", "", ""}}
	osIn := func(release string) finding {
		return finding{"os", release, "CVE-2026-4", "busybox", "1.38.0-r9", "1.38.0-r12"}
	}
	head := append(slices.Clone(kept), finding{"vuln", "usr/bin/app", "CVE-2026-2", "stdlib", "v1.26.0", "1.26.1"}, finding{"secret", keyFile, "aws-access-key-id", "", "", ""},
		osIn("app (alpine 3.23)"), advisoryIn(fixtureTarget), advisoryIn(operatorTarget))
	image := imageRoot(t, map[string]string{fixtureTarget: fixtureBinary(t, fixtureModule, "")})
	env, _ := scanStubs(t, stubTrivyByImage)
	env = slices.Concat(env, readsFrom(t, serve(t, fixtureNewest("1.0.0", "v0.58.0"))),
		[]string{"STUB_REPORT=" + trivyReport(t, head...), "STUB_BASE_REPORT=" + trivyReport(t, append(kept, osIn("app (alpine 3.22)"))...), "STUB_IMAGE=" + image})
	dir := t.TempDir()

	plain, plainExit := runBash(t, env, "scan-image.sh", scanned, "block:old")
	out, exit := runBash(t, append(env, "FINDINGS_FILE="+filepath.Join(dir, "new", "image-1.findings.json")), "scan-image.sh", scanned, "block:old")

	if out != plain || exit != 1 || plainExit != 1 {
		t.Errorf("scan with a findings file = %d:\n%s\nwant 1 and the output of the scan without one, which gave %d:\n%s", exit, out, plainExit, plain)
	}
	want := map[string][]string{scanned: {
		"trivy:CVE-2026-1 stdlib@v1.26.0 stops=true excepted=false carried=true",
		"trivy:CVE-2026-2 stdlib@v1.26.0 stops=true excepted=false carried=false",
		"trivy:CVE-2026-3 @acme/lib@1.0.0 stops=true excepted=false carried=true",
		"trivy:private-key " + keyFile + " stops=true excepted=false carried=true",
		"trivy:aws-access-key-id " + keyFile + " stops=true excepted=false carried=false",
		"trivy:CVE-2026-4 busybox@1.38.0-r9 stops=true excepted=false carried=true",
		"trivy:GO-2026-5932 golang.org/x/crypto@v0.58.0 stops=true excepted=true carried=false",
		"trivy:GO-2026-5932 golang.org/x/crypto@v0.58.0 stops=true excepted=false carried=false",
	}}
	if got := scannedImages(t, dir); !maps.EqualFunc(got, want, slices.Equal) {
		t.Errorf("the security report lists %q; want %q", got, want)
	}
}

func TestScanImage_LeavesAFindingsFileOnlyForAScanThatRanToTheEnd(t *testing.T) {
	const unwritten = "scan-image: the findings of " + scanned + " could not be written to "
	clean, found := trivyReport(t), trivyReport(t, finding{"vuln", "usr/bin/app", "CVE-2026-2", "stdlib", "v1.26.0", "1.26.1"})
	occupied, workspace := filepath.Join(t.TempDir(), "occupied"), filepath.Join(t.TempDir(), "go.work")
	writeFile(t, occupied, "")
	writeFile(t, workspace, "go 1.26\n")
	cases := []struct {
		name, trivyExit, report, env string
		exit                         int
		want                         string
		images                       map[string][]string
	}{
		{"a clean image is listed with no finding", "0", clean, "", 0, "Trivy found nothing with a fixed version in " + scanned, map[string][]string{scanned: {}}},
		{"a caller's Go workspace that leaves the kit out changes nothing", "0", clean, "GOWORK=" + workspace, 0, "", map[string][]string{scanned: {}}},
		{"a finding no exception judged, as when Docker fails, stands as stopping", "3", found, "STUB_FAIL=create", 1, "",
			map[string][]string{scanned: {"trivy:CVE-2026-2 stdlib@v1.26.0 stops=true excepted=false carried=false"}}},
		{"a failed scan leaves none, an earlier one included", "1", clean, "", 1, "Trivy exited 1 scanning " + scanned, nil},
		{"a scan that wrote no report fails", "0", "", "", 1, unwritten, nil},
		{"a judge that cannot be built fails the scan", "0", clean, "GOFLAGS=-mod=none", 1, unwritten, nil},
		{"a judge that wrote nothing fails the scan", "0", clean, "TEMPLATE_SECURITYGATE=/bin/false", 1, unwritten, nil},
		{"a path that cannot be written fails the scan", "0", clean, "FINDINGS_FILE=" + occupied + "/image.findings.json", 1, unwritten + occupied, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			file := filepath.Join(dir, "image.findings.json")
			if !strings.HasPrefix(c.env, "FINDINGS_FILE=") {
				writeFile(t, file, `{"tool":"trivy-image","image":"earlier"}`)
			}

			out, exit, _ := scanImage(t, c.trivyExit, c.report, t.TempDir(), "", "FINDINGS_FILE="+file, c.env)

			wantOutput(t, out, exit, c.exit, []string{c.want}, "")
			if got := scannedImages(t, dir); !maps.EqualFunc(got, c.images, slices.Equal) {
				t.Errorf("the security report lists %q; want %q", got, c.images)
			}
		})
	}
}
