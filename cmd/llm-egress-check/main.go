package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"time"

	"github.com/qinlinling/llm-egress-check/internal/policy"
	"github.com/qinlinling/llm-egress-check/internal/probe"
)

const usage = `Usage:
  llm-egress-check demo
  llm-egress-check run --policy FILE [--timeout 30s] -- COMMAND [ARG...]
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	os.Exit(cli(ctx, os.Args[1:], os.Stdout, os.Stderr))
}

func cli(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	switch args[0] {
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usage)
		return 0
	case "demo":
		if len(args) == 1 {
			return demo(ctx, stdout)
		}
	case "run":
		return run(ctx, args[1:], stdout, stderr)
	}
	fmt.Fprint(stderr, usage)
	return 2
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("run", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	path := flags.String("policy", "", "policy JSON file")
	timeout := flags.Duration("timeout", 30*time.Second, "maximum command time")

	separator := -1
	for index, arg := range args {
		if arg == "--" {
			separator = index
			break
		}
	}
	if separator < 0 || separator == len(args)-1 ||
		flags.Parse(args[:separator]) != nil || flags.NArg() != 0 ||
		*path == "" || *timeout <= 0 || *timeout > 10*time.Minute {
		fmt.Fprint(stderr, usage)
		return 2
	}

	contract, err := loadPolicy(*path)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	p, err := probe.Start(contract)
	if err != nil {
		fmt.Fprintln(stderr, "could not start the loopback listener")
		return 2
	}

	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	command := exec.CommandContext(ctx, args[separator+1], args[separator+2:]...)
	command.Env = commandEnv(os.Environ(), p.BaseURL)
	command.WaitDelay = time.Second
	// The child sees raw fixture data. Keep both output streams out of CI logs.
	command.Stdout = io.Discard
	command.Stderr = io.Discard
	commandErr := command.Run()
	contextErr := ctx.Err()
	report := p.Finish()
	switch {
	case errors.Is(contextErr, context.DeadlineExceeded):
		report.Fail("command_timed_out")
	case errors.Is(contextErr, context.Canceled):
		report.Fail("command_canceled")
	case commandErr != nil:
		var exitError *exec.ExitError
		if errors.As(commandErr, &exitError) {
			status := exitError.ExitCode()
			report.CommandExit = &status
			report.Fail("command_failed")
		} else {
			report.Fail("command_start_failed")
		}
	}
	encoder := json.NewEncoder(stdout)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(report); err != nil {
		fmt.Fprintln(stderr, "could not write the egress report")
		return 2
	}
	if report.Status != "pass" {
		return 1
	}
	return 0
}

func loadPolicy(path string) (*policy.Policy, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, errors.New("could not open the policy file")
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, policy.MaxBytes+1))
	if err != nil {
		return nil, errors.New("could not read the policy file")
	}
	return policy.Parse(raw)
}

func commandEnv(parent []string, baseURL string) []string {
	env := make([]string, 0, len(parent)+4)
	for _, entry := range parent {
		name, _, _ := strings.Cut(entry, "=")
		switch strings.ToUpper(name) {
		case "OPENAI_BASE_URL", "OPENAI_API_KEY", "OPENAI_LOG", "NO_PROXY":
			continue
		}
		env = append(env, entry)
	}
	return append(env,
		"OPENAI_BASE_URL="+baseURL, "OPENAI_API_KEY="+probe.TestKey,
		"NO_PROXY=127.0.0.1,localhost,::1", "no_proxy=127.0.0.1,localhost,::1",
	)
}
