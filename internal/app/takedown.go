package app

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
)

// Takedown deletes the post a reference from the log names:
// <step>/<receiver>/<post ID>, or digest/<receiver>/<post ID>.
func Takedown(s *core.Store, ref string) error {
	// A post ID may hold slashes of its own.
	parts := strings.SplitN(ref, "/", 3)
	if len(parts) != 3 || parts[2] == "" {
		return fmt.Errorf("%q is not a takedown reference such as 1/Discord/123", ref)
	}
	send, where := config.Active.Digest.Send, "the digest"
	if parts[0] != receivers.StepName(receivers.DigestStep) {
		step, err := strconv.Atoi(parts[0])
		if err != nil || step < 1 || step > len(config.Active.Steps) {
			return fmt.Errorf("the config has no step %q", parts[0])
		}
		send, where = config.Active.Steps[step-1].Send, "step "+parts[0]
	}
	for _, a := range send.Modules() {
		if a.Info().Block != parts[1] {
			continue
		}
		deleter, ok := a.(core.Deleter)
		if !ok {
			return fmt.Errorf("%s posts cannot be taken down", parts[1])
		}
		if !a.Configured() {
			return fmt.Errorf("%s has no %s receiver", where, parts[1])
		}
		// Deleting twice does no harm, so it is retried as Discord sends are.
		return core.SendWithRetry(true, false, nil, func() error { return deleter.Delete(s, parts[2]) })
	}
	return fmt.Errorf("there is no receiver %q", parts[1])
}
