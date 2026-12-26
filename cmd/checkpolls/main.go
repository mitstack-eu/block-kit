// Command checkpolls fails when a change adds a line that sleeps or polls on a fixed interval, judging only the lines the working tree adds over -base.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/mitstack-eu/block-kit/cmd/internal/gitdiff"
)

const usage = `Usage: checkpolls -base REV

checkpolls compares the working tree with REV and fails when a line it adds
holds a fixed sleep or a polling interval:

  Go, in .go and .go.tmpl files: a time.Sleep, time.Tick or time.NewTicker call
  TypeScript and JavaScript: a setInterval call or a refetchInterval option
  shell, in any file but prose: sleep with a number or a variable, run as a
    command in a script, a workflow's run block or a quoted string

A wait proceeds on the signal its upstream sends. Where the upstream sends
none, an operator verb answers pending and the engine asks again later,
backing off between asks, and other code calls the waiter its upstream's
client provides, so a change adds no timer of its own.

Only added lines are judged, so a poll the base already holds passes until a
change rewrites its line. A line that opens with a comment marker, // or a
shell #, runs nothing and is not judged. A quoted string that opens with sleep
and a number is judged as a command, so word a message another way.

A file the repository's own .gitattributes marks linguist-vendored is left out,
and the run names it with the number of lines it would have failed. The mark
belongs only on a file taken from an outside package that the repository's CI
proves equal to a fresh copy or render of its pinned release. checkpolls cannot
check that, so the reviewer reads every "left out" line of the run, confirms
that CI proves that very file and names the CI job. A file that falls under a
pattern .gitattributes already holds needs the same confirmation as a new mark.

A text file marked -diff or binary is judged like any other. A file whose
.gitattributes line names a filter is judged as that filter writes it, so the
reviewer looks at such a line. A binary file, one with a zero byte in its first
8000 bytes, holds no line to judge.

A time.Sleep in a _test.go file that uses testing/synctest is left to the
reviewer, and the run names its line, since a sleep inside synctest.Test only
moves that test's own clock and takes no real time. A sleep written in a Test
function that does not use the package itself still fails. checkpolls cannot
see whether a named line runs inside synctest.Test, so the reviewer confirms
that it runs only there, and refuses the change where it does not.

It cannot see a timer reset inside a loop, a time.After in a select, a new
runEvery loop in the engine or a cron schedule. Review judges those against
the rule.

Exit 0 when no added line sleeps or polls, 1 when one does, 2 on a usage or
git error.

`

const advice = "A wait proceeds on the signal its upstream sends. Where it sends none, an operator verb answers pending and the engine asks again later, " +
	"and other code calls the waiter its upstream's client provides, as block-kit's docs/maintainers.md explains."

func main() {
	os.Exit(Run(os.Args[1:], os.Stdout, os.Stderr))
}

func Run(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("checkpolls", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() {
		fmt.Fprint(stderr, usage)
		flags.PrintDefaults()
	}
	base := flags.String("base", "", "the commit the working tree is compared with")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if flags.NArg() > 0 {
		fmt.Fprintf(stderr, "checkpolls: takes no path, since it judges the whole change: %s\n", strings.Join(flags.Args(), " "))
		return 2
	}
	if *base == "" {
		fmt.Fprintln(stderr, "checkpolls: -base is required")
		return 2
	}
	lines, leftOut, err := read(*base)
	if err != nil {
		fmt.Fprintln(stderr, "checkpolls:", err)
		return 2
	}
	return report(stdout, lines, leftOut)
}

func read(base string) (lines []addedLine, leftOut map[string]bool, err error) {
	top, err := gitdiff.Run(".", "", "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, nil, err
	}
	top = strings.TrimSpace(top)
	if lines, err = addedLines(top, base); err != nil {
		return nil, nil, err
	}
	if err = markSynctest(top, lines); err != nil {
		return nil, nil, err
	}
	leftOut, err = vendored(top, lines)
	return lines, leftOut, err
}

func report(stdout io.Writer, lines []addedLine, leftOut map[string]bool) int {
	files, unjudged := map[string]bool{}, map[string]int{}
	judged, found, onTestClock := 0, 0, 0
	for _, l := range lines {
		f, ok := match(l)
		if leftOut[l.path] {
			n := unjudged[l.path]
			if ok {
				n++
			}
			unjudged[l.path] = n // a file without a matching line is named too
			continue
		}
		judged++
		files[l.path] = true
		switch {
		case ok && l.synctest && f.label == goSleep:
			fmt.Fprintf(stdout, "%s:%d: left to the reviewer, since this test file uses testing/synctest: %s\n", l.path, l.number, strings.TrimSpace(l.text))
			onTestClock++
		case ok:
			fmt.Fprintf(stdout, "%s:%d: adds %s: %s\n", l.path, l.number, f.label, strings.TrimSpace(l.text))
			found++
		}
	}
	for _, path := range slices.Sorted(maps.Keys(unjudged)) {
		verbs := "sleep or poll"
		if unjudged[path] == 1 {
			verbs = "sleeps or polls"
		}
		fmt.Fprintf(stdout, "%s: left out, since .gitattributes marks it vendored: %d added %s %s\n",
			path, unjudged[path], plural(unjudged[path], "line"), verbs)
	}
	if found > 0 {
		fmt.Fprintf(stdout, "checkpolls: found %d added %s holding a fixed sleep or a polling interval. %s\n", found, plural(found, "line"), advice)
		return 1
	}
	outcome := "and none sleeps or polls on a timer"
	if onTestClock > 0 {
		outcome = fmt.Sprintf("and left %d %s to the reviewer; no other line sleeps or polls on a timer", onTestClock, plural(onTestClock, "sleep"))
	}
	fmt.Fprintf(stdout, "checkpolls: judged %d added %s in %d %s, %s\n",
		judged, plural(judged, "line"), len(files), plural(len(files), "file"), outcome)
	return 0
}

func plural(n int, word string) string {
	if n == 1 {
		return word
	}
	return word + "s"
}
