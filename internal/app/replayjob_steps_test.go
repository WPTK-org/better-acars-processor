package app_test

import "testing"

// A replay and the preview of a draft run the steps of a config whose list of them
// is an alias, or is merged in.
func TestReplayWithStepsFromAnAnchor(t *testing.T) {
	const steps = `[{Filter: {Builtin: {HasText: true}}}, {Send: {Webhook: {URL: "http://127.0.0.1:9", Method: POST, PayloadGoTemplate: x}}}]`
	for name, running := range map[string]string{
		"alias": "x-steps: &steps " + steps + "\nSteps: *steps\n",
		"merge": "x-all: &all\n  Steps: " + steps + "\n<<: *all\n",
		"plain": "Steps: " + steps + "\n",
	} {
		t.Run(name, func(t *testing.T) {
			r := newReplayEnv(t, running, replayLines())
			job, result := r.replay(`{"range":{"last":3}}`)
			if job["state"] != "done" {
				t.Fatalf("the job: %v", job)
			}
			if got := number(totalsOf(t, result, "running")["read"]); got != 3 {
				t.Errorf("read %d, want 3", got)
			}
		})
	}
}
