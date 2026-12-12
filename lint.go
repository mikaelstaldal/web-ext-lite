package main

import (
	"context"

	"github.com/mikaelstaldal/web-ext-lite/internal/lint"
)

func lintCommand(_ context.Context, env *environment, args []string) error {
	var opts commonOptions
	var output string
	var warningsAsErrors, selfHosted bool
	f := newFlags("lint")
	opts.register(f)
	f.String(&output, "output", "o", "FORMAT", "text", "Report format: text or json")
	f.Bool(&warningsAsErrors, "warnings-as-errors", "w", "Fail on warnings too")
	f.Bool(&selfHosted, "self-hosted", "", "The extension is not distributed through addons.mozilla.org")
	if err := f.parse(env, args); err != nil {
		return err
	}
	if output != "text" && output != "json" {
		return usageErrorf("--output must be text or json, not %q", output)
	}
	filter, err := opts.filter()
	if err != nil {
		return err
	}
	res, err := lint.Run(filter, lint.Options{SelfHosted: selfHosted})
	if err != nil {
		return err
	}
	if output == "json" {
		if err := res.WriteJSON(env.stdout); err != nil {
			return err
		}
	} else {
		res.WriteText(env.stdout)
	}
	if res.Failed(warningsAsErrors) {
		return &exitError{code: 1}
	}
	return nil
}
