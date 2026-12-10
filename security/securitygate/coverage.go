package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

type coverBlock struct {
	statements int
	covered    bool
}

func mergeProfiles(paths []string) (covered, total int, err error) {
	blocks := map[string]*coverBlock{}
	var order []string
	for _, path := range paths {
		f, err := os.Open(path)
		if err != nil {
			return 0, 0, err
		}
		sc := bufio.NewScanner(f)
		for n := 1; sc.Scan(); n++ {
			line := strings.TrimSpace(sc.Text())
			if line == "" || strings.HasPrefix(line, "mode:") {
				continue
			}
			fields := strings.Fields(line)
			if len(fields) != 3 {
				_ = f.Close()
				return 0, 0, fmt.Errorf("%s:%d is no coverage line: %q", path, n, line)
			}
			stmts, err1 := strconv.Atoi(fields[1])
			count, err2 := strconv.Atoi(fields[2])
			if err1 != nil || err2 != nil {
				_ = f.Close()
				return 0, 0, fmt.Errorf("%s:%d is no coverage line: %q", path, n, line)
			}
			b, ok := blocks[fields[0]]
			if !ok {
				b = &coverBlock{statements: stmts}
				blocks[fields[0]] = b
				order = append(order, fields[0])
			}
			b.covered = b.covered || count > 0
		}
		err = sc.Err()
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return 0, 0, fmt.Errorf("reading %s: %w", path, err)
		}
	}
	for _, key := range order {
		total += blocks[key].statements
		if blocks[key].covered {
			covered += blocks[key].statements
		}
	}
	return covered, total, nil
}

func runCoverage(args []string, stdout, stderr io.Writer) int {
	fs := newFlags("coverage", stderr)
	floor := fs.Float64("floor", 0, "the lowest statement coverage, in percent, that passes")
	output := fs.String("output", "", "a file the measured figure is appended to as coverage=<percent>, whether or not it meets the floor")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() == 0 {
		fmt.Fprintln(stderr, "ERROR: coverage was given no profile, so there is nothing to compare with the floor")
		return 2
	}
	covered, total, err := mergeProfiles(fs.Args())
	if err != nil {
		fmt.Fprintf(stderr, "ERROR: %v\n", err)
		return 2
	}
	if total == 0 {
		fmt.Fprintln(stderr, "ERROR: the profiles hold no statement")
		return 2
	}
	percent := float64(covered) * 100 / float64(total)
	if *output != "" {
		if err := appendLine(*output, fmt.Sprintf("coverage=%.1f", percent)); err != nil {
			fmt.Fprintf(stderr, "ERROR: writing the coverage to %s: %v\n", *output, err)
			return 2
		}
	}
	if float64(covered)*100 < *floor*float64(total) {
		fmt.Fprintf(stdout, "FAIL: coverage %.1f%% of %d statements is below the floor of %g%%\n", percent, total, *floor)
		return 1
	}
	fmt.Fprintf(stdout, "ok: coverage %.1f%% of %d statements, floor %g%%\n", percent, total, *floor)
	return 0
}

func appendLine(path, line string) error {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintln(f, line); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}
