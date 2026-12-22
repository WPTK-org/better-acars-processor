package main

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// dockerStages returns the instructions of each stage of the Dockerfile, with
// continued lines joined and comments left out.
func dockerStages(t *testing.T) (stages [][]string) {
	t.Helper()
	b, err := os.ReadFile("Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	line := ""
	for _, l := range strings.Split(string(b), "\n") {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "#") {
			continue
		}
		if part, more := strings.CutSuffix(l, "\\"); more {
			line += part
			continue
		}
		line += l
		if strings.HasPrefix(line, "FROM ") {
			stages = append(stages, nil)
		}
		if line != "" && len(stages) > 0 {
			stages[len(stages)-1] = append(stages[len(stages)-1], line)
		}
		line = ""
	}
	if len(stages) < 2 {
		t.Fatalf("expected a build stage and a final stage, got %d", len(stages))
	}
	return stages
}

func TestDockerfileBasesArePinned(t *testing.T) {
	pinned := regexp.MustCompile(`:[0-9]+\.[0-9]+[^@ ]*@sha256:[0-9a-f]{64}( |$)`)
	for _, stage := range dockerStages(t) {
		if !pinned.MatchString(stage[0]) {
			t.Errorf("not pinned by tag and digest: %s", stage[0])
		}
	}
}

func TestDockerfileFinalStage(t *testing.T) {
	stages := dockerStages(t)
	final := stages[len(stages)-1]
	has := func(want string) {
		t.Helper()
		for _, line := range final {
			if line == want {
				return
			}
		}
		t.Errorf("the final stage lacks %q", want)
	}
	has("USER 10001:10001")
	has("WORKDIR /data")
	has("VOLUME /data")
	for _, line := range final {
		// A RUN there would need the target's processor, or emulation of it.
		if strings.HasPrefix(line, "RUN ") {
			t.Errorf("the final stage runs a command: %s", line)
		}
	}
}

// Other platforms are cross-compiled on the machine that builds, so no step
// needs emulation.
func TestDockerfileCrossCompiles(t *testing.T) {
	build := dockerStages(t)[0]
	if !strings.HasPrefix(build[0], "FROM --platform=$BUILDPLATFORM ") {
		t.Errorf("the build stage does not run on the building machine: %s", build[0])
	}
	all := strings.Join(build, "\n")
	for _, want := range []string{"ARG TARGETOS", "ARG TARGETARCH", "ARG TARGETVARIANT", "GOOS=", "GOARCH=", "GOARM="} {
		if !strings.Contains(all, want) {
			t.Errorf("the build stage lacks %q", want)
		}
	}
}
