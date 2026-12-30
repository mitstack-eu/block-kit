// Command securitygate judges scanner reports by the security standard's stop rules and writes security-report.json.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const usage = `Usage:
  securitygate exceptions -file security/exceptions.yaml [-today YYYY-MM-DD]
  securitygate judge -tool <scanner> -report <file> -out <findings.json> [-image <reference>] [-exceptions <file>] [-expect-files <n>] [-today YYYY-MM-DD] [-refuse-fixable-exceptions] [-baseline <base findings.json> [-own-module <module>]... [-owner <owner>] [-third-party <file>] [-third-party-layer <diff id>]... [-downloaded-file <path>]...]
  securitygate report -findings <dir> -tools <tools.pin> -gates <json> -images <json> -expect <tool,...> -repository <owner/name> -commit <sha> -run <url> -out <file>
  securitygate coverage -floor <percent> [-output <file>] <profile>...
  securitygate published-base -crane <program> -cosign <program> -files <.github/workflows folder> -registry <path> -name <image> -template <identity> -issuer <url> -repository <owner/name> -commit <sha> -branch <default branch>
`

func main() {
	os.Exit(Run(os.Args[1:], os.Stdout, os.Stderr))
}

// Run executes one command and returns its exit code: 0 passed, 1 a gate failed, 2 the inputs could not be judged.
func Run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	commands := map[string]func([]string, io.Writer, io.Writer) int{
		"exceptions":     runExceptions,
		"judge":          runJudge,
		"report":         runReport,
		"coverage":       runCoverage,
		"published-base": runPublishedBase,
	}
	cmd, ok := commands[args[0]]
	if !ok {
		fmt.Fprintf(stderr, "securitygate: unknown command %q\n%s", args[0], usage)
		return 2
	}
	return cmd(args[1:], stdout, stderr)
}

func newFlags(name string, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet("securitygate "+name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	return fs
}

func writeJSON(path string, v any) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, append(raw, '\n'), 0o644)
}
