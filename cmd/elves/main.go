// Command elves tries every outdated npm dependency of a GitHub repository
// on a locked-down Sprite and opens a pull request for each upgrade that is
// clean and passes the tests.
//
// It runs on a Sprite that holds a GitHub connector, and reaches the bench
// Sprite with the token in SPRITES_TOKEN.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/Pradumnasaraf/elves/internal/agent"
	"github.com/Pradumnasaraf/elves/internal/bench"
	"github.com/Pradumnasaraf/elves/internal/fix"
	"github.com/Pradumnasaraf/elves/internal/github"
	"github.com/Pradumnasaraf/elves/internal/npm"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "elves:", err)
		os.Exit(1)
	}
}

func run() error {
	benchName := flag.String("bench", "elves-lab", "name of the bench Sprite")
	fixes := flag.Int("fixes", 2, "how many times Claude may try to repair a failing upgrade")
	dryRun := flag.Bool("dry-run", false, "report only; open no pull requests")
	out := flag.String("report", "", "also write the report to this file")
	var try []npm.Upgrade
	flag.Func("try", "a package to try adding: name@version or ./path/name-version.tgz (repeatable)", func(spec string) error {
		up, err := npm.ParseTry(spec)
		try = append(try, up)
		return err
	})
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: elves [flags] owner/repo")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 1 || !strings.Contains(flag.Arg(0), "/") {
		flag.Usage()
		os.Exit(2)
	}
	token := os.Getenv("SPRITES_TOKEN")
	if token == "" {
		return fmt.Errorf("SPRITES_TOKEN is not set")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	gh, err := github.Discover(ctx)
	if err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	a := &agent.Agent{
		Repo:     flag.Arg(0),
		Bench:    bench.New(token, *benchName),
		GitHub:   gh,
		Try:      try,
		Fixer:    fix.Run,
		Dir:      filepath.Join(home, "elves-runs", time.Now().Format("20060102-150405")),
		MaxFixes: *fixes,
		OpenPRs:  !*dryRun,
		Log:      os.Stdout,
	}
	report, err := a.Run(ctx)
	if err != nil {
		return err
	}
	md := report.Markdown()
	fmt.Println()
	fmt.Print(md)
	if *out != "" {
		return os.WriteFile(*out, []byte(md), 0o644)
	}
	return nil
}
