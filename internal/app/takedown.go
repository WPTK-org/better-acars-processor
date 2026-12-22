package main

import (
	"fmt"
	"strconv"
	"strings"
)

// takedown deletes the post a reference from the log names:
// <step>/<receiver>/<post ID>, or digest/<receiver>/<post ID>.
func takedown(s *store, ref string) error {
	// A post ID may hold slashes of its own.
	parts := strings.SplitN(ref, "/", 3)
	if len(parts) != 3 || parts[2] == "" {
		return fmt.Errorf("%q is not a takedown reference such as 1/Discord/123", ref)
	}
	send, where := config.Digest.Send, "the digest"
	if parts[0] != stepName(digestStep) {
		step, err := strconv.Atoi(parts[0])
		if err != nil || step < 1 || step > len(config.Steps) {
			return fmt.Errorf("the config has no step %q", parts[0])
		}
		send, where = config.Steps[step-1].Send, "step "+parts[0]
	}
	for _, a := range send.modules() {
		if a.info().block != parts[1] {
			continue
		}
		deleter, ok := a.(Deleter)
		if !ok {
			return fmt.Errorf("%s posts cannot be taken down", parts[1])
		}
		if !a.Configured() {
			return fmt.Errorf("%s has no %s receiver", where, parts[1])
		}
		// Deleting twice does no harm, so it is retried as Discord sends are.
		return sendWithRetry(true, nil, func() error { return deleter.Delete(s, parts[2]) })
	}
	return fmt.Errorf("there is no receiver %q", parts[1])
}
